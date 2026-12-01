package shared

import (
	"context"

	"github.com/google/uuid"
)

// ============================================================================
// Coupons ↔ bookings contract.
//
// The coupon module owns codes, rules and redemptions. The booking and hotel modules own prices.
// They meet through these two small interfaces so neither imports the other:
//
//	coupon ──CouponTargets.SetDiscount()──▶ booking / hotel  (write the discount onto the booking)
//	booking / hotel ──CouponHook.Recheck()──▶ coupon          (re-validate right before payment)
// ============================================================================

const (
	CouponGuide = "guide" // guide (tour) bookings
	CouponHotel = "hotel" // hotel stays
)

// DiscountTarget is what the coupon module needs to know about a booking.
type DiscountTarget struct {
	Kind       string
	BookingID  uuid.UUID
	Code       string
	UserID     uuid.UUID
	DistrictID int64
	// BaseAmount: the price BEFORE any coupon (what the discount is calculated on).
	BaseAmount int
	Currency   string
	// Open: unpaid and still in a state where the price may change (otherwise coupons are refused).
	Open bool
}

// AppliedDiscount is written onto a booking (nil = remove the discount and restore the base price).
type AppliedDiscount struct {
	CouponID uuid.UUID
	Hint     string
	Amount   int
}

// CouponTargets is implemented by the booking service (guide) and the hotel service (hotel).
type CouponTargets interface {
	CouponTarget(ctx context.Context, bookingID uuid.UUID) (*DiscountTarget, error)
	SetDiscount(ctx context.Context, bookingID uuid.UUID, d *AppliedDiscount) error
}

// CouponRechecker is implemented by the coupon module.
type CouponRechecker interface {
	// Recheck re-validates the booking's applied coupon (window, status, limits, district) right before
	// payment. If it is no longer valid the discount is removed (base price restored) and an error such as
	// COUPON_EXPIRED is returned so the traveller sees why. No coupon → nil.
	Recheck(ctx context.Context, kind string, bookingID uuid.UUID) error
}

// CouponHook lets booking / hotel call the coupon module, which is built after them (set by main).
type CouponHook struct{ Impl CouponRechecker }

func (h *CouponHook) Recheck(ctx context.Context, kind string, bookingID uuid.UUID) error {
	if h == nil || h.Impl == nil {
		return nil
	}
	return h.Impl.Recheck(ctx, kind, bookingID)
}
