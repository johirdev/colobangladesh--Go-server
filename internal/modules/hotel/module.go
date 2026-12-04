// Package hotel is the hotel marketplace module (B2B + B2C):
//
//	hotel account (e-mail OTP) → listing, rooms, photos, trade licence → CholoBangladesh verifies → LIVE
//	tourist searches by division / district / tourist spot / price → books rooms for dates
//	→ pays CholoBangladesh online (aamarPay) → hotel checks in / out → review (editable 48 h)
//	→ admin pays the hotel its share (payout).
//
// Its API has its own swagger document: /swagger-hotel/index.html (docs/hotel).
package hotel

import (
	"context"
	"log/slog"
	"time"

	"cholobangladesh-server/internal/http/middleware"
	"cholobangladesh-server/internal/modules/hotel/domain"
	"cholobangladesh-server/internal/modules/hotel/handler"
	"cholobangladesh-server/internal/modules/hotel/repository"
	"cholobangladesh-server/internal/modules/hotel/service"
	"cholobangladesh-server/internal/platform/payment"
	"cholobangladesh-server/internal/platform/storage"
	"cholobangladesh-server/internal/shared"
	"cholobangladesh-server/pkg/secure"

	"github.com/gin-gonic/gin"
)

type Module struct {
	Service *service.Service
	h       *handler.Handler
	d       *shared.Deps
}

func New(d *shared.Deps, gw *payment.Aamarpay, accounts handler.Accounts) (*Module, error) {
	cipher, err := secure.NewCipher(d.Config.Security.DataEncryptionKey)
	if err != nil {
		return nil, err
	}
	var files domain.FileStorage
	if d.Storage != nil {
		files = storageAdapter{d.Storage}
	}
	svc := service.New(service.Options{Repo: repository.NewPostgres(d.DB), Files: files, Gateway: gw, Notify: d.Notify,
		Cipher: cipher, LedgerKey: service.DeriveLedgerKey(d.Config.Security.DataEncryptionKey),
		MaxUpload: d.Config.Security.MaxUploadBytes, PublicAPIURL: d.Config.App.PublicAPIURL,
		FrontendURL: d.Config.App.FrontendURL, Redis: d.Redis, Ops: d.Ops, Coupons: d.Coupons, Commission: d.Commission})
	if gw == nil {
		slog.Warn("hotel module: aamarPay not configured, hotel online payment disabled")
	}
	return &Module{Service: svc, h: handler.New(svc, accounts), d: d}, nil
}

// Start runs background jobs (expire unpaid holds, reconcile payments, complete past stays).
func (m *Module) Start(ctx context.Context) { m.Service.Start(ctx) }

