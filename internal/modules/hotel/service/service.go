// Package service holds the hotel module's use cases: hotel portal (B2B), public search and
// booking (B2C), aamarPay payments, payouts, reviews and the CholoBangladesh admin console.
package service

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"time"

	"cholobangladesh-server/internal/modules/hotel/domain"
	"cholobangladesh-server/internal/modules/hotel/dto"
	"cholobangladesh-server/internal/platform/payment"
	"cholobangladesh-server/internal/shared"
	"cholobangladesh-server/pkg/secure"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

type Options struct {
	Repo         domain.Repository
	Files        domain.FileStorage // nil when Cloudinary is not configured
	Gateway      *payment.Aamarpay  // nil when aamarPay is not configured
	Notify       shared.Notifier
	Cipher       *secure.Cipher // payout account numbers
	LedgerKey    []byte         // HMAC key for money-row integrity hashes
	MaxUpload    int64
	PublicAPIURL string
	FrontendURL  string
	Redis        *redis.Client
	Ops          shared.OpsLog // staff activity log
	Coupons      *shared.CouponHook
	Commission   shared.CommissionRates // platform hotel rate
}

type Service struct {
	repo      domain.Repository
	files     domain.FileStorage
	gw        *payment.Aamarpay
	notify    shared.Notifier
	cipher    *secure.Cipher
	ledgerKey []byte
	maxBytes  int64
	apiURL    string
	webURL    string
	rdb       *redis.Client
	loc       *time.Location
	ops       shared.OpsLog
	coupon    *shared.CouponHook
	rates     shared.CommissionRates
}

func New(o Options) *Service {
	loc, err := time.LoadLocation("Asia/Dhaka")
	if err != nil {
		loc = time.FixedZone("BST", 6*3600)
	}
	n := o.Notify
	if n == nil {
		n = shared.NopNotifier{}
	}
	svc := &Service{repo: o.Repo, files: o.Files, gw: o.Gateway, notify: n, cipher: o.Cipher, ledgerKey: o.LedgerKey,
		maxBytes: o.MaxUpload, apiURL: strings.TrimRight(o.PublicAPIURL, "/"), webURL: strings.TrimRight(o.FrontendURL, "/"),
		rdb: o.Redis, loc: loc, ops: o.Ops, coupon: o.Coupons, rates: o.Commission}
	if svc.ops == nil {
		svc.ops = shared.NopOps{}
	}
	return svc
}

// DeriveLedgerKey derives the money-ledger HMAC key from the data encryption key, so no new
// secret has to be configured and the key differs from the one that encrypts data.
func DeriveLedgerKey(master []byte) []byte {
	m := hmac.New(sha256.New, master)
	m.Write([]byte("cholobangladesh/hotel-ledger/v1"))
	return m.Sum(nil)
}

// ================================================================== ledger integrity (HMAC-SHA256)
//
// Each money row is signed over the fields that decide who gets how much. Anyone who edits
// amount / payer / hotel directly in the database (SQL injection elsewhere, a leaked DB
// password, an insider) produces a row whose hash no longer matches: payments are not
// accepted, bookings are blocked from payouts, and admins see `integrity_ok: false`.

func (s *Service) sign(parts ...string) string {
	return secure.HMACHex(s.ledgerKey, parts...)
}

func itoa(n int) string { return strconv.Itoa(n) }

func (s *Service) bookingHash(b *domain.Booking) string {
	return s.sign("hotel_booking", b.ID.String(), b.HotelID.String(), b.UserID.String(), b.OwnerID.String(),
		b.RoomTypeID.String(), b.CheckIn.Format(time.DateOnly), b.CheckOut.Format(time.DateOnly), itoa(b.Rooms),
		itoa(b.TotalAmount), b.Currency, itoa(b.CommissionAmount), itoa(b.HotelAmount))
}

func (s *Service) paymentHash(p *domain.Payment) string {
	return s.sign("hotel_payment", p.ID.String(), p.TranID, p.BookingID.String(), p.HotelID.String(),
		p.PayerID.String(), itoa(p.Amount), p.Currency)
}

func (s *Service) payoutHash(p *domain.Payout) string {
	return s.sign("hotel_payout", p.ID.String(), p.Code, p.HotelID.String(), itoa(p.Amount), itoa(p.GrossAmount),
		itoa(p.Commission), itoa(p.BookingCount), p.Method, p.Reference, p.CreatedBy.String())
}

