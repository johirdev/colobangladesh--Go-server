package service

import (
	"context"

	"cholobangladesh-server/internal/modules/booking/domain"
	"cholobangladesh-server/internal/shared"

	"github.com/google/uuid"
)

// ============================================================================
// Guide bookings as coupon targets (implements shared.CouponTargets).
// The coupon module decides IF and HOW MUCH; this file only writes the price, under a row lock,
// so the amount the traveller pays always comes from the server.
// ============================================================================

var _ shared.CouponTargets = (*Service)(nil)

// couponOpen: the price may still change — unpaid and not finished / cancelled.
func couponOpen(b *domain.Booking) bool {
	return b.PaymentStatus == domain.PayUnpaid && (b.Status == domain.StatusPending || b.Status == domain.StatusAccepted)
}

func baseAmount(b *domain.Booking) int {
	if b.OriginalAmount != nil {
		return *b.OriginalAmount
	}
	return b.TotalAmount
}

func (s *Service) CouponTarget(ctx context.Context, bookingID uuid.UUID) (*shared.DiscountTarget, error) {
	b, err := s.repo.GetBooking(ctx, bookingID)
	if err != nil {
		return nil, domain.ErrBookingNotFound
	}
	district, err := s.repo.SpotDistrict(ctx, b.SpotID)
	if err != nil {
		return nil, err
	}
	return &shared.DiscountTarget{Kind: shared.CouponGuide, BookingID: b.ID, Code: b.Code, UserID: b.UserID, DistrictID: district,
		BaseAmount: baseAmount(b), Currency: b.Currency, Open: couponOpen(b)}, nil
}

// SetDiscount writes (or removes, d == nil) the coupon discount: total = base − discount.
func (s *Service) SetDiscount(ctx context.Context, bookingID uuid.UUID, d *shared.AppliedDiscount) error {
	return s.repo.Tx(ctx, func(r domain.Repository) error {
		b, err := r.LockBooking(ctx, bookingID)
		if err != nil {
			return domain.ErrBookingNotFound
		}
		if !couponOpen(b) {
			return domain.ErrAlreadyPaid
		}
		base := baseAmount(b)
		if d == nil {
			return r.UpdateBooking(ctx, b.ID, map[string]any{"total_amount": base, "original_amount": nil,
				"discount_amount": 0, "coupon_id": nil, "coupon_hint": nil})
		}
		if d.Amount <= 0 || d.Amount >= base {
			return domain.ErrAmountMismatch
		}
		return r.UpdateBooking(ctx, b.ID, map[string]any{"original_amount": base, "total_amount": base - d.Amount,
			"discount_amount": d.Amount, "coupon_id": d.CouponID, "coupon_hint": d.Hint})
	})
}
