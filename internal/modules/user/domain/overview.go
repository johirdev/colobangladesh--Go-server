package domain

import (
	"time"

	"github.com/google/uuid"
)

// AdminOverview is everything an admin needs to understand one account at a glance (activity as a
// traveller, as a guide, as a hotel owner, safety signals, devices and recent account events).
// Read-only; built from a few index-backed queries (see repository.AdminOverview).
type AdminOverview struct {
	Stats          OverviewStats
	TourBookings   []OverviewBooking
	HotelBookings  []OverviewHotelBooking
	Reviews        []OverviewReview
	Sessions       []OverviewSession
	Events         []OverviewEvent
	Withdrawals    []OverviewWithdrawal
	ReportsAgainst []OverviewReport
}

// OverviewStats: counts and money totals (BDT) for the account.
type OverviewStats struct {
	// as a traveller — tour bookings
	TripsTotal     int64 `gorm:"column:trips_total"`
	TripsPending   int64 `gorm:"column:trips_pending"`
	TripsAccepted  int64 `gorm:"column:trips_accepted"`
	TripsCompleted int64 `gorm:"column:trips_completed"`
	TripsCancelled int64 `gorm:"column:trips_cancelled"` // cancelled + rejected
	TripsPaid      int64 `gorm:"column:trips_paid"`
	TripsSpent     int64 `gorm:"column:trips_spent"`
	// as a traveller — hotel bookings
	StaysTotal     int64 `gorm:"column:stays_total"`
	StaysActive    int64 `gorm:"column:stays_active"` // pending / confirmed / checked in
	StaysCompleted int64 `gorm:"column:stays_completed"`
	StaysCancelled int64 `gorm:"column:stays_cancelled"` // cancelled / rejected / expired
	StaysSpent     int64 `gorm:"column:stays_spent"`
	CouponsUsed    int64 `gorm:"column:coupons_used"`
	CouponsSaved   int64 `gorm:"column:coupons_saved"`
	ReviewsWritten int64 `gorm:"column:reviews_written"` // tour + hotel reviews
	// as a guide
	ToursTotal         int64    `gorm:"column:tours_total"`
	ToursPending       int64    `gorm:"column:tours_pending"`
	ToursAccepted      int64    `gorm:"column:tours_accepted"`
	ToursCompleted     int64    `gorm:"column:tours_completed"`
	ToursCancelled     int64    `gorm:"column:tours_cancelled"`
	GuideEarned        int64    `gorm:"column:guide_earned"`    // guide share of paid tours
	CommissionPaid     int64    `gorm:"column:commission_paid"` // platform commission on those
	GigsTotal          int64    `gorm:"column:gigs_total"`
	GigsActive         int64    `gorm:"column:gigs_active"`
	ReviewsReceived    int64    `gorm:"column:reviews_received"`
	RatingAvg          *float64 `gorm:"column:rating_avg"`
	WalletBalance      *int64   `gorm:"column:wallet_balance"` // nil = no wallet
	Withdrawn          int64    `gorm:"column:withdrawn"`
	WithdrawalsPending int64    `gorm:"column:withdrawals_pending"`
	// as a hotel owner
	HotelID   *uuid.UUID `gorm:"column:hotel_id"`
	HotelName *string    `gorm:"column:hotel_name"`
	HotelSlug *string    `gorm:"column:hotel_slug"`
	// messages & safety
	Chats               int64 `gorm:"column:chats"`
	ReportsFiled        int64 `gorm:"column:reports_filed"`
	ReportsAgainst      int64 `gorm:"column:reports_against"`
	ActiveSessions      int64 `gorm:"column:active_sessions"`
	UnreadNotifications int64 `gorm:"column:unread_notifications"`
}

// OverviewBooking: a tour booking the user took part in (as traveller or as guide).
type OverviewBooking struct {
	ID            uuid.UUID `gorm:"column:id"`
	Code          string    `gorm:"column:code"`
	As            string    `gorm:"column:as_role"` // traveller | guide
	GigTitle      *string   `gorm:"column:gig_title"`
	OtherID       uuid.UUID `gorm:"column:other_id"`
	OtherName     *string   `gorm:"column:other_name"`
	Status        string    `gorm:"column:status"`
	PaymentStatus string    `gorm:"column:payment_status"`
	TotalAmount   int64     `gorm:"column:total_amount"`
	Currency      string    `gorm:"column:currency"`
	TourDate      time.Time `gorm:"column:tour_date"`
	CreatedAt     time.Time `gorm:"column:created_at"`
}

type OverviewHotelBooking struct {
	ID            uuid.UUID `gorm:"column:id"`
	Code          string    `gorm:"column:code"`
	HotelName     *string   `gorm:"column:hotel_name"`
	RoomName      *string   `gorm:"column:room_name"`
	Status        string    `gorm:"column:status"`
	PaymentStatus string    `gorm:"column:payment_status"`
	TotalAmount   int64     `gorm:"column:total_amount"`
	Currency      string    `gorm:"column:currency"`
	CheckIn       time.Time `gorm:"column:check_in"`
	CheckOut      time.Time `gorm:"column:check_out"`
	CreatedAt     time.Time `gorm:"column:created_at"`
}

// OverviewReview: a review the user wrote (kind tour | hotel).
type OverviewReview struct {
	ID        uuid.UUID `gorm:"column:id"`
	Kind      string    `gorm:"column:kind"`
	Target    *string   `gorm:"column:target"`
	Rating    float64   `gorm:"column:rating"`
	Comment   *string   `gorm:"column:comment"`
	Visible   bool      `gorm:"column:is_visible"`
	CreatedAt time.Time `gorm:"column:created_at"`
}

// OverviewSession: a signed-in device (never the token).
type OverviewSession struct {
	ID         uuid.UUID  `gorm:"column:id"`
	UserAgent  *string    `gorm:"column:user_agent"`
	IP         *string    `gorm:"column:ip_address"`
	CreatedAt  time.Time  `gorm:"column:created_at"`
	LastUsedAt *time.Time `gorm:"column:last_used_at"`
	ExpiresAt  time.Time  `gorm:"column:expires_at"`
}

// OverviewEvent: one audit-log entry about the account (sign-ins, password changes, status changes…).
type OverviewEvent struct {
	Event     string     `gorm:"column:event"`
	IP        *string    `gorm:"column:ip_address"`
	UserAgent *string    `gorm:"column:user_agent"`
	ActorID   *uuid.UUID `gorm:"column:actor_id"`
	ActorName *string    `gorm:"column:actor_name"`
	CreatedAt time.Time  `gorm:"column:created_at"`
}

type OverviewWithdrawal struct {
	ID          uuid.UUID `gorm:"column:id"`
	Code        string    `gorm:"column:code"`
	Amount      int64     `gorm:"column:amount"`
	Status      string    `gorm:"column:status"`
	Method      string    `gorm:"column:method"`
	RequestedAt time.Time `gorm:"column:requested_at"`
}

// OverviewReport: someone reported a chat with this user.
type OverviewReport struct {
	ID           uuid.UUID `gorm:"column:id"`
	Reason       string    `gorm:"column:reason"`
	Note         *string   `gorm:"column:note"`
	Status       string    `gorm:"column:status"`
	ReporterID   uuid.UUID `gorm:"column:reporter_id"`
	ReporterName *string   `gorm:"column:reporter_name"`
	CreatedAt    time.Time `gorm:"column:created_at"`
}
