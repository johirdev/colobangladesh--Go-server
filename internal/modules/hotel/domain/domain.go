// Package domain holds the hotel module's entities, state rules, errors and ports.
//
// Hotel listing:  draft ──submit──▶ pending ──admin approves──▶ approved (LIVE)
//
//	▲                  └──admin rejects──▶ rejected ──edit + submit──┘
//	└───────────── approved ──admin suspends──▶ suspended ──reinstate──▶ approved
//
// Hotel booking:  requested (rooms held 24 h) ──hotel accepts──▶ pending_payment (24 h to pay)
//
//	requested ──hotel declines──▶ rejected      requested / pending_payment ──time runs out──▶ expired
//	pending_payment ──aamarPay verified──▶ confirmed ──hotel checks in──▶ checked_in
//	confirmed / checked_in ──check-out date reached──▶ completed ──▶ review (opens only now)
//	unpaid ──guest cancels──▶ cancelled
//	confirmed ──guest did not come──▶ no_show      paid ──admin cancels (refund)──▶ cancelled
package domain

import (
	"context"
	"net/http"
	"slices"
	"time"

	"cholobangladesh-server/pkg/apperror"
	"cholobangladesh-server/pkg/jsonb"
	"cholobangladesh-server/pkg/listing"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"gorm.io/gorm"
)

const (
	HotelDraft     = "draft"
	HotelPending   = "pending"
	HotelApproved  = "approved"
	HotelRejected  = "rejected"
	HotelSuspended = "suspended"

	BookingRequested      = "requested"       // waiting for the hotel to confirm
	BookingRejected       = "rejected"        // the hotel declined the request
	BookingPendingPayment = "pending_payment" // hotel confirmed, guest must pay
	BookingConfirmed      = "confirmed"
	BookingCheckedIn      = "checked_in"
	BookingCompleted      = "completed"
	BookingCancelled      = "cancelled"
	BookingExpired        = "expired"
	BookingNoShow         = "no_show"

	PayUnpaid   = "unpaid"
	PayPaid     = "paid"
	PayRefunded = "refunded"

	GwInitiated = "initiated"
	GwSuccess   = "success"
	GwFailed    = "failed"
	GwCancelled = "cancelled"
	GwDuplicate = "duplicate" // paid after the booking closed / rooms gone → admin refunds
	GwRefunded  = "refunded"

	MaxHotelImages  = 20
	MaxRoomImages   = 5
	MaxReviewImages = 5
	MaxRoomTypes    = 30
	MaxNights       = 30
	MaxRooms        = 20
	MaxBookAhead    = 365 // days
	HoldMinutes     = 30  // extra time on the payment page
	RequestHours    = 24  // the hotel must answer a request within this time
	PayHours        = 24  // the guest must pay within this time after the hotel confirms
	CalendarMaxDays = 92
	MaxActiveHolds  = 3 // unpaid bookings on hold per tourist (stops inventory hoarding)
	ReviewEditHours = 48
	DefaultCurrency = "BDT"
)

// Controlled vocabularies (filters + forms).
var (
	PropertyTypes  = []string{"hotel", "resort", "guest_house", "cottage", "eco_resort", "apartment", "hostel"}
	RoomCategories = []string{"standard", "deluxe", "super_deluxe", "premium", "suite", "family", "dormitory", "cottage", "villa"}
	GuestTypes     = []string{"any", "family", "couple", "bachelor", "female_only", "group"}
	BedTypes       = []string{"single", "double", "twin", "queen", "king", "bunk", "mixed"}
	Amenities      = []string{"wifi", "parking", "pool", "restaurant", "room_service", "ac", "generator", "lift",
		"sea_view", "hill_view", "lake_view", "beach_access", "spa", "gym", "kids_zone", "bbq", "airport_pickup",
		"laundry", "24h_front_desk", "cctv", "prayer_room", "conference_hall", "bonfire", "boat_ride", "garden"}
	RoomServices = []string{"ac", "tv", "wifi", "hot_water", "balcony", "mini_fridge", "kettle", "attached_bath",
		"bathtub", "sofa", "work_desk", "wardrobe", "toiletries", "hair_dryer", "safe_box", "sea_view", "hill_view",
		"breakfast", "extra_bed", "daily_housekeeping", "intercom"}
	PayoutMethods = []string{"bank", "bkash", "nagad", "rocket"}
)

