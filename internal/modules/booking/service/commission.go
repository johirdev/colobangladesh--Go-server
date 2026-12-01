package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"log/slog"
	"math"
	"strconv"
	"time"

	"cholobangladesh-server/internal/modules/booking/domain"
	"cholobangladesh-server/internal/modules/booking/dto"
	"cholobangladesh-server/internal/shared"
	"cholobangladesh-server/pkg/secure"

	"github.com/google/uuid"
)

// ============================================================================
// Platform commission on guide bookings (Fiverr-style).
// When the payment is CONFIRMED (aamarPay success or an admin verifying a bKash TrxID) the current signed
// platform rate is frozen onto the booking:  commission_amount + guide_amount = total_amount,
// signed in money_hash so any later edit of the split is detected (integrity_ok = false).
// ============================================================================

// DeriveLedgerKey: the guide-ledger signing key (separate from every other derived key).
func DeriveLedgerKey(master []byte) []byte {
	m := hmac.New(sha256.New, master)
	m.Write([]byte("cholobangladesh/guide-ledger/v1"))
	return m.Sum(nil)
}

func pctStr(p float64) string { return strconv.FormatFloat(math.Round(p*100)/100, 'f', 2, 64) }

func (s *Service) moneyHash(id uuid.UUID, total, commission, guide int, pct float64, rate *uuid.UUID, at time.Time) string {
	rid := ""
	if rate != nil {
		rid = rate.String()
	}
	return secure.HMACHex(s.ledgerKey, "guide_booking_split", id.String(), strconv.Itoa(total), strconv.Itoa(commission),
		strconv.Itoa(guide), pctStr(pct), rid, at.UTC().Format(time.RFC3339Nano))
}

// currentRate: the signed platform rate; if the finance module cannot give one, the platform default is used
// (a confirmed payment must never fail because of the rate lookup) and an alert is logged.
func (s *Service) currentRate(ctx context.Context) shared.CommissionRate {
	if s.rates != nil {
		if r, err := s.rates.Current(ctx, shared.CommissionGuide); err == nil {
			return r
		} else {
			slog.Error("commission: no valid guide rate, using the platform default", "err", err)
		}
	}
	return shared.CommissionRate{Percent: shared.DefaultGuideCommission}
}

// settle freezes the split. Call inside the transaction that marks the booking paid.
func (s *Service) settle(ctx context.Context, r domain.Repository, bookingID uuid.UUID) error {
	b, err := r.LockBooking(ctx, bookingID)
	if err != nil {
		return err
	}
	if b.SettledAt != nil {
		return nil // already settled (idempotent)
	}
	rate := s.currentRate(ctx)
	commission, guide := shared.SplitAmount(baseAmount(b), b.TotalAmount, rate.Percent)
	now := time.Now().UTC().Truncate(time.Microsecond)
	var rid *uuid.UUID
	if rate.ID != uuid.Nil {
		id := rate.ID
		rid = &id
	}
	pct := math.Round(rate.Percent*100) / 100
	return r.UpdateBooking(ctx, b.ID, map[string]any{"commission_percent": pct, "commission_amount": commission,
		"guide_amount": guide, "commission_rate_id": rid, "settled_at": now,
		"money_hash": s.moneyHash(b.ID, b.TotalAmount, commission, guide, pct, rid, now)})
}

func (s *Service) splitOK(b *domain.Booking) bool {
	if b.SettledAt == nil || b.CommissionAmount == nil || b.GuideAmount == nil || b.CommissionPercent == nil || b.MoneyHash == nil {
		return false
	}
	return secure.Equal(*b.MoneyHash, s.moneyHash(b.ID, b.TotalAmount, *b.CommissionAmount, *b.GuideAmount, *b.CommissionPercent, b.CommissionRateID, *b.SettledAt))
}

// earnings adds the split for the guide and admins (travellers never see it). Unpaid bookings get an
// estimate at the current rate, so the guide knows what they will earn.
func (s *Service) earnings(r *dto.BookingResponse, b *domain.Booking, role string, rate *shared.CommissionRate) {
	if role != shared.RoleGuide && role != shared.RoleAdmin {
		return
	}
	e := &dto.Earnings{}
	if b.SettledAt != nil && b.CommissionAmount != nil && b.GuideAmount != nil && b.CommissionPercent != nil {
		e.Settled, e.Percent, e.PlatformFee, e.GuideAmount, e.SettledAt = true, *b.CommissionPercent, *b.CommissionAmount, *b.GuideAmount, b.SettledAt
		if role == shared.RoleAdmin {
			ok := s.splitOK(b)
			e.IntegrityOK = &ok
		}
	} else {
		if rate == nil {
			cur := s.currentRate(context.Background())
			rate = &cur
		}
		fee, guide := shared.SplitAmount(baseAmount(b), b.TotalAmount, rate.Percent)
		e.Percent, e.PlatformFee, e.GuideAmount = rate.Percent, fee, guide
	}
	r.Earnings = e
}

// VerifySplit lets the wallet module check a booking's signed commission split before money moves.
func VerifySplit(key []byte, id uuid.UUID, total, commission, guide int, pct float64, rate *uuid.UUID, settledAt time.Time, hash string) bool {
	s := &Service{ledgerKey: key}
	return secure.Equal(hash, s.moneyHash(id, total, commission, guide, pct, rate, settledAt))
}