func (s *Service) bookingOK(b *domain.Booking) bool {
	return secure.Equal(b.IntegrityHash, s.bookingHash(b))
}
func (s *Service) paymentOK(p *domain.Payment) bool {
	return secure.Equal(p.IntegrityHash, s.paymentHash(p))
}
func (s *Service) payoutOK(p *domain.Payout) bool {
	return secure.Equal(p.IntegrityHash, s.payoutHash(p))
}

func (s *Service) integrityAlert(ctx context.Context, kind, id string) {
	slog.Error("SECURITY: money record failed integrity check", "kind", kind, "id", id)
	s.notify.NotifyRole(ctx, shared.RoleAdmin, shared.Notification{Type: "security.integrity",
		Title: "Integrity check failed", Body: "A hotel " + kind + " record (" + id + ") does not match its signature. It is blocked until reviewed.",
		Link: "/admin/hotel-transactions", Data: map[string]any{"kind": kind, "id": id}})
}

// ================================================================== small helpers

func newID() uuid.UUID { return uuid.Must(uuid.NewV7()) }

func randCode(prefix string, n int) string {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	b := make([]byte, n)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return prefix + string(b)
}

// today is the current date in Bangladesh, as a UTC midnight (the shape of DATE columns).
func (s *Service) today() time.Time {
	n := time.Now().In(s.loc)
	return time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, time.UTC)
}

func parseDate(v string) (time.Time, bool) {
	t, err := time.Parse(time.DateOnly, v)
	return t, err == nil
}

func trim(p *string) *string {
	if p == nil {
		return nil
	}
	v := strings.TrimSpace(*p)
	if v == "" {
		return nil
	}
	return &v
}

func strOr(p *string, def string) string {
	if p == nil || strings.TrimSpace(*p) == "" {
		return def
	}
	return *p
}