// CanTransition reports whether a booking may move from -> to.
func CanTransition(from, to string) bool {
	allowed := map[string][]string{
		BookingRequested:      {BookingPendingPayment, BookingRejected, BookingCancelled, BookingExpired},
		BookingPendingPayment: {BookingConfirmed, BookingCancelled, BookingExpired},
		BookingExpired:        {BookingConfirmed}, // a late but verified payment, rooms still free
		BookingConfirmed:      {BookingCheckedIn, BookingCompleted, BookingCancelled, BookingNoShow},
		BookingCheckedIn:      {BookingCompleted},
	}
	return slices.Contains(allowed[from], to)
}

// ------------------------------------------------------------------ hotel

type SupportContact struct {
	Name     string `json:"name"`
	Role     string `json:"role,omitempty"`
	Phone    string `json:"phone,omitempty"`
	Email    string `json:"email,omitempty"`
	WhatsApp string `json:"whatsapp,omitempty"`
}

type Hotel struct {
	ID                   uuid.UUID `gorm:"type:uuid;primaryKey"`
	OwnerID              uuid.UUID `gorm:"type:uuid"`
	Slug                 string
	Name                 string
	Headline             *string
	Description          string
	PropertyType         string
	StarRating           int
	DivisionID           *int
	DistrictID           *int
	UpazilaID            *int
	Address              *string
	Latitude             *float64
	Longitude            *float64
	GoogleMapURL         *string `gorm:"column:google_map_url"`
	CheckInTime          string
	CheckOutTime         string
	Amenities            pq.StringArray `gorm:"type:text[]"`
	Policies             *string
	CancellationPolicy   *string
	TradeLicenseNumber   *string
	TradeLicensePublicID *string
	SupportPhone         *string
	SupportEmail         *string
	SupportWhatsapp      *string
	SupportContacts      jsonb.JSON `gorm:"type:jsonb"`
	CoverImageURL        *string    `gorm:"column:cover_image_url"`
	Status               string
	StatusReason         *string
	SubmittedAt          *time.Time
	ReviewedBy           *uuid.UUID `gorm:"type:uuid"`
	ReviewedAt           *time.Time
	IsFeatured           bool
	CommissionPercent    float64
	CommissionCustom     bool // own negotiated rate; otherwise it follows the platform hotel rate
	MinPrice             *int
	MaxPrice             *int
	RatingAvg            float64
	RatingCount          int
	BookingCount         int
	PayoutMethod         *string
	PayoutAccountName    *string
	PayoutAccountEnc     *string
	PayoutAccountLast4   *string
	PayoutBankName       *string
	PayoutBranch         *string
	PayoutRouting        *string
	CreatedAt            time.Time
	UpdatedAt            time.Time
	DeletedAt            gorm.DeletedAt

	Images   []Image      `gorm:"foreignKey:HotelID"`
	Rooms    []RoomType   `gorm:"foreignKey:HotelID"`
	Spots    []HotelSpot  `gorm:"foreignKey:HotelID"`
	Division *GeoRef      `gorm:"foreignKey:DivisionID"`
	District *DistrictRef `gorm:"foreignKey:DistrictID"`
	Owner    *OwnerRef    `gorm:"foreignKey:OwnerID"`
}

func (Hotel) TableName() string { return "hotels" }

// Live reports a hotel tourists can see and book.
func (h *Hotel) Live() bool { return h.Status == HotelApproved && !h.DeletedAt.Valid }

type Image struct {
	ID        uuid.UUID `gorm:"type:uuid;primaryKey"`
	HotelID   uuid.UUID `gorm:"type:uuid"`
	URL       string    `gorm:"column:url"`
	PublicID  *string
	Caption   *string
	Position  int
	CreatedAt time.Time
}

func (Image) TableName() string { return "hotel_images" }

type HotelSpot struct {
	HotelID    uuid.UUID `gorm:"type:uuid;primaryKey"`
	SpotID     uuid.UUID `gorm:"type:uuid;primaryKey"`
	DistanceKm *float64
	Position   int
	Spot       *SpotRef `gorm:"foreignKey:SpotID"`
}

func (HotelSpot) TableName() string { return "hotel_spots" }

