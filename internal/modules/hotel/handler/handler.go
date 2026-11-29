// Package handler is the HTTP layer of the hotel module. Its swagger annotations build the
// SEPARATE hotel API document (docs/hotel, served at /swagger-hotel/index.html).
package handler

import (
	"context"
	"net/http"
	"strings"

	"cholobangladesh-server/internal/modules/hotel/domain"
	"cholobangladesh-server/internal/modules/hotel/dto"
	"cholobangladesh-server/internal/modules/hotel/service"
	userdomain "cholobangladesh-server/internal/modules/user/domain"
	userdto "cholobangladesh-server/internal/modules/user/dto"
	"cholobangladesh-server/internal/shared/web"
	"cholobangladesh-server/pkg/response"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// Accounts is the part of the user module the hotel sign-up / login uses.
type Accounts interface {
	SendHotelRegistrationOTP(ctx context.Context, email string, meta userdomain.RequestMeta) (*userdto.OTPSentResponse, error)
	VerifyHotelRegistrationOTP(ctx context.Context, email, code string) (*userdto.VerificationTicketResponse, error)
	CompleteHotelRegistration(ctx context.Context, req userdto.CompleteHotelRegistrationRequest, meta userdomain.RequestMeta) (*userdto.AuthResponse, error)
	LoginAs(ctx context.Context, role userdomain.Role, req userdto.LoginRequest, meta userdomain.RequestMeta) (*userdto.AuthResponse, error)
}

type Handler struct {
	svc      *service.Service
	accounts Accounts
}

func New(svc *service.Service, accounts Accounts) *Handler {
	return &Handler{svc: svc, accounts: accounts}
}

func reply(c *gin.Context, status int, msg string, data any, err error) {
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OK(c, status, msg, data)
}

func withID(c *gin.Context, name string, fn func(id uuid.UUID)) {
	if id, ok := web.UUIDParam(c, name); ok {
		fn(id)
	}
}

func meta(c *gin.Context) userdomain.RequestMeta {
	return userdomain.RequestMeta{IP: c.ClientIP(), UserAgent: c.Request.UserAgent()}
}

// idOrSlug accepts a UUID or a slug (letters, digits, dashes) only.
func idOrSlug(c *gin.Context) (string, bool) {
	v := strings.TrimSpace(c.Param("idOrSlug"))
	if v == "" || len(v) > 140 {
		response.Fail(c, domain.ErrHotelNotFound)
		return "", false
	}
	for _, r := range v {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
			response.Fail(c, domain.ErrHotelNotFound)
			return "", false
		}
	}
	return v, true
}

// ================================================================== H1. hotel accounts

// SendOTP godoc
//
//	@Summary		Hotel sign-up · Step 1 — send e-mail OTP
//	@Description	Sends a 6-digit code to the hotel's e-mail. `EMAIL_ALREADY_REGISTERED` (409) if the e-mail has an account.
//	@Description	Requires `X-Captcha-Token` when captcha is enabled. In development the code is `DEV_OTP_CODE` (123456).
//	@Tags			H1. Hotel accounts
//	@Accept			json
//	@Produce		json
//	@Param			X-Captcha-Token	header		string					false	"Cloudflare Turnstile token"
//	@Param			body			body		userdto.EmailOTPRequest	true	"E-mail"
//	@Success		200				{object}	response.Body{data=userdto.OTPSentResponse}
//	@Failure		409				{object}	response.ErrorResponse	"EMAIL_ALREADY_REGISTERED"
//	@Failure		429				{object}	response.ErrorResponse	"OTP_COOLDOWN | RATE_LIMITED"
//	@Router			/hotel-auth/register/send-otp [post]
func (h *Handler) SendOTP(c *gin.Context) {
	var req userdto.EmailOTPRequest
	if !web.BindJSON(c, &req) {
		return
	}
	res, err := h.accounts.SendHotelRegistrationOTP(c.Request.Context(), req.Email, meta(c))
	reply(c, http.StatusOK, "verification code sent", res, err)
}

