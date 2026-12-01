package coupon

import (
	"net/http"
	"time"

	"cholobangladesh-server/pkg/apperror"
)

// Errors the traveller sees (messages are shown as-is in the booking page).
var (
	ErrInvalid       = apperror.New(http.StatusUnprocessableEntity, "COUPON_INVALID", "this coupon code is not valid")
	ErrExpired       = apperror.New(http.StatusUnprocessableEntity, "COUPON_EXPIRED", "coupon time expired — this coupon is no longer valid")
	ErrNotStarted    = apperror.New(http.StatusUnprocessableEntity, "COUPON_NOT_STARTED", "this coupon is not active yet")
	ErrPaused        = apperror.New(http.StatusUnprocessableEntity, "COUPON_PAUSED", "this coupon is currently not available")
	ErrWrongDistrict = apperror.New(http.StatusUnprocessableEntity, "COUPON_WRONG_DISTRICT", "this coupon does not work for this place")
	ErrWrongKind     = apperror.New(http.StatusUnprocessableEntity, "COUPON_WRONG_KIND", "this coupon does not work for this kind of booking")
	ErrMinAmount     = apperror.New(http.StatusUnprocessableEntity, "COUPON_MIN_AMOUNT", "the booking total is below this coupon's minimum")
	ErrLimit         = apperror.New(http.StatusUnprocessableEntity, "COUPON_LIMIT_REACHED", "this coupon has been fully used")
	ErrUserLimit     = apperror.New(http.StatusUnprocessableEntity, "COUPON_USER_LIMIT", "you have already used this coupon")
	ErrClosed        = apperror.New(http.StatusConflict, "COUPON_BOOKING_CLOSED", "coupons can only be applied before the booking is paid")
	ErrAttempts      = apperror.New(http.StatusTooManyRequests, "COUPON_TOO_MANY_ATTEMPTS", "too many wrong coupon codes — try again in 15 minutes")
	ErrNotFound      = apperror.New(http.StatusNotFound, "COUPON_NOT_FOUND", "coupon not found")
	ErrBooking       = apperror.New(http.StatusNotFound, "BOOKING_NOT_FOUND", "booking not found")
	ErrCodeTaken     = apperror.New(http.StatusConflict, "COUPON_CODE_TAKEN", "a coupon with this code already exists")
	ErrBadWindow     = apperror.New(http.StatusUnprocessableEntity, "COUPON_BAD_WINDOW", "the end time must be after the start time")
	ErrBadValue      = apperror.New(http.StatusUnprocessableEntity, "COUPON_BAD_VALUE", "a percentage discount must be between 1 and 90")
	ErrBadDistrict   = apperror.New(http.StatusUnprocessableEntity, "COUPON_BAD_DISTRICT", "unknown district")
)

// ------------------------------------------------------------------ traveller

type ApplyRequest struct {
	Kind      string `json:"kind" binding:"required,oneof=guide hotel" example:"guide"`
	BookingID string `json:"booking_id" binding:"required,uuid"`
	Code      string `json:"code" binding:"required,min=4,max=32" example:"COXSUMMER25"`
}

type RemoveRequest struct {
	Kind      string `json:"kind" binding:"required,oneof=guide hotel"`
	BookingID string `json:"booking_id" binding:"required,uuid"`
}

// Quote: what the traveller pays now. The server already wrote it onto the booking.
type Quote struct {
	Title        string    `json:"title" example:"Cox's Bazar winter offer"`
	Hint         string    `json:"hint" example:"COX•••25"`
	DistrictName string    `json:"district_name" example:"Cox's Bazar"`
	BaseAmount   int       `json:"base_amount" example:"6000"`
	Discount     int       `json:"discount" example:"600"`
	TotalAmount  int       `json:"total_amount" example:"5400"`
	EndsAt       time.Time `json:"ends_at"`
}

// ------------------------------------------------------------------ admin