type RoomType struct {
	ID                uuid.UUID `gorm:"type:uuid;primaryKey"`
	HotelID           uuid.UUID `gorm:"type:uuid"`
	Name              string
	Category          string
	GuestType         string
	BedType           string
	View              *string
	Description       string
	MaxAdults         int
	MaxChildren       int
	SizeSqft          *int
	PricePerNight     int
	WeekendPrice      *int
	TotalRooms        int
	BreakfastIncluded bool
	Refundable        bool
	Services          pq.StringArray `gorm:"type:text[]"`
	IsActive          bool
	Position          int
	CreatedAt         time.Time
	UpdatedAt         time.Time
	DeletedAt         gorm.DeletedAt

	Images []RoomImage `gorm:"foreignKey:RoomTypeID"`
}

func (RoomType) TableName() string { return "hotel_room_types" }

// NightPrice is the price of the night starting on d (Thu/Fri nights use the weekend price —
// the Bangladeshi weekend).
func (r *RoomType) NightPrice(d time.Time) int {
	if r.WeekendPrice != nil && (d.Weekday() == time.Thursday || d.Weekday() == time.Friday) {
		return *r.WeekendPrice
	}
	return r.PricePerNight
}

type RoomImage struct {
	ID         uuid.UUID `gorm:"type:uuid;primaryKey"`
	RoomTypeID uuid.UUID `gorm:"type:uuid"`
	URL        string    `gorm:"column:url"`
	PublicID   *string
	Position   int
	CreatedAt  time.Time
}

func (RoomImage) TableName() string { return "hotel_room_images" }

type GeoRef struct {
	ID   int `gorm:"primaryKey"`
	Name string
	Slug string
}

func (GeoRef) TableName() string { return "divisions" }

type DistrictRef struct {
	ID   int `gorm:"primaryKey"`
	Name string
	Slug string
}

func (DistrictRef) TableName() string { return "districts" }

type SpotRef struct {
	ID            uuid.UUID `gorm:"type:uuid;primaryKey"`
	Slug          string
	Title         string
	CoverImageURL *string `gorm:"column:cover_image_url"`
	LocationName  string
	DistrictID    int
	DivisionID    int
	Status        string
	DeletedAt     gorm.DeletedAt
}

func (SpotRef) TableName() string { return "tourist_spots" }

type OwnerRef struct {
	ID       uuid.UUID `gorm:"type:uuid;primaryKey"`
	Username *string
	Email    *string
	Status   string
	Profile  *PersonRef `gorm:"foreignKey:UserID;references:ID"`
}

func (OwnerRef) TableName() string { return "users" }

type PersonRef struct {
	UserID         uuid.UUID `gorm:"type:uuid;primaryKey"`
	FullName       string
	AvatarURL      *string
	CountryCode    *string
	City           *string
	WhatsappNumber *string
}

func (PersonRef) TableName() string { return "user_profiles" }

type LoginRef struct {
	ID    uuid.UUID `gorm:"type:uuid;primaryKey"`
	Email *string
	Phone *string
}

func (LoginRef) TableName() string { return "users" }

// ------------------------------------------------------------------ bookings

type Night struct {
	Date  string `json:"date"`
	Price int    `json:"price"`
}

type Booking struct {
	ID                uuid.UUID `gorm:"type:uuid;primaryKey"`
	Code              string
	HotelID           uuid.UUID `gorm:"type:uuid"`
	RoomTypeID        uuid.UUID `gorm:"type:uuid"`
	OwnerID           uuid.UUID `gorm:"type:uuid"`
	UserID            uuid.UUID `gorm:"type:uuid"`
	CheckIn           time.Time `gorm:"type:date"`
	CheckOut          time.Time `gorm:"type:date"`
	Nights            int
	Rooms             int
	Adults            int
	Children          int
	GuestName         string
	GuestPhone        *string
	GuestEmail        *string
	SpecialRequest    *string
	RoomName          string
	NightlyBreakdown  jsonb.JSON `gorm:"type:jsonb"`
	Subtotal          int
	TotalAmount       int
	OriginalAmount    *int       // price before a coupon (nil = no coupon)
	DiscountAmount    int        // coupon discount funded by CholoBangladesh
	CouponID          *uuid.UUID `gorm:"type:uuid"`
	CouponHint        *string
	CommissionRateID  *uuid.UUID `gorm:"type:uuid"` // the platform rate used (nil = hotel's own rate)
	Currency          string
	CommissionPercent float64
	CommissionAmount  int
	HotelAmount       int
	Status            string
	PaymentStatus     string
	PayoutID          *uuid.UUID `gorm:"type:uuid"`
	HoldExpiresAt     *time.Time
	AcceptedAt        *time.Time
	PaidAt            *time.Time
	ConfirmedAt       *time.Time
	CheckedInAt       *time.Time
	CompletedAt       *time.Time
	CancelledAt       *time.Time
	CancelledBy       *uuid.UUID `gorm:"type:uuid"`
	StatusReason      *string
	IntegrityHash     string
	CreatedAt         time.Time
	UpdatedAt         time.Time

	// A CholoBangladesh admin phoned the hotel and confirmed this stay.
	AdminVerifiedAt  *time.Time
	AdminVerifiedBy  *uuid.UUID `gorm:"type:uuid"`
	AdminVerifyNote  *string
	HotelContactName *string

	HasReview bool `gorm:"->"` // filled by queries

	Hotel     *HotelRef  `gorm:"foreignKey:HotelID"`
	Room      *RoomRef   `gorm:"foreignKey:RoomTypeID"`
	User      *PersonRef `gorm:"foreignKey:UserID;references:UserID"`
	UserLogin *LoginRef  `gorm:"foreignKey:UserID"`
	Verifier  *PersonRef `gorm:"foreignKey:AdminVerifiedBy;references:UserID"`
}

