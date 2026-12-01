package shared

import (
	"context"
	"math"

	"github.com/google/uuid"
)

// ============================================================================
// Platform commission (owned by the finance module).
// The booking and hotel modules ask for the CURRENT rate and freeze it onto the booking:
//   guide bookings → when the payment is confirmed;  hotel stays → when the request is made.
// ============================================================================

const (
	CommissionGuide = "guide"
	CommissionHotel = "hotel"

	// Platform defaults (used until the CEO sets a rate).
	DefaultGuideCommission = 20.0
	DefaultHotelCommission = 10.0
)

// CommissionRate is one signed row of the rate history.
type CommissionRate struct {
	ID      uuid.UUID
	Percent float64
}

// CommissionRates is implemented by the finance module (cached, signature-checked).
type CommissionRates interface {
	Current(ctx context.Context, kind string) (CommissionRate, error)
}

// SplitAmount: platform fee on `base` (the price before any coupon), the rest goes to the guide / hotel.
// The fee is rounded to whole Taka. A platform-funded coupon comes out of the platform's side:
// commission = paid − provider, so commission + provider = paid always holds.
func SplitAmount(base, paid int, percent float64) (commission, provider int) {
	fee := int(math.Round(float64(base) * percent / 100))
	provider = base - fee
	if provider < 0 {
		provider = 0
	}
	return paid - provider, provider
}
