package dto

import (
	"time"

	"github.com/google/uuid"
)

// AdminUserOverview — GET /admin/users/{id}/overview: the account at a glance (activity as traveller,
// guide and hotel owner; money; safety; signed-in devices; recent account events). Admin only.
type AdminUserOverview struct {
	Stats          OverviewStats          `json:"stats"`
	TourBookings   []OverviewBooking      `json:"tour_bookings"`
	HotelBookings  []OverviewHotelBooking `json:"hotel_bookings"`
	Reviews        []OverviewReview       `json:"reviews"`
	Sessions       []OverviewSession      `json:"sessions"`
	Events         []OverviewEvent        `json:"events"`
	Withdrawals    []OverviewWithdrawal   `json:"withdrawals"`
	ReportsAgainst []OverviewReport       `json:"reports_against"`
}

// OverviewStats: counts and money totals (BDT) for the account.
type OverviewStats struct {
	// as a traveller — tour bookings
	TripsTotal     int64 `json:"trips_total"`
	TripsPending   int64 `json:"trips_pending"`
	TripsAccepted  int64 `json:"trips_accepted"`
	TripsCompleted int64 `json:"trips_completed"`
	TripsCancelled int64 `json:"trips_cancelled"` // cancelled + rejected
	TripsPaid      int64 `json:"trips_paid"`
	TripsSpent     int64 `json:"trips_spent"`
	// as a traveller — hotel bookings
	StaysTotal     int64 `json:"stays_total"`
	StaysActive    int64 `json:"stays_active"` // pending / confirmed / checked in
	StaysCompleted int64 `json:"stays_completed"`
	StaysCancelled int64 `json:"stays_cancelled"` // cancelled / rejected / expired
	StaysSpent     int64 `json:"stays_spent"`
	CouponsUsed    int64 `json:"coupons_used"`
	CouponsSaved   int64 `json:"coupons_saved"`
	ReviewsWritten int64 `json:"reviews_written"` // tour + hotel reviews
	// as a guide
	ToursTotal         int64    `json:"tours_total"`
	ToursPending       int64    `json:"tours_pending"`
	ToursAccepted      int64    `json:"tours_accepted"`
	ToursCompleted     int64    `json:"tours_completed"`
	ToursCancelled     int64    `json:"tours_cancelled"`
	GuideEarned        int64    `json:"guide_earned"`    // guide share of paid tours
	CommissionPaid     int64    `json:"commission_paid"` // platform commission on those
	GigsTotal          int64    `json:"gigs_total"`
	GigsActive         int64    `json:"gigs_active"`
	ReviewsReceived    int64    `json:"reviews_received"`
	RatingAvg          *float64 `json:"rating_avg,omitempty"`
	WalletBalance      *int64   `json:"wallet_balance,omitempty"` // nil = no wallet
	Withdrawn          int64    `json:"withdrawn"`
	WithdrawalsPending int64    `json:"withdrawals_pending"`
	// as a hotel owner
	HotelID   *uuid.UUID `json:"hotel_id,omitempty"`
	HotelName *string    `json:"hotel_name,omitempty"`
	HotelSlug *string    `json:"hotel_slug,omitempty"`
	// messages & safety
	Chats               int64 `json:"chats"`
	ReportsFiled        int64 `json:"reports_filed"`
	ReportsAgainst      int64 `json:"reports_against"`
	ActiveSessions      int64 `json:"active_sessions"`
	UnreadNotifications int64 `json:"unread_notifications"`
}

// OverviewBooking: a tour booking the user took part in (as traveller or as guide).
type OverviewBooking struct {
	ID            uuid.UUID `json:"id"`
	Code          string    `json:"code"`
	As            string    `json:"as"` // traveller | guide
	GigTitle      *string   `json:"gig_title,omitempty"`
	OtherID       uuid.UUID `json:"other_id"`
	OtherName     *string   `json:"other_name,omitempty"`
	Status        string    `json:"status"`
	PaymentStatus string    `json:"payment_status"`
	TotalAmount   int64     `json:"total_amount"`
	Currency      string    `json:"currency"`
	TourDate      time.Time `json:"tour_date"`
	CreatedAt     time.Time `json:"created_at"`
}

type OverviewHotelBooking struct {
	ID            uuid.UUID `json:"id"`
	Code          string    `json:"code"`
	HotelName     *string   `json:"hotel_name,omitempty"`
	RoomName      *string   `json:"room_name,omitempty"`
	Status        string    `json:"status"`
	PaymentStatus string    `json:"payment_status"`
	TotalAmount   int64     `json:"total_amount"`
	Currency      string    `json:"currency"`
	CheckIn       time.Time `json:"check_in"`
	CheckOut      time.Time `json:"check_out"`
	CreatedAt     time.Time `json:"created_at"`
}

// OverviewReview: a review the user wrote (kind tour | hotel).
type OverviewReview struct {
	ID        uuid.UUID `json:"id"`
	Kind      string    `json:"kind"`
	Target    *string   `json:"target,omitempty"`
	Rating    float64   `json:"rating"`
	Comment   *string   `json:"comment,omitempty"`
	Visible   bool      `json:"visible"`
	CreatedAt time.Time `json:"created_at"`
}

// OverviewSession: a signed-in device (never the token).
type OverviewSession struct {
	ID         uuid.UUID  `json:"id"`
	UserAgent  *string    `json:"user_agent,omitempty"`
	IP         *string    `json:"ip,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	ExpiresAt  time.Time  `json:"expires_at,omitempty"`
}

// OverviewEvent: one audit-log entry about the account (sign-ins, password changes, status changes…).
type OverviewEvent struct {
	Event     string     `json:"event"`
	IP        *string    `json:"ip,omitempty"`
	UserAgent *string    `json:"user_agent,omitempty"`
	ActorID   *uuid.UUID `json:"actor_id,omitempty"`
	ActorName *string    `json:"actor_name,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
}

type OverviewWithdrawal struct {
	ID          uuid.UUID `json:"id"`
	Code        string    `json:"code"`
	Amount      int64     `json:"amount"`
	Status      string    `json:"status"`
	Method      string    `json:"method"`
	RequestedAt time.Time `json:"requested_at"`
}

// OverviewReport: someone reported a chat with this user.
type OverviewReport struct {
	ID           uuid.UUID `json:"id"`
	Reason       string    `json:"reason"`
	Note         *string   `json:"note,omitempty"`
	Status       string    `json:"status"`
	ReporterID   uuid.UUID `json:"reporter_id"`
	ReporterName *string   `json:"reporter_name,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}