func (Booking) TableName() string { return "hotel_bookings" }

// Holding reports whether the booking currently takes rooms out of the inventory.
func (b *Booking) Holding(now time.Time) bool {
	switch b.Status {
	case BookingConfirmed, BookingCheckedIn:
		return true
	case BookingRequested, BookingPendingPayment:
		return b.HoldExpiresAt != nil && b.HoldExpiresAt.After(now)
	}
	return false
}

// PayoutEligible reports a paid stay the hotel has earned (guest arrived, or did not show up).
func (b *Booking) PayoutEligible() bool {
	return b.PaymentStatus == PayPaid && b.PayoutID == nil &&
		(b.Status == BookingCheckedIn || b.Status == BookingCompleted || b.Status == BookingNoShow)
}

type HotelRef struct {
	ID            uuid.UUID `gorm:"type:uuid;primaryKey"`
	Slug          string
	Name          string
	CoverImageURL *string `gorm:"column:cover_image_url"`
	Address       *string
	GoogleMapURL  *string `gorm:"column:google_map_url"`
	SupportPhone  *string
	SupportEmail  *string
	CheckInTime   string
	CheckOutTime  string
	StarRating    int
	DistrictID    *int
	District      *DistrictRef `gorm:"foreignKey:DistrictID"`
}

func (HotelRef) TableName() string { return "hotels" }

type RoomRef struct {
	ID        uuid.UUID `gorm:"type:uuid;primaryKey"`
	Name      string
	Category  string
	GuestType string
	BedType   string
	Images    []RoomImage `gorm:"foreignKey:RoomTypeID"`
}

func (RoomRef) TableName() string { return "hotel_room_types" }

// ------------------------------------------------------------------ payments & payouts

type Payment struct {
	ID               uuid.UUID `gorm:"type:uuid;primaryKey"`
	Gateway          string
	Mode             string
	TranID           string
	BookingID        uuid.UUID `gorm:"type:uuid"`
	HotelID          uuid.UUID `gorm:"type:uuid"`
	PayerID          uuid.UUID `gorm:"type:uuid"`
	Amount           int
	Currency         string
	Status           string
	PgTxnID          *string
	BankTxn          *string
	PaymentType      *string
	CardNumber       *string
	PaidAmount       *float64
	StoreAmount      *float64
	ProcessingCharge *float64
	FailureReason    *string
	GatewayResponse  jsonb.JSON `gorm:"type:jsonb"`
	ClientIP         *string
	IntegrityHash    string
	VerifiedAt       *time.Time
	CreatedAt        time.Time
	UpdatedAt        time.Time

	Booking *Booking   `gorm:"foreignKey:BookingID"`
	Hotel   *HotelRef  `gorm:"foreignKey:HotelID"`
	Payer   *PersonRef `gorm:"foreignKey:PayerID;references:UserID"`
}

func (Payment) TableName() string { return "hotel_payments" }

type PaymentEvent struct {
	ID        int64     `gorm:"primaryKey"`
	PaymentID uuid.UUID `gorm:"type:uuid"`
	Event     string
	Payload   jsonb.JSON `gorm:"type:jsonb"`
	IPAddress *string
	CreatedAt time.Time
}

func (PaymentEvent) TableName() string { return "hotel_payment_events" }

