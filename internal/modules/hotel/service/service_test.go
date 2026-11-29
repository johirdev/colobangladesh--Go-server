package service

import (
	"testing"
	"time"

	"cholobangladesh-server/internal/modules/hotel/domain"

	"github.com/google/uuid"
)

func TestPriceUsesWeekendRateOnThursdayAndFriday(t *testing.T) {
	wk := 1200
	r := &domain.RoomType{PricePerNight: 1000, WeekendPrice: &wk}
	in := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC) // Wednesday
	out := in.AddDate(0, 0, 4)                         // Wed, Thu, Fri, Sat nights
	nights, total := price(r, in, out)
	if len(nights) != 4 || total != 1000+1200+1200+1000 {
		t.Fatalf("got %d nights, total %d", len(nights), total)
	}
}

func TestSplitAlwaysAddsUp(t *testing.T) {
	for _, tc := range []struct {
		total int
		pct   float64
	}{{26500, 10}, {999, 12.5}, {1, 10}, {180000, 0}, {7777, 50}} {
		c, h := split(tc.total, tc.pct)
		if c+h != tc.total || c < 0 || h < 0 {
			t.Fatalf("split(%d, %v) = %d + %d", tc.total, tc.pct, c, h)
		}
	}
}

func TestParseRatingHalfSteps(t *testing.T) {
	for _, ok := range []string{"1", "3.5", "4.5", "5"} {
		if _, err := parseRating(ok); err != nil {
			t.Errorf("%s should be valid", ok)
		}
	}
	for _, bad := range []string{"0", "0.5", "4.3", "5.5", "abc", ""} {
		if _, err := parseRating(bad); err == nil {
			t.Errorf("%q should be rejected", bad)
		}
	}
}

func TestBookingTransitions(t *testing.T) {
	if !domain.CanTransition(domain.BookingConfirmed, domain.BookingCheckedIn) {
		t.Fatal("confirmed → checked_in must be allowed")
	}
	if domain.CanTransition(domain.BookingCompleted, domain.BookingCancelled) {
		t.Fatal("completed stays can never be cancelled")
	}
	if domain.CanTransition(domain.BookingCancelled, domain.BookingConfirmed) {
		t.Fatal("cancelled bookings can never be confirmed")
	}
}

func TestLedgerDetectsTampering(t *testing.T) {
	s := New(Options{LedgerKey: DeriveLedgerKey([]byte("0123456789abcdef0123456789abcdef"))})
	b := &domain.Booking{ID: uuid.New(), HotelID: uuid.New(), UserID: uuid.New(), OwnerID: uuid.New(), RoomTypeID: uuid.New(),
		CheckIn: time.Now(), CheckOut: time.Now().AddDate(0, 0, 2), Rooms: 1, TotalAmount: 10000, Currency: "BDT",
		CommissionAmount: 1000, HotelAmount: 9000}
	b.IntegrityHash = s.bookingHash(b)
	if !s.bookingOK(b) {
		t.Fatal("fresh booking must verify")
	}
	b.HotelAmount += 5000
	if s.bookingOK(b) {
		t.Fatal("a changed hotel amount must fail the integrity check")
	}
	other := New(Options{LedgerKey: DeriveLedgerKey([]byte("another-key-another-key-another!!"))})
	b.HotelAmount -= 5000
	if other.bookingOK(b) {
		t.Fatal("a hash made with another key must not verify")
	}
}

func TestMissingBlocksIncompleteListing(t *testing.T) {
	h := &domain.Hotel{}
	if len(Missing(h)) < 5 {
		t.Fatal("an empty listing must report what is missing")
	}
}

func TestRequestFlowTransitions(t *testing.T) {
	ok := [][2]string{
		{domain.BookingRequested, domain.BookingPendingPayment}, // hotel confirms
		{domain.BookingRequested, domain.BookingRejected},       // hotel declines
		{domain.BookingRequested, domain.BookingExpired},        // no answer in time
		{domain.BookingPendingPayment, domain.BookingConfirmed}, // guest paid
	}
	for _, p := range ok {
		if !domain.CanTransition(p[0], p[1]) {
			t.Errorf("%s → %s must be allowed", p[0], p[1])
		}
	}
	if domain.CanTransition(domain.BookingRequested, domain.BookingConfirmed) {
		t.Fatal("a request can never be confirmed without the hotel accepting and the guest paying")
	}
	if domain.CanTransition(domain.BookingRejected, domain.BookingPendingPayment) {
		t.Fatal("a declined request cannot be reopened")
	}
}