func ts(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func tsp(t *time.Time) *string {
	if t == nil {
		return nil
	}
	v := ts(*t)
	return &v
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

func cleanList(in []string, allowed []string) []string {
	ok := map[string]bool{}
	for _, a := range allowed {
		ok[a] = true
	}
	out := []string{}
	seen := map[string]bool{}
	for _, v := range in {
		v = strings.ToLower(strings.TrimSpace(v))
		if v == "" || seen[v] || (allowed != nil && !ok[v]) {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

// commission is rounded to the nearest taka; the hotel gets the rest.
func split(total int, percent float64) (commission, hotel int) {
	commission = int(math.Round(float64(total) * percent / 100))
	return commission, total - commission
}

func (s *Service) deleteFiles(ids []string, private bool) {
	if s.files == nil || len(ids) == 0 {
		return
	}
	go func() {
		for _, id := range ids {
			if err := s.files.Delete(context.Background(), id, private); err != nil {
				slog.Warn("hotel file delete failed", "public_id", id, "err", err)
			}
		}
	}()
}

func supportContacts(h *domain.Hotel) []dto.SupportContact {
	var list []domain.SupportContact
	if len(h.SupportContacts) > 0 {
		_ = json.Unmarshal(h.SupportContacts, &list)
	}
	out := make([]dto.SupportContact, 0, len(list))
	for _, c := range list {
		out = append(out, dto.SupportContact{Name: c.Name, Role: c.Role, Phone: c.Phone, Email: c.Email, WhatsApp: c.WhatsApp})
	}
	return out
}

func nights(b *domain.Booking) []dto.Night {
	var list []domain.Night
	if len(b.NightlyBreakdown) > 0 {
		_ = json.Unmarshal(b.NightlyBreakdown, &list)
	}
	out := make([]dto.Night, 0, len(list))
	for _, n := range list {
		out = append(out, dto.Night{Date: n.Date, Price: n.Price})
	}
	return out
}

func maskAccount(last4 *string) string {
	if last4 == nil {
		return ""
	}
	return "•••• " + *last4
}

// ================================================================== mappers

func toImages(list []domain.Image) []dto.ImageResponse {
	out := make([]dto.ImageResponse, 0, len(list))
	for i, im := range list {
		out = append(out, dto.ImageResponse{ID: im.ID.String(), URL: im.URL, Caption: im.Caption, Cover: i == 0})
	}
	return out
}

func toRoom(r *domain.RoomType) dto.RoomResponse {
	imgs := make([]dto.ImageResponse, 0, len(r.Images))
	for i, im := range r.Images {
		imgs = append(imgs, dto.ImageResponse{ID: im.ID.String(), URL: im.URL, Cover: i == 0})
	}
	services := []string(r.Services)
	if services == nil {
		services = []string{}
	}
	return dto.RoomResponse{ID: r.ID.String(), Name: r.Name, Category: r.Category, GuestType: r.GuestType, BedType: r.BedType,
		View: r.View, Description: r.Description, MaxAdults: r.MaxAdults, MaxChildren: r.MaxChildren, SizeSqft: r.SizeSqft,
		PricePerNight: r.PricePerNight, WeekendPrice: r.WeekendPrice, TotalRooms: r.TotalRooms,
		BreakfastIncluded: r.BreakfastIncluded, Refundable: r.Refundable, Services: services, IsActive: r.IsActive,
		Position: r.Position, Images: imgs}
}

func toCard(h *domain.Hotel) dto.HotelCard {
	c := dto.HotelCard{ID: h.ID.String(), Slug: h.Slug, Name: h.Name, Headline: h.Headline, PropertyType: h.PropertyType,
		StarRating: h.StarRating, CoverImageURL: h.CoverImageURL, Address: h.Address, Amenities: []string(h.Amenities),
		StartingPrice: h.MinPrice, MaxPrice: h.MaxPrice, Currency: domain.DefaultCurrency, RatingAvg: h.RatingAvg,
		RatingCount: h.RatingCount, IsFeatured: h.IsFeatured, Images: []string{}, NearbySpots: []dto.SpotRef{}}
	if c.Amenities == nil {
		c.Amenities = []string{}
	}
	for i, im := range h.Images {
		if i >= 5 {
			break
		}
		c.Images = append(c.Images, im.URL)
	}
	if h.Division != nil {
		c.Division = &dto.GeoRef{ID: h.Division.ID, Name: h.Division.Name, Slug: h.Division.Slug}
	}
	if h.District != nil {
		c.District = &dto.GeoRef{ID: h.District.ID, Name: h.District.Name, Slug: h.District.Slug}
	}
	for _, hs := range h.Spots {
		if hs.Spot == nil || hs.Spot.DeletedAt.Valid {
			continue
		}
		c.NearbySpots = append(c.NearbySpots, dto.SpotRef{ID: hs.Spot.ID.String(), Slug: hs.Spot.Slug, Title: hs.Spot.Title,
			CoverImageURL: hs.Spot.CoverImageURL, LocationName: hs.Spot.LocationName, DistanceKm: hs.DistanceKm})
	}
	return c
}

// toDetail: publicOnly hides inactive / deleted rooms.
func toDetail(h *domain.Hotel, publicOnly bool) dto.HotelResponse {
	res := dto.HotelResponse{HotelCard: toCard(h), Description: h.Description, Latitude: h.Latitude, Longitude: h.Longitude,
		GoogleMapURL: h.GoogleMapURL, CheckInTime: h.CheckInTime, CheckOutTime: h.CheckOutTime, Policies: h.Policies,
		CancellationPolicy: h.CancellationPolicy, Gallery: toImages(h.Images), Rooms: []dto.RoomResponse{},
		Support: dto.SupportResponse{Phone: h.SupportPhone, Email: h.SupportEmail, WhatsApp: h.SupportWhatsapp,
			Team: supportContacts(h)},
		LicenseVerified: h.Status == domain.HotelApproved && h.TradeLicensePublicID != nil, BookingCount: h.BookingCount}
	for i := range h.Rooms {
		r := &h.Rooms[i]
		if publicOnly && (!r.IsActive || r.DeletedAt.Valid) {
			continue
		}
		res.Rooms = append(res.Rooms, toRoom(r))
	}
	return res
}

func (s *Service) toMine(h *domain.Hotel) dto.MyHotelResponse {
	missing := Missing(h)
	res := dto.MyHotelResponse{HotelResponse: toDetail(h, false), Status: h.Status, StatusReason: h.StatusReason,
		SubmittedAt: tsp(h.SubmittedAt), ReviewedAt: tsp(h.ReviewedAt), DivisionID: h.DivisionID, DistrictID: h.DistrictID,
		UpazilaID: h.UpazilaID, TradeLicenseNumber: h.TradeLicenseNumber, HasTradeLicense: h.TradeLicensePublicID != nil,
		CommissionPercent: h.CommissionPercent, CommissionCustom: h.CommissionCustom, Missing: missing,
		CanSubmit: len(missing) == 0 && (h.Status == domain.HotelDraft || h.Status == domain.HotelRejected),
		CreatedAt: ts(h.CreatedAt)}
	if h.PayoutMethod != nil {
		res.PayoutAccount = &dto.PayoutAcct{Method: *h.PayoutMethod, AccountName: strOr(h.PayoutAccountName, ""),
			Masked: maskAccount(h.PayoutAccountLast4), BankName: h.PayoutBankName, Branch: h.PayoutBranch, Routing: h.PayoutRouting}
	}
	if h.Owner != nil {
		o := &dto.OwnerSummary{ID: h.Owner.ID.String(), Username: h.Owner.Username, Email: h.Owner.Email, Status: h.Owner.Status}
		if h.Owner.Profile != nil {
			o.FullName = h.Owner.Profile.FullName
		}
		res.Owner = o
	}
	return res
}

// Missing lists what still blocks "submit for verification".
func Missing(h *domain.Hotel) []string {
	m := []string{}
	if len(strings.TrimSpace(h.Description)) < 80 {
		m = append(m, "description")
	}
	if h.DistrictID == nil {
		m = append(m, "district")
	}
	if h.Address == nil {
		m = append(m, "address")
	}
	if h.GoogleMapURL == nil && (h.Latitude == nil || h.Longitude == nil) {
		m = append(m, "map_location")
	}
	if len(h.Images) < 3 {
		m = append(m, "photos")
	}
	rooms := 0
	for i := range h.Rooms {
		if h.Rooms[i].IsActive && !h.Rooms[i].DeletedAt.Valid && len(h.Rooms[i].Images) > 0 {
			rooms++
		}
	}
	if rooms == 0 {
		m = append(m, "rooms")
	}
	if h.TradeLicenseNumber == nil {
		m = append(m, "trade_license_number")
	}
	if h.TradeLicensePublicID == nil {
		m = append(m, "trade_license_file")
	}
	if h.SupportPhone == nil {
		m = append(m, "support_phone")
	}
	return m
}

func (s *Service) toBooking(b *domain.Booking, viewer string) dto.BookingResponse {
	r := dto.BookingResponse{ID: b.ID.String(), Code: b.Code, RoomTypeID: b.RoomTypeID.String(), RoomName: b.RoomName,
		CheckIn: b.CheckIn.Format(time.DateOnly), CheckOut: b.CheckOut.Format(time.DateOnly), Nights: b.Nights, Rooms: b.Rooms,
		Adults: b.Adults, Children: b.Children, GuestName: b.GuestName, GuestPhone: b.GuestPhone, GuestEmail: b.GuestEmail,
		SpecialRequest: b.SpecialRequest, NightlyBreakdown: nights(b), Subtotal: b.Subtotal, TotalAmount: b.TotalAmount, OriginalAmount: b.OriginalAmount, DiscountAmount: b.DiscountAmount, CouponHint: b.CouponHint,
		Currency: b.Currency, Status: b.Status, PaymentStatus: b.PaymentStatus, StatusReason: b.StatusReason,
		AcceptedAt:    tsp(b.AcceptedAt),
		HoldExpiresAt: tsp(b.HoldExpiresAt), PaidAt: tsp(b.PaidAt), CheckedInAt: tsp(b.CheckedInAt),
		CompletedAt: tsp(b.CompletedAt), CancelledAt: tsp(b.CancelledAt), CreatedAt: ts(b.CreatedAt), HasReview: b.HasReview}
	r.AdminVerification = adminVerification(b, viewer)
	if b.Status != domain.BookingPendingPayment && b.Status != domain.BookingRequested {
		r.HoldExpiresAt = nil
	}
	if b.Hotel != nil {
		h := &dto.BookingHotel{ID: b.Hotel.ID.String(), Slug: b.Hotel.Slug, Name: b.Hotel.Name, CoverImageURL: b.Hotel.CoverImageURL,
			Address: b.Hotel.Address, GoogleMapURL: b.Hotel.GoogleMapURL, CheckInTime: b.Hotel.CheckInTime,
			CheckOutTime: b.Hotel.CheckOutTime, StarRating: b.Hotel.StarRating}
		if b.Hotel.District != nil {
			h.District = &b.Hotel.District.Name
		}
		if b.PaymentStatus == domain.PayPaid || viewer != shared.RoleUser {
			h.SupportPhone, h.SupportEmail = b.Hotel.SupportPhone, b.Hotel.SupportEmail
		}
		r.Hotel = h
	}
	if b.Room != nil && len(b.Room.Images) > 0 {
		r.RoomImage = &b.Room.Images[0].URL
	}
	today := s.today()
	switch viewer {
	case shared.RoleUser:
		// pay only after the hotel confirmed; review only after the stay is over
		r.CanPay = b.Accepted() && (b.Status == domain.BookingPendingPayment || b.Status == domain.BookingExpired) &&
			b.PaymentStatus == domain.PayUnpaid && !b.CheckIn.Before(today)
		r.CanCancel = b.PaymentStatus == domain.PayUnpaid && (b.Status == domain.BookingRequested || b.Status == domain.BookingPendingPayment)
		r.CanReview = !b.HasReview && b.PaymentStatus == domain.PayPaid && b.Status == domain.BookingCompleted
	case shared.RoleHotel, shared.RoleAdmin:
		pct, ca, ha := b.CommissionPercent, b.CommissionAmount, b.HotelAmount
		r.CommissionPercent, r.CommissionAmount, r.HotelAmount = &pct, &ca, &ha
		if b.PayoutID != nil {
			v := b.PayoutID.String()
			r.PayoutID = &v
		}
		if b.User != nil {
			g := &dto.BookingGuest{ID: b.UserID.String(), FullName: b.User.FullName, AvatarURL: b.User.AvatarURL,
				CountryCode: b.User.CountryCode}
			if b.UserLogin != nil && (viewer == shared.RoleAdmin || b.PaymentStatus == domain.PayPaid) {
				g.Email = b.UserLogin.Email
			}
			r.Guest = g
		}
		paid := b.PaymentStatus == domain.PayPaid
		r.CanCheckIn = viewer == shared.RoleHotel && paid && b.Status == domain.BookingConfirmed && !today.Before(b.CheckIn)
		r.CanCheckOut = viewer == shared.RoleHotel && paid && b.Status == domain.BookingCheckedIn
		r.CanNoShow = viewer == shared.RoleHotel && paid && b.Status == domain.BookingConfirmed && !today.Before(b.CheckIn)
		open := b.Status == domain.BookingRequested && b.HoldExpiresAt != nil && b.HoldExpiresAt.After(time.Now())
		r.CanAccept, r.CanReject = viewer == shared.RoleHotel && open, viewer == shared.RoleHotel && open
		if viewer == shared.RoleAdmin {
			ok := s.bookingOK(b)
			r.IntegrityOK = &ok
			r.CanCancel = b.Status == domain.BookingRequested || b.Status == domain.BookingPendingPayment ||
				b.Status == domain.BookingConfirmed || b.Status == domain.BookingExpired
		}
	}
	return r
}

func (s *Service) toPayment(p *domain.Payment, events []domain.PaymentEvent) dto.PaymentResponse {
	r := dto.PaymentResponse{ID: p.ID.String(), TranID: p.TranID, Mode: p.Mode, BookingID: p.BookingID.String(),
		HotelID: p.HotelID.String(), PayerID: p.PayerID.String(), Amount: p.Amount, Currency: p.Currency, Status: p.Status,
		PgTxnID: p.PgTxnID, BankTxn: p.BankTxn, PaymentType: p.PaymentType, CardNumber: p.CardNumber, PaidAmount: p.PaidAmount,
		StoreAmount: p.StoreAmount, ProcessingCharge: p.ProcessingCharge, FailureReason: p.FailureReason,
		IntegrityOK: s.paymentOK(p), VerifiedAt: tsp(p.VerifiedAt), CreatedAt: ts(p.CreatedAt)}
	if p.Booking != nil {
		r.BookingCode = p.Booking.Code
	}
	if p.Hotel != nil {
		r.HotelName = p.Hotel.Name
	}
	if p.Payer != nil {
		r.PayerName = p.Payer.FullName
	}
	for _, e := range events {
		pe := dto.PaymentEvent{Event: e.Event, CreatedAt: ts(e.CreatedAt)}
		if len(e.Payload) > 0 {
			var v any
			if json.Unmarshal(e.Payload, &v) == nil {
				pe.Payload = v
			}
		}
		if e.IPAddress != nil {
			pe.IPAddress = *e.IPAddress
		}
		r.Events = append(r.Events, pe)
	}
	return r
}

func (s *Service) toPayout(p *domain.Payout) dto.PayoutResponse {
	r := dto.PayoutResponse{ID: p.ID.String(), Code: p.Code, HotelID: p.HotelID.String(), Amount: p.Amount,
		GrossAmount: p.GrossAmount, Commission: p.Commission, Currency: p.Currency, BookingCount: p.BookingCount,
		Method: p.Method, Reference: p.Reference, Note: p.Note, AccountSnapshot: p.AccountSnapshot,
		IntegrityOK: s.payoutOK(p), CreatedAt: ts(p.CreatedAt)}
	if p.Hotel != nil {
		r.HotelName = p.Hotel.Name
	}
	return r
}

func toReview(r *domain.Review, now time.Time) dto.ReviewResponse {
	imgs := make([]dto.ImageResponse, 0, len(r.Images))
	for i, im := range r.Images {
		imgs = append(imgs, dto.ImageResponse{ID: im.ID.String(), URL: im.URL, Cover: i == 0})
	}
	out := dto.ReviewResponse{ID: r.ID.String(), HotelID: r.HotelID.String(), BookingID: r.BookingID.String(),
		Rating: r.Rating, Title: r.Title, Comment: r.Comment, Images: imgs, HotelReply: r.HotelReply,
		RepliedAt: tsp(r.RepliedAt), IsVisible: r.IsVisible, Editable: now.Before(r.EditableUntil),
		EditableUntil: ts(r.EditableUntil), CreatedAt: ts(r.CreatedAt), UpdatedAt: ts(r.UpdatedAt)}
	if r.Author != nil {
		out.Author = dto.ReviewAuthor{FullName: r.Author.FullName, AvatarURL: r.Author.AvatarURL, CountryCode: r.Author.CountryCode}
	}
	if r.Hotel != nil {
		out.HotelName = r.Hotel.Name
	}
	if r.Booking != nil {
		out.RoomName = r.Booking.RoomName
		out.StayMonth = r.Booking.CheckIn.Format("2006-01")
	}
	return out
}

func toStats(st *domain.HotelStats, daysInMonth int) dto.HotelStats {
	out := dto.HotelStats{TotalBookings: st.TotalBookings, ActiveBookings: st.ActiveBookings,
		UpcomingCheckIns: st.UpcomingCheckIns, TodayCheckIns: st.TodayCheckIns, TodayCheckOuts: st.TodayCheckOuts,
		InHouse: st.InHouse, PendingPayment: st.PendingPayment, PendingRequests: st.PendingRequests, Cancelled: st.Cancelled, GrossRevenue: st.GrossRevenue,
		Commission: st.Commission, HotelEarnings: st.HotelEarnings, PaidOut: st.PaidOut, PendingPayout: st.PendingPayout,
		UpcomingEarnings: st.UpcomingEarnings, RoomNightsBooked: st.RoomNightsBooked, RoomNightsMonth: st.RoomNightsMonth,
		RoomInventory: st.RoomInventory, Months: toMonths(st.Months)}
	if cap := st.RoomInventory * int64(daysInMonth); cap > 0 {
		out.OccupancyMonth = math.Round(float64(st.RoomNightsMonth)/float64(cap)*1000) / 10
	}
	return out
}

func toMonths(in []domain.MonthStat) []dto.MonthStat {
	out := make([]dto.MonthStat, 0, len(in))
	for _, m := range in {
		out = append(out, dto.MonthStat{Month: m.Month, Bookings: m.Bookings, Revenue: m.Revenue, Earnings: m.Earnings})
	}
	return out
}

func daysIn(t time.Time) int {
	return time.Date(t.Year(), t.Month()+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

func money(n int) string { return fmt.Sprintf("৳%d", n) }

// Exported signers (used by the demo seeder so seeded money rows verify like real ones).
func (s *Service) SignBooking(b *domain.Booking) string { return s.bookingHash(b) }
func (s *Service) SignPayment(p *domain.Payment) string { return s.paymentHash(p) }
func (s *Service) SignPayout(p *domain.Payout) string   { return s.payoutHash(p) }

// Split is the commission / hotel share of a total (rounded to the taka).
func Split(total int, percent float64) (int, int) { return split(total, percent) }