type Payout struct {
	ID              uuid.UUID `gorm:"type:uuid;primaryKey"`
	Code            string
	HotelID         uuid.UUID `gorm:"type:uuid"`
	Amount          int
	GrossAmount     int
	Commission      int
	Currency        string
	BookingCount    int
	Method          string
	Reference       string
	Note            *string
	AccountSnapshot *string
	IntegrityHash   string
	CreatedBy       uuid.UUID `gorm:"type:uuid"`
	CreatedAt       time.Time

	Hotel *HotelRef `gorm:"foreignKey:HotelID"`
}

func (Payout) TableName() string { return "hotel_payouts" }

// ------------------------------------------------------------------ reviews

type Review struct {
	ID            uuid.UUID `gorm:"type:uuid;primaryKey"`
	BookingID     uuid.UUID `gorm:"type:uuid"`
	HotelID       uuid.UUID `gorm:"type:uuid"`
	UserID        uuid.UUID `gorm:"type:uuid"`
	Rating        float64
	Title         *string
	Comment       string
	HotelReply    *string
	RepliedAt     *time.Time
	IsVisible     bool
	EditableUntil time.Time
	CreatedAt     time.Time
	UpdatedAt     time.Time

	Images  []ReviewImage  `gorm:"foreignKey:ReviewID"`
	Author  *PersonRef     `gorm:"foreignKey:UserID;references:UserID"`
	Hotel   *HotelRef      `gorm:"foreignKey:HotelID"`
	Booking *ReviewBooking `gorm:"foreignKey:BookingID"`
}

func (Review) TableName() string { return "hotel_reviews" }

type ReviewBooking struct {
	ID       uuid.UUID `gorm:"type:uuid;primaryKey"`
	Code     string
	RoomName string
	CheckIn  time.Time `gorm:"type:date"`
	CheckOut time.Time `gorm:"type:date"`
}

func (ReviewBooking) TableName() string { return "hotel_bookings" }

type ReviewImage struct {
	ID        uuid.UUID `gorm:"type:uuid;primaryKey"`
	ReviewID  uuid.UUID `gorm:"type:uuid"`
	URL       string    `gorm:"column:url"`
	PublicID  *string
	Position  int
	CreatedAt time.Time
}

func (ReviewImage) TableName() string { return "hotel_review_images" }

// ------------------------------------------------------------------ filters

type HotelFilter struct {
	Status       string
	DivisionID   int
	DistrictID   int
	SpotID       uuid.UUID
	OwnerQ       string
	PropertyType string
	StarRating   int
	MinStars     int
	MinPrice     int
	MaxPrice     int
	GuestType    string
	Category     string
	Amenities    []string
	Guests       int
	Featured     *bool
	// Availability: only hotels with at least one room type free for the whole stay.
	CheckIn  *time.Time
	CheckOut *time.Time
	Rooms    int
	listing.Params
}

type BookingFilter struct {
	HotelID       uuid.UUID
	UserID        uuid.UUID
	Status        string
	Statuses      []string
	PaymentStatus string
	From          *time.Time // stays ending on/after
	To            *time.Time // stays starting on/before
	Upcoming      bool
	listing.Params
}

type PaymentFilter struct {
	Status    string
	HotelID   uuid.UUID
	BookingID uuid.UUID
	listing.Params
}

type ReviewFilter struct {
	HotelID     uuid.UUID
	UserID      uuid.UUID
	WithPhotos  bool
	IncludeHide bool
	MinRating   float64
	listing.Params
}

type PayoutFilter struct {
	HotelID uuid.UUID
	listing.Params
}

// RoomUse is how many rooms of a type are taken on one night.
type RoomUse struct {
	RoomTypeID uuid.UUID
	Date       time.Time
	Rooms      int
}

// HotelStats is the hotel dashboard / admin summary.
type HotelStats struct {
	TotalBookings    int64
	ActiveBookings   int64 // confirmed + checked in
	UpcomingCheckIns int64 // next 7 days
	TodayCheckIns    int64
	TodayCheckOuts   int64
	InHouse          int64
	PendingPayment   int64
	PendingRequests  int64 // booking requests waiting for the hotel
	Cancelled        int64
	GrossRevenue     int64 // paid bookings (not refunded)
	Commission       int64
	HotelEarnings    int64
	PaidOut          int64
	PendingPayout    int64 // eligible, not yet paid out
	UpcomingEarnings int64 // paid, stay not started yet
	RoomNightsBooked int64
	RoomNightsMonth  int64
	RoomInventory    int64
	Months           []MonthStat `gorm:"-"`
}