// VerifyOTP godoc
//
//	@Summary		Hotel sign-up · Step 2 — verify e-mail OTP
//	@Description	Returns a single-use `token` (registration_token) for step 3.
//	@Tags			H1. Hotel accounts
//	@Accept			json
//	@Produce		json
//	@Param			body	body		userdto.EmailOTPVerifyRequest	true	"E-mail + OTP"
//	@Success		200		{object}	response.Body{data=userdto.VerificationTicketResponse}
//	@Failure		400		{object}	response.ErrorResponse	"OTP_INVALID | OTP_EXPIRED"
//	@Router			/hotel-auth/register/verify-otp [post]
func (h *Handler) VerifyOTP(c *gin.Context) {
	var req userdto.EmailOTPVerifyRequest
	if !web.BindJSON(c, &req) {
		return
	}
	res, err := h.accounts.VerifyHotelRegistrationOTP(c.Request.Context(), req.Email, req.OTP)
	reply(c, http.StatusOK, "email verified", res, err)
}

// Complete godoc
//
//	@Summary		Hotel sign-up · Step 3 — create the hotel account
//	@Description	Creates a `hotel` account (username + password) and its **draft** listing, then logs in.
//	@Description	Next: fill the listing in the hotel portal and `POST /hotel-portal/hotel/submit` for verification.
//	@Tags			H1. Hotel accounts
//	@Accept			json
//	@Produce		json
//	@Param			body	body		userdto.CompleteHotelRegistrationRequest	true	"Account"
//	@Success		201		{object}	response.Body{data=userdto.AuthResponse}
//	@Failure		409		{object}	response.ErrorResponse	"USERNAME_TAKEN | EMAIL_ALREADY_REGISTERED"
//	@Failure		422		{object}	response.ErrorResponse	"VALIDATION_ERROR | USERNAME_INVALID"
//	@Router			/hotel-auth/register/complete [post]
func (h *Handler) Complete(c *gin.Context) {
	var req userdto.CompleteHotelRegistrationRequest
	if !web.BindJSON(c, &req) {
		return
	}
	res, err := h.accounts.CompleteHotelRegistration(c.Request.Context(), req, meta(c))
	if err == nil {
		if uid, perr := uuid.Parse(res.User.ID); perr == nil {
			_, _ = h.svc.EnsureHotel(c.Request.Context(), uid, req.HotelName)
		}
	}
	reply(c, http.StatusCreated, "hotel account created", res, err)
}

// Login godoc
//
//	@Summary		Hotel portal login (username/e-mail + password)
//	@Description	Only `hotel` accounts can sign in here (`WRONG_ACCOUNT_TYPE` otherwise — no session is created).
//	@Description	Same lockout rules as the main login. Refresh with `POST /auth/token/refresh`, log out with `POST /auth/logout`.
//	@Tags			H1. Hotel accounts
//	@Accept			json
//	@Produce		json
//	@Param			X-Captcha-Token	header		string				false	"Cloudflare Turnstile token"
//	@Param			body			body		userdto.LoginRequest	true	"Credentials (identifier = e-mail)"
//	@Success		200				{object}	response.Body{data=userdto.AuthResponse}
//	@Failure		401				{object}	response.ErrorResponse	"INVALID_CREDENTIALS"
//	@Failure		403				{object}	response.ErrorResponse	"WRONG_ACCOUNT_TYPE | ACCOUNT_SUSPENDED"
//	@Failure		429				{object}	response.ErrorResponse	"ACCOUNT_TEMPORARILY_LOCKED"
//	@Router			/hotel-auth/login [post]
func (h *Handler) Login(c *gin.Context) {
	var req userdto.LoginRequest
	if !web.BindJSON(c, &req) {
		return
	}
	res, err := h.accounts.LoginAs(c.Request.Context(), userdomain.RoleHotel, req, meta(c))
	reply(c, http.StatusOK, "logged in", res, err)
}

// ================================================================== H2. public

// List godoc
//
//	@Summary		Search hotels (live hotels only)
//	@Description	Filter by `division_id`, `district_id`, `spot` (tourist spot id or slug), price range, hotel class,
//	@Description	property type, guest type (family / couple / bachelor…), room category, amenities, guests and
//	@Description	**availability** (`check_in` + `check_out` [+ `rooms`]: only hotels with free rooms for the whole stay).
//	@Description	`q` searches name, address, district and nearby spot. Sorts: recommended, price_low, price_high, rating, stars, popular, newest.
//	@Tags			H2. Hotels · Public
//	@Produce		json
//	@Param			query	query		dto.HotelQuery	false	"Filters"
//	@Success		200		{object}	response.Body{data=dto.HotelPage}
//	@Router			/hotels [get]
func (h *Handler) List(c *gin.Context) {
	var q dto.HotelQuery
	if !web.BindQuery(c, &q) {
		return
	}
	res, err := h.svc.List(c.Request.Context(), q)
	reply(c, http.StatusOK, "", res, err)
}