type CouponRequest struct {
	// Optional: leave empty to generate a strong random code. Letters, digits and dashes.
	Code          string    `json:"code" binding:"omitempty,min=4,max=32" example:"COXSUMMER25"`
	Title         string    `json:"title" binding:"required,min=3,max=120" example:"Cox's Bazar winter offer"`
	Description   string    `json:"description" binding:"omitempty,max=500"`
	DistrictID    int64     `json:"district_id" binding:"required,gte=1" example:"9"`
	AppliesTo     string    `json:"applies_to" binding:"required,oneof=guide hotel both" example:"both"`
	DiscountType  string    `json:"discount_type" binding:"required,oneof=percent fixed" example:"percent"`
	DiscountValue int       `json:"discount_value" binding:"required,gte=1,lte=1000000" example:"10"`
	MaxDiscount   *int      `json:"max_discount" binding:"omitempty,gte=1,lte=1000000" example:"1500"`
	MinAmount     int       `json:"min_amount" binding:"gte=0,lte=10000000" example:"2000"`
	StartsAt      time.Time `json:"starts_at" binding:"required"`
	EndsAt        time.Time `json:"ends_at" binding:"required"`
	UsageLimit    *int      `json:"usage_limit" binding:"omitempty,gte=1,lte=1000000" example:"200"`
	PerUserLimit  int       `json:"per_user_limit" binding:"omitempty,gte=1,lte=100" example:"1"`
}

type UpdateRequest struct {
	Title         *string    `json:"title" binding:"omitempty,min=3,max=120"`
	Description   *string    `json:"description" binding:"omitempty,max=500"`
	DiscountType  *string    `json:"discount_type" binding:"omitempty,oneof=percent fixed"`
	DiscountValue *int       `json:"discount_value" binding:"omitempty,gte=1,lte=1000000"`
	MaxDiscount   *int       `json:"max_discount" binding:"omitempty,gte=0,lte=1000000"` // 0 = no cap
	MinAmount     *int       `json:"min_amount" binding:"omitempty,gte=0,lte=10000000"`
	StartsAt      *time.Time `json:"starts_at"`
	EndsAt        *time.Time `json:"ends_at"`
	UsageLimit    *int       `json:"usage_limit" binding:"omitempty,gte=0,lte=1000000"` // 0 = unlimited
	PerUserLimit  *int       `json:"per_user_limit" binding:"omitempty,gte=1,lte=100"`
	Status        *string    `json:"status" binding:"omitempty,oneof=active paused"`
}

type ListQuery struct {
	DistrictID int64  `form:"district_id" binding:"omitempty,gte=1"`
	State      string `form:"state" binding:"omitempty,oneof=live scheduled expired paused"`
	Q          string `form:"q" binding:"omitempty,max=100"`
	Page       int    `form:"page" binding:"omitempty,gte=1"`
	Limit      int    `form:"limit" binding:"omitempty,gte=1,lte=100"`
}

type CouponResponse struct {
	ID            string    `json:"id"`
	Hint          string    `json:"hint" example:"COX•••25"`
	Title         string    `json:"title"`
	Description   *string   `json:"description,omitempty"`
	DistrictID    int64     `json:"district_id"`
	DistrictName  string    `json:"district_name"`
	AppliesTo     string    `json:"applies_to"`
	DiscountType  string    `json:"discount_type"`
	DiscountValue int       `json:"discount_value"`
	MaxDiscount   *int      `json:"max_discount,omitempty"`
	MinAmount     int       `json:"min_amount"`
	StartsAt      time.Time `json:"starts_at"`
	EndsAt        time.Time `json:"ends_at"`
	UsageLimit    *int      `json:"usage_limit,omitempty"`
	PerUserLimit  int       `json:"per_user_limit"`
	Status        string    `json:"status"`         // active | paused
	State         string    `json:"state"`          // live | scheduled | expired | paused
	Used          int64     `json:"used"`           // paid bookings
	Pending       int64     `json:"pending"`        // applied, not paid yet
	DiscountGiven int64     `json:"discount_given"` // ৳ on paid bookings
	CreatedBy     string    `json:"created_by"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// CreatedResponse carries the plain code ONCE — it is never stored or shown again.
type CreatedResponse struct {
	Coupon CouponResponse `json:"coupon"`
	Code   string         `json:"code" example:"COX-7K2M9Q"`
}

type RedemptionResponse struct {
	ID            string    `json:"id"`
	Kind          string    `json:"kind"` // guide | hotel
	BookingID     string    `json:"booking_id"`
	BookingCode   string    `json:"booking_code"`
	UserID        string    `json:"user_id"`
	UserName      string    `json:"user_name"`
	BaseAmount    int       `json:"base_amount"`
	Discount      int       `json:"discount"`
	Status        string    `json:"status"`         // applied | removed
	Payment       string    `json:"payment_status"` // the booking's payment status
	BookingStatus string    `json:"booking_status"`
	RemovedReason *string   `json:"removed_reason,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
}