type MonthStat struct {
	Month    string // 2026-11
	Bookings int64
	Revenue  int64
	Earnings int64
}

type PlatformStats struct {
	Hotels        map[string]int64 `gorm:"-"`
	Bookings      map[string]int64 `gorm:"-"`
	GrossRevenue  int64
	Commission    int64
	HotelEarnings int64
	PaidOut       int64
	PendingPayout int64
	RefundsDue    int64 // duplicate payments
	PaymentsToday int64
	RevenueToday  int64
	Months        []MonthStat `gorm:"-"`
}

// ------------------------------------------------------------------ ports

type Repository interface {
	Tx(ctx context.Context, fn func(r Repository) error) error

	// hotels
	CreateHotel(ctx context.Context, h *Hotel) error
	HotelByOwner(ctx context.Context, ownerID uuid.UUID) (*Hotel, error)
	GetHotel(ctx context.Context, id uuid.UUID) (*Hotel, error) // full (images, rooms, spots)
	HotelBySlug(ctx context.Context, slug string) (*Hotel, error)
	LockHotel(ctx context.Context, id uuid.UUID) (*Hotel, error)
	UpdateHotel(ctx context.Context, id uuid.UUID, fields map[string]any) error
	SlugTaken(ctx context.Context, slug string, except uuid.UUID) (bool, error)
	ListHotels(ctx context.Context, f HotelFilter) (listing.Result[Hotel], error)
	SetSpots(ctx context.Context, hotelID uuid.UUID, spots []HotelSpot) error
	SpotsByIDs(ctx context.Context, ids []uuid.UUID) ([]SpotRef, error)
	SpotByIDOrSlug(ctx context.Context, v string) (*SpotRef, error)
	RefreshPriceRange(ctx context.Context, hotelID uuid.UUID) error
	CountHotels(ctx context.Context) (map[string]int64, error)
	PriceBounds(ctx context.Context) (int, int, error)
	DistrictInfo(ctx context.Context, id int) (divisionID int, ok bool, err error)
	OwnerContact(ctx context.Context, ownerID uuid.UUID) (*LoginRef, *PersonRef, error)

	// images
	AddImages(ctx context.Context, hotelID uuid.UUID, imgs []Image) error
	DeleteImage(ctx context.Context, hotelID, imageID uuid.UUID) (*Image, error)
	UpdateImage(ctx context.Context, hotelID, imageID uuid.UUID, fields map[string]any) error
	MakeCover(ctx context.Context, hotelID, imageID uuid.UUID) error
	SyncCover(ctx context.Context, hotelID uuid.UUID) error

	// rooms
	CreateRoom(ctx context.Context, r *RoomType) error
	GetRoom(ctx context.Context, hotelID, roomID uuid.UUID) (*RoomType, error)
	LockRoom(ctx context.Context, roomID uuid.UUID) (*RoomType, error)
	UpdateRoom(ctx context.Context, hotelID, roomID uuid.UUID, fields map[string]any) error
	DeleteRoom(ctx context.Context, hotelID, roomID uuid.UUID) error
	CountRooms(ctx context.Context, hotelID uuid.UUID) (int64, error)
	AddRoomImages(ctx context.Context, roomID uuid.UUID, imgs []RoomImage) error
	DeleteRoomImage(ctx context.Context, roomID, imageID uuid.UUID) (*RoomImage, error)
	RoomUsage(ctx context.Context, roomIDs []uuid.UUID, from, to time.Time, except uuid.UUID) ([]RoomUse, error)

	// bookings
	CreateBooking(ctx context.Context, b *Booking) error
	GetBooking(ctx context.Context, id uuid.UUID) (*Booking, error)
	LockBooking(ctx context.Context, id uuid.UUID) (*Booking, error)
	UpdateBooking(ctx context.Context, id uuid.UUID, fields map[string]any) error
	ListBookings(ctx context.Context, f BookingFilter) (listing.Result[Booking], error)
	ExpireHolds(ctx context.Context, now time.Time) (int64, error)
	ActiveHolds(ctx context.Context, userID uuid.UUID) (int64, error)
	DueCompletions(ctx context.Context, today time.Time) ([]Booking, error)
	EligibleForPayout(ctx context.Context, hotelID uuid.UUID) ([]Booking, error)
	IncBookingCount(ctx context.Context, hotelID uuid.UUID) error
	HotelStats(ctx context.Context, hotelID uuid.UUID, today time.Time) (*HotelStats, error)
	PlatformStats(ctx context.Context, today time.Time) (*PlatformStats, error)
	PayerContact(ctx context.Context, userID uuid.UUID) (*LoginRef, *PersonRef, error)

	// payments
	CreatePayment(ctx context.Context, p *Payment) error
	GetPayment(ctx context.Context, tranID string) (*Payment, error)
	LockPayment(ctx context.Context, tranID string) (*Payment, error)
	UpdatePayment(ctx context.Context, id uuid.UUID, fields map[string]any) error
	ListPayments(ctx context.Context, f PaymentFilter) (listing.Result[Payment], error)
	AddEvent(ctx context.Context, e *PaymentEvent) error
	Events(ctx context.Context, paymentID uuid.UUID) ([]PaymentEvent, error)
	SuccessPayment(ctx context.Context, bookingID uuid.UUID) (*Payment, error)

	// payouts
	CreatePayout(ctx context.Context, p *Payout, bookingIDs []uuid.UUID) error
	ListPayouts(ctx context.Context, f PayoutFilter) (listing.Result[Payout], error)
	GetPayout(ctx context.Context, id uuid.UUID) (*Payout, error)

	// reviews
	CreateReview(ctx context.Context, r *Review) error
	GetReview(ctx context.Context, id uuid.UUID) (*Review, error)
	ReviewByBooking(ctx context.Context, bookingID uuid.UUID) (*Review, error)
	UpdateReview(ctx context.Context, id uuid.UUID, fields map[string]any) error
	AddReviewImages(ctx context.Context, reviewID uuid.UUID, imgs []ReviewImage) error
	DeleteReviewImages(ctx context.Context, reviewID uuid.UUID, ids []uuid.UUID) ([]ReviewImage, error)
	ListReviews(ctx context.Context, f ReviewFilter) (listing.Result[Review], error)
	ReviewSummary(ctx context.Context, hotelID uuid.UUID) (avg float64, count int64, stars map[string]int64, err error)
	RefreshRating(ctx context.Context, hotelID uuid.UUID) error
}