// Options godoc
//
//	@Summary	Filter & form options (property types, room categories, amenities, price range…)
//	@Tags		H2. Hotels · Public
//	@Produce	json
//	@Success	200	{object}	response.Body{data=dto.OptionsResponse}
//	@Router		/hotels/options [get]
func (h *Handler) Options(c *gin.Context) {
	res, err := h.svc.Options(c.Request.Context())
	reply(c, http.StatusOK, "", res, err)
}

// Get godoc
//
//	@Summary	Hotel details (gallery, room types with photos, support contacts, nearby spots)
//	@Tags		H2. Hotels · Public
//	@Produce	json
//	@Param		idOrSlug	path		string	true	"Hotel ID or slug"
//	@Success	200			{object}	response.Body{data=dto.HotelResponse}
//	@Failure	404			{object}	response.ErrorResponse	"HOTEL_NOT_FOUND"
//	@Router		/hotels/{idOrSlug} [get]
func (h *Handler) Get(c *gin.Context) {
	v, ok := idOrSlug(c)
	if !ok {
		return
	}
	res, err := h.svc.Get(c.Request.Context(), v)
	reply(c, http.StatusOK, "", res, err)
}

// Availability godoc
//
//	@Summary		Room availability & price for a stay
//	@Description	For each room type: rooms free for the WHOLE stay (`available`), number of `nights`, and
//	@Description	`stay_total` = all nights × `rooms` (Thu/Fri nights use the weekend price).
//	@Tags			H2. Hotels · Public
//	@Produce		json
//	@Param			idOrSlug	path		string					true	"Hotel ID or slug"
//	@Param			query		query		dto.AvailabilityQuery	true	"Stay"
//	@Success		200			{object}	response.Body{data=dto.AvailabilityResponse}
//	@Failure		422			{object}	response.ErrorResponse	"INVALID_STAY_DATES | CHECK_IN_IN_PAST"
//	@Router			/hotels/{idOrSlug}/availability [get]
func (h *Handler) Availability(c *gin.Context) {
	v, ok := idOrSlug(c)
	if !ok {
		return
	}
	var q dto.AvailabilityQuery
	if !web.BindQuery(c, &q) {
		return
	}
	res, err := h.svc.Availability(c.Request.Context(), v, q)
	reply(c, http.StatusOK, "", res, err)
}

// Reviews godoc
//
//	@Summary	Guest reviews of a hotel (with rating breakdown)
//	@Tags		H2. Hotels · Public
//	@Produce	json
//	@Param		idOrSlug	path		string			true	"Hotel ID or slug"
//	@Param		query		query		dto.ReviewQuery	false	"Paging"
//	@Success	200			{object}	response.Body{data=dto.ReviewList}
//	@Router		/hotels/{idOrSlug}/reviews [get]
func (h *Handler) Reviews(c *gin.Context) {
	v, ok := idOrSlug(c)
	if !ok {
		return
	}
	var q dto.ReviewQuery
	if !web.BindQuery(c, &q) {
		return
	}
	res, err := h.svc.Reviews(c.Request.Context(), v, q)
	reply(c, http.StatusOK, "", res, err)
}

// Calendar godoc
//
//	@Summary		Availability calendar (per night) for the date-range picker
//	@Description	For every night from `from` (default today) for `days` nights (default 62, max 92): rooms free per room type
//	@Description	and that night's price (Thu/Fri = weekend price). `available` = at least one room free; `min_price` = cheapest free room.
//	@Description	Pass `room_type_id` to get one room type only. Rooms held by requests / unpaid confirmations count as taken.
//	@Tags			H2. Hotels · Public
//	@Produce		json
//	@Param			idOrSlug	path		string				true	"Hotel ID or slug"
//	@Param			query		query		dto.CalendarQuery	false	"Range"
//	@Success		200			{object}	response.Body{data=dto.CalendarResponse}
//	@Router			/hotels/{idOrSlug}/calendar [get]
func (h *Handler) Calendar(c *gin.Context) {
	v, ok := idOrSlug(c)
	if !ok {
		return
	}
	var q dto.CalendarQuery
	if !web.BindQuery(c, &q) {
		return
	}
	res, err := h.svc.Calendar(c.Request.Context(), v, q)
	reply(c, http.StatusOK, "", res, err)
}
