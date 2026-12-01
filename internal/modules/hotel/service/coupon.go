package service

import (
	"context"

	"cholobangladesh-server/internal/modules/hotel/domain"
	"cholobangladesh-server/internal/shared"

	"github.com/google/uuid"
)

// ============================================================================
// Hotel stays as coupon targets (implements shared.CouponTargets).
// CholoBangladesh funds the discount: the hotel's share (hotel_amount) never changes, the platform's
// commission absorbs it (commission + hotel_amount = total still holds), and the money-row integrity
// hash is re-signed so the payment / payout checks stay valid.
// ============================================================================

var _ shared.CouponTargets = (*Service)(nil)

func hotelCouponOpen(b *domain.Booking) bool {
	return b.PaymentStatus == domain.PayUnpaid &&
		(b.Status == domain.BookingRequested || b.Status == domain.BookingPendingPayment || b.Status == domain.BookingExpired)
}

func hotelBase(b *domain.Booking) int {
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
	var district int64
	if b.Hotel != nil && b.Hotel.DistrictID != nil {
		district = int64(*b.Hotel.DistrictID)
	}
	return &shared.DiscountTarget{Kind: shared.CouponHotel, BookingID: b.ID, Code: b.Code, UserID: b.UserID, DistrictID: district,
		BaseAmount: hotelBase(b), Currency: b.Currency, Open: hotelCouponOpen(b)}, nil
}

func (s *Service) SetDiscount(ctx context.Context, bookingID uuid.UUID, d *shared.AppliedDiscount) error {
	err := s.repo.Tx(ctx, func(r domain.Repository) error {
		b, err := r.LockBooking(ctx, bookingID)
		if err != nil {
			return domain.ErrBookingNotFound
		}
		if !hotelCouponOpen(b) {
			return domain.ErrNotPayable
		}
		if !s.bookingOK(b) { // never re-sign a row that was tampered with
			s.integrityAlert(ctx, "booking", b.Code)
			return domain.ErrIntegrity
		}
		base := hotelBase(b)
		f := map[string]any{}
		if d == nil {
			b.TotalAmount = base
			f["original_amount"], f["discount_amount"], f["coupon_id"], f["coupon_hint"] = nil, 0, nil, nil
		} else {
			if d.Amount <= 0 || d.Amount >= base {
				return domain.ErrNotPayable
			}
			b.TotalAmount = base - d.Amount
			f["original_amount"], f["discount_amount"], f["coupon_id"], f["coupon_hint"] = base, d.Amount, d.CouponID, d.Hint
		}
		// the hotel keeps its full share; the platform's commission takes the discount
		b.CommissionAmount = b.TotalAmount - b.HotelAmount
		f["total_amount"], f["commission_amount"] = b.TotalAmount, b.CommissionAmount
		f["integrity_hash"] = s.bookingHash(b)
		return r.UpdateBooking(ctx, b.ID, f)
	})
	if err == nil {
		if b, e := s.repo.GetBooking(ctx, bookingID); e == nil {
			s.bookingEvent(ctx, b)
		}
	}
	return err
}

// platformRate: the current signed platform hotel commission (ok=false if the finance module has none).
func (s *Service) platformRate(ctx context.Context) (shared.CommissionRate, bool) {
	if s.rates == nil {
		return shared.CommissionRate{}, false
	}
	r, err := s.rates.Current(ctx, shared.CommissionHotel)
	return r, err == nil
}