// FileStorage is the image store (Cloudinary). Private files are trade licences.
type FileStorage interface {
	UploadPublic(ctx context.Context, data []byte, path, publicID string) (url, id string, err error)
	UploadPrivate(ctx context.Context, data []byte, path, publicID string) (id string, err error)
	Delete(ctx context.Context, publicID string, private bool) error
	SignedURL(publicID string, ttl time.Duration) (string, error)
}

// ------------------------------------------------------------------ errors

var (
	ErrHotelNotFound   = apperror.New(http.StatusNotFound, "HOTEL_NOT_FOUND", "hotel not found")
	ErrNoHotel         = apperror.New(http.StatusNotFound, "HOTEL_NOT_CREATED", "this account has no hotel yet")
	ErrHotelNotLive    = apperror.New(http.StatusUnprocessableEntity, "HOTEL_NOT_BOOKABLE", "this hotel is not taking bookings right now")
	ErrHotelIncomplete = apperror.New(http.StatusUnprocessableEntity, "HOTEL_INCOMPLETE", "complete the listing before submitting it for verification")
	ErrHotelStatus     = apperror.New(http.StatusConflict, "HOTEL_STATUS_CONFLICT", "this action is not possible in the hotel's current status")
	ErrHotelSuspended  = apperror.New(http.StatusForbidden, "HOTEL_SUSPENDED", "this hotel is suspended — contact CholoBangladesh support")
	ErrSlugTaken       = apperror.New(http.StatusConflict, "SLUG_TAKEN", "this hotel name is already used, choose a different name")
	ErrRoomNotFound    = apperror.New(http.StatusNotFound, "ROOM_NOT_FOUND", "room type not found")
	ErrTooManyRooms    = apperror.New(http.StatusUnprocessableEntity, "TOO_MANY_ROOM_TYPES", "a hotel can have at most 30 room types")
	ErrRoomHasBookings = apperror.New(http.StatusConflict, "ROOM_HAS_BOOKINGS", "this room type has upcoming bookings — deactivate it instead")
	ErrImageNotFound   = apperror.New(http.StatusNotFound, "IMAGE_NOT_FOUND", "photo not found")
	ErrTooManyImages   = apperror.New(http.StatusUnprocessableEntity, "TOO_MANY_IMAGES", "too many photos")
	ErrUploadsOff      = apperror.New(http.StatusServiceUnavailable, "UPLOAD_UNAVAILABLE", "photo uploads are temporarily unavailable")
	ErrBookingNotFound = apperror.New(http.StatusNotFound, "HOTEL_BOOKING_NOT_FOUND", "booking not found")
	ErrBadDates        = apperror.New(http.StatusUnprocessableEntity, "INVALID_STAY_DATES", "check-out must be after check-in (1-30 nights, within a year)")
	ErrPastDate        = apperror.New(http.StatusUnprocessableEntity, "CHECK_IN_IN_PAST", "choose today or a future check-in date")
	ErrTooManyGuests   = apperror.New(http.StatusUnprocessableEntity, "TOO_MANY_GUESTS", "too many guests for the selected rooms — add a room or choose a bigger room")
	ErrNoAvailability  = apperror.New(http.StatusConflict, "ROOMS_NOT_AVAILABLE", "not enough rooms of this type are free on these dates")
	ErrOwnHotel        = apperror.New(http.StatusUnprocessableEntity, "CANNOT_BOOK_OWN_HOTEL", "you cannot book your own hotel")
	ErrTooManyHolds    = apperror.New(http.StatusTooManyRequests, "TOO_MANY_UNPAID_BOOKINGS", "you already have 3 open booking requests — wait for the hotels or cancel one first")
	ErrRequestExpired  = apperror.New(http.StatusConflict, "REQUEST_EXPIRED", "this request has expired")
	ErrBookingStatus   = apperror.New(http.StatusConflict, "HOTEL_BOOKING_STATUS_CONFLICT", "this action is not possible in the booking's current status")
	ErrPaidCancel      = apperror.New(http.StatusConflict, "PAID_BOOKING_CANCEL", "a paid booking can only be cancelled by CholoBangladesh support (refund)")
	ErrNotPayable      = apperror.New(http.StatusConflict, "BOOKING_NOT_PAYABLE", "this booking cannot be paid (already paid, cancelled or expired)")
	ErrTooEarly        = apperror.New(http.StatusConflict, "TOO_EARLY", "this is possible only on or after the check-in date")
	ErrGatewayDisabled = apperror.New(http.StatusServiceUnavailable, "PAYMENT_GATEWAY_DISABLED", "online payment is not available right now")
	ErrGatewayFailed   = apperror.New(http.StatusBadGateway, "PAYMENT_GATEWAY_ERROR", "the payment gateway did not respond, please try again")
	ErrGatewayRejected = apperror.New(http.StatusBadGateway, "PAYMENT_GATEWAY_REJECTED", "the payment gateway rejected the request")
	ErrPaymentNotFound = apperror.New(http.StatusNotFound, "PAYMENT_NOT_FOUND", "payment not found")
	ErrIntegrity       = apperror.New(http.StatusConflict, "INTEGRITY_CHECK_FAILED", "a money record failed its integrity check — the security team has been alerted")
	ErrNothingToPay    = apperror.New(http.StatusUnprocessableEntity, "NOTHING_TO_PAY_OUT", "no eligible paid bookings to settle")
	ErrPayoutAccount   = apperror.New(http.StatusUnprocessableEntity, "PAYOUT_ACCOUNT_MISSING", "the hotel has not added a payout account yet")
	ErrReviewNotFound  = apperror.New(http.StatusNotFound, "REVIEW_NOT_FOUND", "review not found")
	ErrNotStayed       = apperror.New(http.StatusConflict, "STAY_NOT_FINISHED", "you can review the hotel after your stay is over")
	ErrAlreadyReviewed = apperror.New(http.StatusConflict, "ALREADY_REVIEWED", "you have already reviewed this stay")
	ErrReviewLocked    = apperror.New(http.StatusConflict, "REVIEW_EDIT_WINDOW_CLOSED", "reviews can be edited for 48 hours only")
	ErrAlreadyReplied  = apperror.New(http.StatusConflict, "ALREADY_REPLIED", "you have already replied to this review")
	ErrBadRating       = apperror.New(http.StatusUnprocessableEntity, "INVALID_RATING", "rating must be between 1 and 5 in steps of 0.5 (e.g. 4.5)")
)

// Accepted reports that the hotel confirmed the request (payment may be taken).
func (b *Booking) Accepted() bool { return b.AcceptedAt != nil }

// CalendarDay is one day of the availability calendar.
type CalendarDay struct {
	Date  time.Time
	Rooms []CalendarRoom
}

type CalendarRoom struct {
	RoomTypeID uuid.UUID
	Free       int
	Price      int
}