// Routes registers the hotel API under /api/v1.
//
// Security layers (on top of the global ones in router.go: secure headers, body limit, per-IP limit):
//
//	/hotel-auth/*   no-store, per-IP auth limit, captcha + OTP-send limit, account lockout (user module)
//	/hotel-portal/* JWT + live session check + role = hotel; every query is scoped to the caller's own hotel
//	/hotel-bookings role = user for writes; per-user create / pay limits; ownership checked on every read
//	/admin/hotel*   role = admin
//	uploads         content-sniffed images only (JPEG/PNG/WEBP), size + pixel caps, per-user upload limit
//	money           server-side pricing, HMAC-signed rows, server-to-server payment verification, row locks
func (m *Module) Routes(rg *gin.RouterGroup) {
	h, d, rl := m.h, m.d, m.d.Config.RateLimit
	auth := d.Auth()
	tourist := middleware.RequireRole(shared.RoleUser)
	hotelOnly := middleware.RequireRole(shared.RoleHotel)
	admin := middleware.RequireRole(shared.RoleAdmin)
	captcha := middleware.Captcha(d.Captcha)

	authLimit := middleware.RateLimit(d.Limiter, "hotel-auth", rl.AuthPerMinute, time.Minute, middleware.ByIP)
	otpLimit := middleware.RateLimit(d.Limiter, "otp-send", rl.OTPSendPer10Min, 10*time.Minute, middleware.ByIP)
	searchLimit := middleware.RateLimit(d.Limiter, "hotel-search", 90, time.Minute, middleware.ByIP)
	bookLimit := middleware.RateLimit(d.Limiter, "hotel-book", 20, time.Hour, middleware.ByUserOrIP)
	// short burst window on new stay requests: max 5 in 10 minutes (on top of 20/hour)
	bookBurst := middleware.RateLimit(d.Limiter, "hotel-book-burst", 5, 10*time.Minute, middleware.ByUserOrIP)
	payLimit := middleware.RateLimit(d.Limiter, "hotel-pay", 20, time.Hour, middleware.ByUserOrIP)
	returnLimit := middleware.RateLimit(d.Limiter, "hotel-pay-return", 30, time.Minute, middleware.ByIP)
	uploadLimit := middleware.RateLimit(d.Limiter, "hotel-upload", rl.UploadsPerHour*5, time.Hour, middleware.ByUserOrIP)
	writeLimit := middleware.RateLimit(d.Limiter, "hotel-write", 120, time.Minute, middleware.ByUserOrIP)
	reviewLimit := middleware.RateLimit(d.Limiter, "hotel-review", 20, time.Hour, middleware.ByUserOrIP)
	sensitive := middleware.RateLimit(d.Limiter, "hotel-sensitive", 10, 10*time.Minute, middleware.ByUserOrIP)

	// ---- H1. hotel accounts (B2B sign-up / login)
	a := rg.Group("/hotel-auth", middleware.NoStore(), authLimit)
	{
		a.POST("/register/send-otp", captcha, otpLimit, h.SendOTP)
		a.POST("/register/verify-otp", h.VerifyOTP)
		a.POST("/register/complete", h.Complete)
		a.POST("/login", captcha, h.Login)
	}

	// ---- H2. public (B2C)
	p := rg.Group("/hotels", searchLimit)
	{
		p.GET("", h.List)
		p.GET("/options", h.Options)
		p.GET("/:idOrSlug", h.Get)
		p.GET("/:idOrSlug/availability", h.Availability)
		p.GET("/:idOrSlug/calendar", h.Calendar)
		p.GET("/:idOrSlug/reviews", h.Reviews)
	}

	// ---- H3/H4. tourist bookings, payments, reviews
	rg.POST("/hotel-payments/aamarpay/return", returnLimit, h.GatewayReturn)
	rg.GET("/hotel-payments/aamarpay/return", returnLimit, h.GatewayReturn)
	rg.POST("/hotel-payments/:tran_id/verify", middleware.NoStore(), auth, payLimit, h.CheckPayment)

	b := rg.Group("/hotel-bookings", middleware.NoStore(), auth)
	{
		b.POST("", tourist, bookBurst, bookLimit, h.CreateBooking)
		b.GET("/me", tourist, h.MyBookings)
		b.GET("/:id", tourist, h.MyBooking)
		b.POST("/:id/cancel", tourist, writeLimit, h.CancelBooking)
		b.POST("/:id/pay", tourist, payLimit, h.Pay)
		b.GET("/:id/payments", h.BookingPayments) // tourist, hotel or admin (ownership checked)
		b.POST("/:id/review", tourist, reviewLimit, uploadLimit, h.CreateReview)
		b.GET("/:id/review", tourist, h.MyBookingReview)
	}
	r := rg.Group("/hotel-reviews", middleware.NoStore(), auth, tourist)
	{
		r.GET("/me", h.MyReviews)
		r.PUT("/:id", reviewLimit, uploadLimit, h.EditReview)
	}

	// ---- H5/H6/H7. hotel portal (role = hotel)
	hp := rg.Group("/hotel-portal", middleware.NoStore(), auth, hotelOnly, writeLimit)
	{
		hp.GET("/dashboard", h.Dashboard)
		hp.GET("/hotel", h.MyHotel)
		hp.PATCH("/hotel", h.UpdateHotel)
		hp.POST("/hotel/submit", h.Submit)
		hp.POST("/hotel/images", uploadLimit, h.UploadImages)
		hp.PATCH("/hotel/images/:imageId", h.UpdateImage)
		hp.DELETE("/hotel/images/:imageId", h.DeleteImage)
		hp.PUT("/hotel/trade-license", uploadLimit, h.TradeLicense)
		hp.PUT("/hotel/cover", uploadLimit, h.Cover)
		hp.PUT("/payout-account", sensitive, h.PayoutAccount)

		hp.POST("/rooms", h.CreateRoom)
		hp.GET("/rooms/:id", h.GetRoom)
		hp.PATCH("/rooms/:id", h.UpdateRoom)
		hp.DELETE("/rooms/:id", h.DeleteRoom)
		hp.POST("/rooms/:id/images", uploadLimit, h.UploadRoomImages)
		hp.DELETE("/rooms/:id/images/:imageId", h.DeleteRoomImage)

		hp.GET("/bookings", h.HotelBookings)
		hp.GET("/bookings/:id", h.HotelBooking)
		hp.POST("/bookings/:id/:action", h.HotelAction)
		hp.GET("/payouts", h.MyPayouts)
		hp.GET("/settlement", h.MySettlement)
		hp.GET("/reviews", h.HotelReviews)
		hp.POST("/reviews/:id/reply", h.ReplyReview)
	}

	// ---- H8/H9. CholoBangladesh admin
	adm := rg.Group("/admin", middleware.NoStore(), auth, admin)
	{
		adm.GET("/hotels/stats", m.d.Perm(shared.PermDashboard, shared.PermHotelsView), h.AdminStats)
		adm.GET("/hotels", m.d.Perm(shared.PermHotelsView), h.AdminHotels)
		adm.GET("/hotels/:id", m.d.Perm(shared.PermHotelsView), h.AdminHotel)
		adm.GET("/hotels/:id/settlement", m.d.Perm(shared.PermHotelsPayouts, shared.PermPaymentsView), h.AdminSettlement)
		adm.POST("/hotels/:id/payouts", m.d.Perm(shared.PermHotelsPayouts), sensitive, h.AdminCreatePayout)
		adm.PATCH("/hotels/:id/commission", m.d.Perm(shared.PermHotelsManage), h.AdminCommission)
		adm.PATCH("/hotels/:id/featured", m.d.Perm(shared.PermHotelsManage), h.AdminFeature)
		adm.POST("/hotels/:id/:action", m.d.Perm(shared.PermHotelsManage), h.AdminDecide)

		adm.GET("/hotel-bookings", m.d.Perm(shared.PermHotelBookingsView), h.AdminBookings)
		adm.POST("/hotel-bookings/:id/verify", m.d.Perm(shared.PermHotelBookingsManage), h.AdminVerify)
		adm.GET("/hotel-bookings/:id", m.d.Perm(shared.PermHotelBookingsView), h.AdminBooking)
		adm.POST("/hotel-bookings/:id/cancel", m.d.Perm(shared.PermHotelBookingsManage), h.AdminCancel)
		adm.GET("/hotel-transactions", m.d.Perm(shared.PermPaymentsView), h.AdminPayments)
		adm.GET("/hotel-transactions/:tran_id", m.d.Perm(shared.PermPaymentsView), h.AdminPayment)
		adm.POST("/hotel-transactions/:tran_id/refunded", m.d.Perm(shared.PermPaymentsManage), h.AdminRefunded)
		adm.GET("/hotel-payouts", m.d.Perm(shared.PermHotelsPayouts, shared.PermPaymentsView), h.AdminPayouts)
		adm.GET("/hotel-reviews", m.d.Perm(shared.PermReviewsModerate), h.AdminReviews)
		adm.PATCH("/hotel-reviews/:id/visibility", m.d.Perm(shared.PermReviewsModerate), h.AdminReviewVisibility)
	}
}

// storageAdapter fits Cloudinary to the hotel FileStorage port.
type storageAdapter struct{ c *storage.Cloudinary }

func (s storageAdapter) UploadPublic(ctx context.Context, data []byte, path, id string) (string, string, error) {
	u, err := s.c.UploadPublic(ctx, data, path, id)
	if err != nil {
		return "", "", err
	}
	return u.URL, u.PublicID, nil
}

func (s storageAdapter) UploadPrivate(ctx context.Context, data []byte, path, id string) (string, error) {
	u, err := s.c.UploadPrivate(ctx, data, path, id)
	if err != nil {
		return "", err
	}
	return u.PublicID, nil
}

func (s storageAdapter) Delete(ctx context.Context, id string, private bool) error {
	return s.c.Delete(ctx, id, private)
}

func (s storageAdapter) SignedURL(id string, ttl time.Duration) (string, error) {
	return s.c.SignedURL(id, ttl)
}
