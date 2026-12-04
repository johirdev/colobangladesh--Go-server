// Package dto holds the hotel module's request (validated) and response shapes.
package dto

import (
	"cholobangladesh-server/pkg/listing"
	"cholobangladesh-server/pkg/response"
)

// ================================================================== requests: hotel portal

// SupportContact is one member of the hotel's support / front-desk team.
type SupportContact struct {
	Name     string `json:"name" binding:"required,min=2,max=80" example:"Front desk"`
	Role     string `json:"role" binding:"omitempty,max=60" example:"Reservation manager"`
	Phone    string `json:"phone" binding:"omitempty,max=20" example:"+8801711000000"`
	Email    string `json:"email" binding:"omitempty,email,max=150" example:"reservation@seapearl.com"`
	WhatsApp string `json:"whatsapp" binding:"omitempty,max=20" example:"+8801711000000"`
}

// NearbySpot links the hotel to a tourist spot it is close to.
type NearbySpot struct {
	SpotID     string   `json:"spot_id" binding:"required,uuid" example:"0193a0c4-9f7e-7c2a-a1d3-5f2b9c8e4d10"`
	DistanceKm *float64 `json:"distance_km" binding:"omitempty,gte=0,lte=500" example:"0.5"`
}

// UpdateHotelRequest edits the listing (send only what changes). Arrays replace the old value.
type UpdateHotelRequest struct {
	Name               *string          `json:"name" binding:"omitempty,min=3,max=150" example:"Sea Pearl Beach Resort"`
	Headline           *string          `json:"headline" binding:"omitempty,max=200" example:"5-star beachfront resort on Inani beach"`
	Description        *string          `json:"description" binding:"omitempty,max=10000"`
	PropertyType       *string          `json:"property_type" binding:"omitempty,oneof=hotel resort guest_house cottage eco_resort apartment hostel" example:"resort"`
	StarRating         *int             `json:"star_rating" binding:"omitempty,gte=0,lte=5" example:"5"`
	DistrictID         *int             `json:"district_id" binding:"omitempty,gte=1" example:"9"`
	UpazilaID          *int             `json:"upazila_id" binding:"omitempty,gte=1"`
	Address            *string          `json:"address" binding:"omitempty,max=300" example:"Kolatoli Road, Cox's Bazar"`
	Latitude           *float64         `json:"latitude" binding:"omitempty,gte=20,lte=27" example:"21.4272"`
	Longitude          *float64         `json:"longitude" binding:"omitempty,gte=88,lte=93" example:"91.9784"`
	GoogleMapURL       *string          `json:"google_map_url" binding:"omitempty,url,max=1000" example:"https://maps.google.com/?q=21.4272,91.9784"`
	CheckInTime        *string          `json:"check_in_time" binding:"omitempty,len=5" example:"14:00"`
	CheckOutTime       *string          `json:"check_out_time" binding:"omitempty,len=5" example:"12:00"`
	Amenities          []string         `json:"amenities" binding:"omitempty,max=40,dive,max=40" example:"wifi,pool,restaurant"`
	Policies           *string          `json:"policies" binding:"omitempty,max=5000"`
	CancellationPolicy *string          `json:"cancellation_policy" binding:"omitempty,max=1000"`
	TradeLicenseNumber *string          `json:"trade_license_number" binding:"omitempty,min=3,max=60" example:"TRAD/CXB/2024/012345"`
	SupportPhone       *string          `json:"support_phone" binding:"omitempty,max=20" example:"+8801711000000"`
	SupportEmail       *string          `json:"support_email" binding:"omitempty,email,max=150" example:"info@seapearl.com"`
	SupportWhatsapp    *string          `json:"support_whatsapp" binding:"omitempty,max=20"`
	SupportContacts    []SupportContact `json:"support_contacts" binding:"omitempty,max=10,dive"`
	NearbySpots        []NearbySpot     `json:"nearby_spots" binding:"omitempty,max=10,dive"`
}

// RoomRequest creates a room type (all fields) or edits one (send only what changes).
type RoomRequest struct {
	Name              *string  `json:"name" binding:"omitempty,min=2,max=120" example:"Deluxe Sea View King"`
	Category          *string  `json:"category" binding:"omitempty,oneof=standard deluxe super_deluxe premium suite family dormitory cottage villa" example:"deluxe"`
	GuestType         *string  `json:"guest_type" binding:"omitempty,oneof=any family couple bachelor female_only group" example:"couple"`
	BedType           *string  `json:"bed_type" binding:"omitempty,oneof=single double twin queen king bunk mixed" example:"king"`
	View              *string  `json:"view" binding:"omitempty,max=60" example:"Sea view"`
	Description       *string  `json:"description" binding:"omitempty,max=2000"`
	MaxAdults         *int     `json:"max_adults" binding:"omitempty,gte=1,lte=20" example:"2"`
	MaxChildren       *int     `json:"max_children" binding:"omitempty,gte=0,lte=10" example:"1"`
	SizeSqft          *int     `json:"size_sqft" binding:"omitempty,gte=50,lte=20000" example:"380"`
	PricePerNight     *int     `json:"price_per_night" binding:"omitempty,gte=100,lte=1000000" example:"8500"`
	WeekendPrice      *int     `json:"weekend_price" binding:"omitempty,gte=100,lte=1000000" example:"9500"`
	ClearWeekendPrice bool     `json:"clear_weekend_price" example:"false"`
	TotalRooms        *int     `json:"total_rooms" binding:"omitempty,gte=1,lte=500" example:"12"`
	BreakfastIncluded *bool    `json:"breakfast_included" example:"true"`
	Refundable        *bool    `json:"refundable" example:"true"`
	Services          []string `json:"services" binding:"omitempty,max=40,dive,max=40" example:"ac,tv,wifi,balcony"`
	IsActive          *bool    `json:"is_active" example:"true"`
	Position          *int     `json:"position" binding:"omitempty,gte=0,lte=1000"`
}

type UpdateImageRequest struct {
	Caption *string `json:"caption" binding:"omitempty,max=200"`
	Cover   bool    `json:"cover"`
}

// PayoutAccountRequest is where CholoBangladesh sends the hotel's money.
// The account number is stored encrypted (AES-256-GCM); only the last 4 digits are shown.
type PayoutAccountRequest struct {
	Method        string  `json:"method" binding:"required,oneof=bank bkash nagad rocket" example:"bank"`
	AccountName   string  `json:"account_name" binding:"required,min=2,max=120" example:"Sea Pearl Beach Resort Ltd"`
	AccountNumber string  `json:"account_number" binding:"required,min=6,max=34,alphanum" example:"1234567890123"`
	BankName      *string `json:"bank_name" binding:"omitempty,max=120" example:"Dutch-Bangla Bank"`
	Branch        *string `json:"branch" binding:"omitempty,max=120" example:"Cox's Bazar"`
	Routing       *string `json:"routing_number" binding:"omitempty,max=20,numeric" example:"090220527"`
}

type ReasonRequest struct {
	Reason string `json:"reason" binding:"required,min=3,max=500" example:"Trade licence photo is not readable"`
}

type OptionalReasonRequest struct {
	Reason *string `json:"reason" binding:"omitempty,max=500"`
}

type ReplyRequest struct {
	Reply string `json:"reply" binding:"required,min=2,max=2000" example:"Thank you for staying with us!"`
}

type VisibilityRequest struct {
	Visible bool `json:"visible" example:"false"`
}

// ================================================================== requests: tourist

// CreateBookingRequest books rooms. The price is computed by the server from the room's
// nightly rates (Thu/Fri nights use the weekend price) — the client never sends an amount.
type CreateBookingRequest struct {
	HotelID        string  `json:"hotel_id" binding:"required,uuid" example:"0193a0c4-9f7e-7c2a-a1d3-5f2b9c8e4d10"`
	RoomTypeID     string  `json:"room_type_id" binding:"required,uuid" example:"0193a0c4-9f7e-7c2a-a1d3-5f2b9c8e4d11"`
	CheckIn        string  `json:"check_in" binding:"required,datetime=2006-01-02" example:"2026-12-20"`
	CheckOut       string  `json:"check_out" binding:"required,datetime=2006-01-02" example:"2026-12-23"`
	Rooms          int     `json:"rooms" binding:"required,gte=1,lte=20" example:"1"`
	Adults         int     `json:"adults" binding:"required,gte=1,lte=100" example:"2"`
	Children       int     `json:"children" binding:"gte=0,lte=50" example:"0"`
	GuestName      string  `json:"guest_name" binding:"required,min=2,max=100,person_name" example:"Emma Watson"`
	GuestPhone     *string `json:"guest_phone" binding:"omitempty,max=20,intl_phone" example:"+8801711000000"` // optional (foreign travellers may have no local number)
	GuestEmail     *string `json:"guest_email" binding:"omitempty,email,max=150" example:"emma@example.com"`
	SpecialRequest *string `json:"special_request" binding:"omitempty,max=1000,safe_text" example:"Late check-in around 11 pm"`
}

// ================================================================== requests: admin

type CommissionRequest struct {
	Percent float64 `json:"percent" binding:"gte=0,lte=50" example:"10"`
	// UseDefault = drop the hotel's own rate and follow the platform hotel rate again (percent is ignored).
	UseDefault bool `json:"use_default"`
}

type FeatureRequest struct {
	Featured bool `json:"featured" example:"true"`
}

// CreatePayoutRequest settles paid stays with the hotel. Omit booking_ids to settle every eligible booking.
type CreatePayoutRequest struct {
	BookingIDs []string `json:"booking_ids" binding:"omitempty,max=500,dive,uuid"`
	Method     string   `json:"method" binding:"required,oneof=bank bkash nagad rocket cash" example:"bank"`
	Reference  string   `json:"reference" binding:"required,min=3,max=120" example:"DBBL-FT-88213450"`
	Note       *string  `json:"note" binding:"omitempty,max=500" example:"November settlement"`
}

// AdminVerifyRequest: an admin phoned the hotel about this stay.
//   - confirmed: the hotel has the booking, so the guest sees "Verified by CholoBangladesh". If the hotel had not
//     answered the request yet, this also accepts it on the hotel's behalf (the guest can pay right away).
//   - issue: something is wrong (no record, wrong room...) and is logged for follow-up; nothing changes for the guest.
type AdminVerifyRequest struct {
	Outcome       string  `json:"outcome" binding:"required,oneof=confirmed issue" example:"confirmed"`
	ContactName   string  `json:"contact_name" binding:"omitempty,max=100" example:"Rahim (front desk)"`
	Note          string  `json:"note" binding:"required,min=3,max=500" example:"Called the front desk, room 204 is held for the guest"`
	TourBookingID *string `json:"tour_booking_id" binding:"omitempty,uuid"` // the guide booking this check was made for
}

type AdminCancelRequest struct {
	Reason string `json:"reason" binding:"required,min=3,max=500" example:"Guest requested cancellation, refund issued"`
	Refund bool   `json:"refund" example:"true"`
}

// ================================================================== queries

type HotelQuery struct {
	Division     int      `form:"division_id" binding:"omitempty,gte=1" example:"1"`
	District     int      `form:"district_id" binding:"omitempty,gte=1" example:"9"`
	Spot         string   `form:"spot" binding:"omitempty,max=120" example:"coxs-bazar-sea-beach"` // id or slug
	PropertyType string   `form:"property_type" binding:"omitempty,oneof=hotel resort guest_house cottage eco_resort apartment hostel"`
	Stars        int      `form:"stars" binding:"omitempty,gte=1,lte=5" example:"4"` // minimum hotel class
	MinPrice     int      `form:"min_price" binding:"omitempty,gte=0,lte=10000000" example:"2000"`
	MaxPrice     int      `form:"max_price" binding:"omitempty,gte=0,lte=10000000" example:"15000"`
	GuestType    string   `form:"guest_type" binding:"omitempty,oneof=family couple bachelor female_only group"`
	Category     string   `form:"room_category" binding:"omitempty,oneof=standard deluxe super_deluxe premium suite family dormitory cottage villa"`
	Amenities    []string `form:"amenities" binding:"omitempty,max=10,dive,max=40"`
	Guests       int      `form:"guests" binding:"omitempty,gte=1,lte=100" example:"2"`
	Rooms        int      `form:"rooms" binding:"omitempty,gte=1,lte=20" example:"1"`
	CheckIn      string   `form:"check_in" binding:"omitempty,datetime=2006-01-02" example:"2026-12-20"`
	CheckOut     string   `form:"check_out" binding:"omitempty,datetime=2006-01-02" example:"2026-12-23"`
	Featured     *bool    `form:"featured"`
	MinRating    float64  `form:"-"`
	listing.Params
}

type AdminHotelQuery struct {
	Status   string `form:"status" binding:"omitempty,oneof=draft pending approved rejected suspended"`
	District int    `form:"district_id" binding:"omitempty,gte=1"`
	Owner    string `form:"owner" binding:"omitempty,max=100"` // e-mail or username
	listing.Params
}

type AvailabilityQuery struct {
	CheckIn  string `form:"check_in" binding:"required,datetime=2006-01-02" example:"2026-12-20"`
	CheckOut string `form:"check_out" binding:"required,datetime=2006-01-02" example:"2026-12-23"`
	Rooms    int    `form:"rooms" binding:"omitempty,gte=1,lte=20" example:"1"`
}

type BookingQuery struct {
	Status        string `form:"status" binding:"omitempty,oneof=pending_payment confirmed checked_in completed cancelled expired no_show"`
	PaymentStatus string `form:"payment_status" binding:"omitempty,oneof=unpaid paid refunded"`
	From          string `form:"from" binding:"omitempty,datetime=2006-01-02"`
	To            string `form:"to" binding:"omitempty,datetime=2006-01-02"`
	Upcoming      bool   `form:"upcoming"`
	HotelID       string `form:"hotel_id" binding:"omitempty,uuid"` // admin only
	GuestID       string `form:"guest_id" binding:"omitempty,uuid"` // admin only: one traveller's stays
	listing.Params
}

type ReviewQuery struct {
	WithPhotos bool `form:"with_photos"`
	listing.Params
}

type AdminReviewQuery struct {
	HotelID string `form:"hotel_id" binding:"omitempty,uuid"`
	Hidden  bool   `form:"include_hidden"`
	listing.Params
}

type PaymentQuery struct {
	Status  string `form:"status" binding:"omitempty,oneof=initiated success failed cancelled duplicate refunded"`
	HotelID string `form:"hotel_id" binding:"omitempty,uuid"`
	listing.Params
}

type PayoutQuery struct {
	HotelID string `form:"hotel_id" binding:"omitempty,uuid"`
	listing.Params
}

// ================================================================== responses

type GeoRef struct {
	ID   int    `json:"id" example:"9"`
	Name string `json:"name" example:"Cox's Bazar"`
	Slug string `json:"slug" example:"coxs-bazar"`
}

type SpotRef struct {
	ID            string   `json:"id"`
	Slug          string   `json:"slug" example:"coxs-bazar-sea-beach"`
	Title         string   `json:"title" example:"Cox's Bazar Sea Beach"`
	CoverImageURL *string  `json:"cover_image_url"`
	LocationName  string   `json:"location_name"`
	DistanceKm    *float64 `json:"distance_km" example:"0.5"`
}

type ImageResponse struct {
	ID      string  `json:"id"`
	URL     string  `json:"url"`
	Caption *string `json:"caption,omitempty"`
	Cover   bool    `json:"cover"`
}

type RoomResponse struct {
	ID                string          `json:"id"`
	Name              string          `json:"name" example:"Deluxe Sea View King"`
	Category          string          `json:"category" example:"deluxe"`
	GuestType         string          `json:"guest_type" example:"couple"`
	BedType           string          `json:"bed_type" example:"king"`
	View              *string         `json:"view"`
	Description       string          `json:"description"`
	MaxAdults         int             `json:"max_adults" example:"2"`
	MaxChildren       int             `json:"max_children" example:"1"`
	SizeSqft          *int            `json:"size_sqft" example:"380"`
	PricePerNight     int             `json:"price_per_night" example:"8500"`
	WeekendPrice      *int            `json:"weekend_price" example:"9500"`
	TotalRooms        int             `json:"total_rooms" example:"12"`
	BreakfastIncluded bool            `json:"breakfast_included"`
	Refundable        bool            `json:"refundable"`
	Services          []string        `json:"services"`
	IsActive          bool            `json:"is_active"`
	Position          int             `json:"position"`
	Images            []ImageResponse `json:"images"`
	// Filled only by the availability endpoint.
	Available  *int `json:"available,omitempty" example:"4"`
	StayTotal  *int `json:"stay_total,omitempty" example:"26500"` // all nights × requested rooms
	NightCount *int `json:"nights,omitempty" example:"3"`
}

type SupportResponse struct {
	Phone    *string          `json:"phone"`
	Email    *string          `json:"email"`
	WhatsApp *string          `json:"whatsapp"`
	Team     []SupportContact `json:"team"`
}

// HotelCard is the list item (search results, spot page, home page).
type HotelCard struct {
	ID            string    `json:"id"`
	Slug          string    `json:"slug" example:"sea-pearl-beach-resort"`
	Name          string    `json:"name" example:"Sea Pearl Beach Resort"`
	Headline      *string   `json:"headline"`
	PropertyType  string    `json:"property_type" example:"resort"`
	StarRating    int       `json:"star_rating" example:"5"`
	CoverImageURL *string   `json:"cover_image_url"`
	Images        []string  `json:"images"` // first few photos for the card slider
	Address       *string   `json:"address"`
	Division      *GeoRef   `json:"division"`
	District      *GeoRef   `json:"district"`
	NearbySpots   []SpotRef `json:"nearby_spots"`
	Amenities     []string  `json:"amenities"`
	StartingPrice *int      `json:"starting_price" example:"6500"` // cheapest room per night
	MaxPrice      *int      `json:"max_price" example:"22000"`
	Currency      string    `json:"currency" example:"BDT"`
	RatingAvg     float64   `json:"rating_avg" example:"4.6"`
	RatingCount   int       `json:"rating_count" example:"128"`
	IsFeatured    bool      `json:"is_featured"`
}

type HotelPage = response.Page[HotelCard]

// HotelResponse is the public details page.
type HotelResponse struct {
	HotelCard
	Description        string          `json:"description"`
	Latitude           *float64        `json:"latitude"`
	Longitude          *float64        `json:"longitude"`
	GoogleMapURL       *string         `json:"google_map_url"`
	CheckInTime        string          `json:"check_in_time" example:"14:00"`
	CheckOutTime       string          `json:"check_out_time" example:"12:00"`
	Policies           *string         `json:"policies"`
	CancellationPolicy *string         `json:"cancellation_policy"`
	Gallery            []ImageResponse `json:"gallery"`
	Rooms              []RoomResponse  `json:"rooms"`
	Support            SupportResponse `json:"support"`
	LicenseVerified    bool            `json:"license_verified"` // trade licence checked by CholoBangladesh
	BookingCount       int             `json:"booking_count"`
}

// MyHotelResponse is the hotel portal view (everything, incl. verification state).
type MyHotelResponse struct {
	HotelResponse
	Status             string        `json:"status" example:"pending" enums:"draft,pending,approved,rejected,suspended"`
	StatusReason       *string       `json:"status_reason"`
	SubmittedAt        *string       `json:"submitted_at"`
	ReviewedAt         *string       `json:"reviewed_at"`
	DivisionID         *int          `json:"division_id"`
	DistrictID         *int          `json:"district_id"`
	UpazilaID          *int          `json:"upazila_id"`
	TradeLicenseNumber *string       `json:"trade_license_number"`
	HasTradeLicense    bool          `json:"has_trade_license_file"`
	CommissionPercent  float64       `json:"commission_percent" example:"10"`
	CommissionCustom   bool          `json:"commission_custom"` // own negotiated rate (else the platform rate)
	PayoutAccount      *PayoutAcct   `json:"payout_account"`
	Missing            []string      `json:"missing"` // what still blocks "submit for verification"
	CanSubmit          bool          `json:"can_submit"`
	Owner              *OwnerSummary `json:"owner,omitempty"`
	CreatedAt          string        `json:"created_at"`
}

type PayoutAcct struct {
	Method      string  `json:"method" example:"bank"`
	AccountName string  `json:"account_name"`
	Masked      string  `json:"account_masked" example:"•••• 0123"`
	BankName    *string `json:"bank_name"`
	Branch      *string `json:"branch"`
	Routing     *string `json:"routing_number"`
}

type OwnerSummary struct {
	ID       string  `json:"id"`
	Username *string `json:"username"`
	Email    *string `json:"email"`
	FullName string  `json:"full_name"`
	Status   string  `json:"status"`
}

// AdminHotelResponse adds the private trade-licence link (signed, 10 minutes).
type AdminHotelResponse struct {
	MyHotelResponse
	TradeLicenseURL *string     `json:"trade_license_url"`
	Stats           *HotelStats `json:"stats,omitempty"`
}

type AdminHotelPage = response.Page[MyHotelResponse]

type AvailabilityResponse struct {
	CheckIn  string         `json:"check_in"`
	CheckOut string         `json:"check_out"`
	Nights   int            `json:"nights"`
	Rooms    []RoomResponse `json:"rooms"`
}

type OptionsResponse struct {
	PropertyTypes  []string `json:"property_types"`
	RoomCategories []string `json:"room_categories"`
	GuestTypes     []string `json:"guest_types"`
	BedTypes       []string `json:"bed_types"`
	Amenities      []string `json:"amenities"`
	RoomServices   []string `json:"room_services"`
	PayoutMethods  []string `json:"payout_methods"`
	MinPrice       int      `json:"min_price"`
	MaxPrice       int      `json:"max_price"`
	Sorts          []string `json:"sorts"`
}

// ------------------------------------------------------------------ bookings

type Night struct {
	Date  string `json:"date" example:"2026-12-20"`
	Price int    `json:"price" example:"8500"`
}

type BookingHotel struct {
	ID            string  `json:"id"`
	Slug          string  `json:"slug"`
	Name          string  `json:"name"`
	CoverImageURL *string `json:"cover_image_url"`
	Address       *string `json:"address"`
	District      *string `json:"district"`
	GoogleMapURL  *string `json:"google_map_url"`
	SupportPhone  *string `json:"support_phone"` // shown after payment
	SupportEmail  *string `json:"support_email"`
	CheckInTime   string  `json:"check_in_time"`
	CheckOutTime  string  `json:"check_out_time"`
	StarRating    int     `json:"star_rating"`
}

type BookingGuest struct {
	ID          string  `json:"id"`
	FullName    string  `json:"full_name"`
	AvatarURL   *string `json:"avatar_url"`
	CountryCode *string `json:"country_code"`
	Email       *string `json:"email,omitempty"`
}

type BookingResponse struct {
	ID               string        `json:"id"`
	Code             string        `json:"code" example:"HB-7K2M9Q"`
	Hotel            *BookingHotel `json:"hotel"`
	RoomTypeID       string        `json:"room_type_id"`
	RoomName         string        `json:"room_name"`
	RoomImage        *string       `json:"room_image"`
	CheckIn          string        `json:"check_in" example:"2026-12-20"`
	CheckOut         string        `json:"check_out" example:"2026-12-23"`
	Nights           int           `json:"nights" example:"3"`
	Rooms            int           `json:"rooms" example:"1"`
	Adults           int           `json:"adults" example:"2"`
	Children         int           `json:"children" example:"0"`
	GuestName        string        `json:"guest_name"`
	GuestPhone       *string       `json:"guest_phone"`
	GuestEmail       *string       `json:"guest_email"`
	SpecialRequest   *string       `json:"special_request"`
	NightlyBreakdown []Night       `json:"nightly_breakdown"`
	Subtotal         int           `json:"subtotal" example:"26500"`
	TotalAmount      int           `json:"total_amount" example:"26500"`
	OriginalAmount   *int          `json:"original_amount,omitempty" example:"28000"` // before the coupon
	DiscountAmount   int           `json:"discount_amount" example:"1500"`
	CouponHint       *string       `json:"coupon_hint,omitempty" example:"COX•••25"`
	Currency         string        `json:"currency" example:"BDT"`
	Status           string        `json:"status" example:"confirmed" enums:"pending_payment,confirmed,checked_in,completed,cancelled,expired,no_show"`
	PaymentStatus    string        `json:"payment_status" example:"paid" enums:"unpaid,paid,refunded"`
	StatusReason     *string       `json:"status_reason"`
	HoldExpiresAt    *string       `json:"hold_expires_at"`
	AcceptedAt       *string       `json:"accepted_at"` // when the hotel confirmed the request
	PaidAt           *string       `json:"paid_at"`
	CheckedInAt      *string       `json:"checked_in_at"`
	CompletedAt      *string       `json:"completed_at"`
	CancelledAt      *string       `json:"cancelled_at"`
	CreatedAt        string        `json:"created_at"`
	HasReview        bool          `json:"has_review"`
	Guest            *BookingGuest `json:"guest,omitempty"` // hotel + admin
	// Money split — visible to the hotel and admins only.
	CommissionPercent *float64 `json:"commission_percent,omitempty"`
	CommissionAmount  *int     `json:"commission_amount,omitempty"`
	HotelAmount       *int     `json:"hotel_amount,omitempty"`
	PayoutID          *string  `json:"payout_id,omitempty"`
	IntegrityOK       *bool    `json:"integrity_ok,omitempty"` // admin only
	// What the viewer can do now.
	CanPay      bool `json:"can_pay"`
	CanCancel   bool `json:"can_cancel"`
	CanReview   bool `json:"can_review"`
	CanCheckIn  bool `json:"can_check_in"`
	CanCheckOut bool `json:"can_check_out"`
	CanNoShow   bool `json:"can_no_show"`
	CanAccept   bool `json:"can_accept"` // hotel: confirm the request
	CanReject   bool `json:"can_reject"`

	// Set once a CholoBangladesh admin phoned the hotel and confirmed the stay ("Verified by CholoBangladesh").
	AdminVerification *AdminVerification `json:"admin_verification,omitempty"`
}

type AdminVerification struct {
	VerifiedAt  string  `json:"verified_at"`
	ByName      string  `json:"by_name"`                // the admin (first name only for guests)
	ByID        *string `json:"by_id,omitempty"`        // admin only
	ContactName *string `json:"contact_name,omitempty"` // who answered at the hotel (hotel + admin)
	Note        *string `json:"note,omitempty"`         // hotel + admin
}

type BookingPage = response.Page[BookingResponse]

type PayOnlineResponse struct {
	PaymentURL string `json:"payment_url" example:"https://sandbox.aamarpay.com/paynow.php?track=..."`
	TranID     string `json:"tran_id" example:"CBHA2B3C4D5E6F7G8H9J0K1L2M3"`
	Amount     int    `json:"amount" example:"26500"`
	Currency   string `json:"currency" example:"BDT"`
	Sandbox    bool   `json:"sandbox"`
}

type PaymentEvent struct {
	Event     string `json:"event"`
	Payload   any    `json:"payload,omitempty"`
	IPAddress string `json:"ip_address,omitempty"`
	CreatedAt string `json:"created_at"`
}

type PaymentResponse struct {
	ID               string         `json:"id"`
	TranID           string         `json:"tran_id"`
	Mode             string         `json:"mode" example:"sandbox"`
	BookingID        string         `json:"booking_id"`
	BookingCode      string         `json:"booking_code"`
	HotelID          string         `json:"hotel_id"`
	HotelName        string         `json:"hotel_name"`
	PayerID          string         `json:"payer_id"`
	PayerName        string         `json:"payer_name"`
	Amount           int            `json:"amount"`
	Currency         string         `json:"currency"`
	Status           string         `json:"status" enums:"initiated,success,failed,cancelled,duplicate,refunded"`
	PgTxnID          *string        `json:"pg_txn_id"`
	BankTxn          *string        `json:"bank_txn"`
	PaymentType      *string        `json:"payment_type"`
	CardNumber       *string        `json:"card_number"`
	PaidAmount       *float64       `json:"paid_amount"`
	StoreAmount      *float64       `json:"store_amount"`
	ProcessingCharge *float64       `json:"processing_charge"`
	FailureReason    *string        `json:"failure_reason"`
	IntegrityOK      bool           `json:"integrity_ok"`
	VerifiedAt       *string        `json:"verified_at"`
	CreatedAt        string         `json:"created_at"`
	Events           []PaymentEvent `json:"events,omitempty"`
}

type PaymentPage = response.Page[PaymentResponse]

// ------------------------------------------------------------------ dashboard & payouts

type MonthStat struct {
	Month    string `json:"month" example:"2026-11"`
	Bookings int64  `json:"bookings"`
	Revenue  int64  `json:"revenue"`
	Earnings int64  `json:"earnings"`
}

type HotelStats struct {
	TotalBookings    int64       `json:"total_bookings"`
	ActiveBookings   int64       `json:"active_bookings"`
	UpcomingCheckIns int64       `json:"upcoming_check_ins"` // next 7 days
	TodayCheckIns    int64       `json:"today_check_ins"`
	TodayCheckOuts   int64       `json:"today_check_outs"`
	InHouse          int64       `json:"in_house"`
	PendingPayment   int64       `json:"pending_payment"`
	PendingRequests  int64       `json:"pending_requests"`
	Cancelled        int64       `json:"cancelled"`
	GrossRevenue     int64       `json:"gross_revenue"`
	Commission       int64       `json:"commission"`
	HotelEarnings    int64       `json:"hotel_earnings"`
	PaidOut          int64       `json:"paid_out"`
	PendingPayout    int64       `json:"pending_payout"`    // earned, waiting for CholoBangladesh to pay
	UpcomingEarnings int64       `json:"upcoming_earnings"` // paid by guests, stay not started
	RoomNightsBooked int64       `json:"room_nights_booked"`
	RoomNightsMonth  int64       `json:"room_nights_this_month"`
	RoomInventory    int64       `json:"room_inventory"`
	OccupancyMonth   float64     `json:"occupancy_this_month_percent"`
	Months           []MonthStat `json:"months"`
}

type DashboardResponse struct {
	Hotel         HotelCard         `json:"hotel"`
	Status        string            `json:"status"`
	StatusReason  *string           `json:"status_reason"`
	Stats         HotelStats        `json:"stats"`
	Requests      []BookingResponse `json:"requests"` // waiting for the hotel to confirm
	TodayArrivals []BookingResponse `json:"today_arrivals"`
	Upcoming      []BookingResponse `json:"upcoming"`
	Recent        []BookingResponse `json:"recent"`
	LatestReviews []ReviewResponse  `json:"latest_reviews"`
	Missing       []string          `json:"missing"`
	PayoutAccount bool              `json:"has_payout_account"`
}

type PayoutResponse struct {
	ID              string  `json:"id"`
	Code            string  `json:"code" example:"PO-3XK8M2"`
	HotelID         string  `json:"hotel_id"`
	HotelName       string  `json:"hotel_name"`
	Amount          int     `json:"amount" example:"95400"`
	GrossAmount     int     `json:"gross_amount" example:"106000"`
	Commission      int     `json:"commission" example:"10600"`
	Currency        string  `json:"currency"`
	BookingCount    int     `json:"booking_count"`
	Method          string  `json:"method"`
	Reference       string  `json:"reference"`
	Note            *string `json:"note"`
	AccountSnapshot *string `json:"account"`
	IntegrityOK     bool    `json:"integrity_ok"`
	CreatedAt       string  `json:"created_at"`
}

type PayoutPage = response.Page[PayoutResponse]

// SettlementResponse is what CholoBangladesh owes one hotel right now.
type SettlementResponse struct {
	HotelID       string            `json:"hotel_id"`
	HotelName     string            `json:"hotel_name"`
	PayoutAccount *PayoutAcct       `json:"payout_account"`
	BookingCount  int               `json:"booking_count"`
	Gross         int               `json:"gross"`
	Commission    int               `json:"commission"`
	Payable       int               `json:"payable"`
	Bookings      []BookingResponse `json:"bookings"`
	Blocked       []string          `json:"blocked_booking_codes"` // failed integrity check — never paid out
}

type PlatformStats struct {
	Hotels        map[string]int64 `json:"hotels"`
	Bookings      map[string]int64 `json:"bookings"`
	GrossRevenue  int64            `json:"gross_revenue"`
	Commission    int64            `json:"commission"`
	HotelEarnings int64            `json:"hotel_earnings"`
	PaidOut       int64            `json:"paid_out"`
	PendingPayout int64            `json:"pending_payout"`
	RefundsDue    int64            `json:"refunds_due"`
	PaymentsToday int64            `json:"payments_today"`
	RevenueToday  int64            `json:"revenue_today"`
	Months        []MonthStat      `json:"months"`
}

// ------------------------------------------------------------------ reviews

type ReviewAuthor struct {
	FullName    string  `json:"full_name"`
	AvatarURL   *string `json:"avatar_url"`
	CountryCode *string `json:"country_code"`
}

type ReviewResponse struct {
	ID            string          `json:"id"`
	HotelID       string          `json:"hotel_id"`
	HotelName     string          `json:"hotel_name,omitempty"`
	BookingID     string          `json:"booking_id"`
	RoomName      string          `json:"room_name,omitempty"`
	StayMonth     string          `json:"stay_month,omitempty" example:"2026-12"`
	Rating        float64         `json:"rating" example:"4.5"`
	Title         *string         `json:"title"`
	Comment       string          `json:"comment"`
	Images        []ImageResponse `json:"images"`
	Author        ReviewAuthor    `json:"author"`
	HotelReply    *string         `json:"hotel_reply"`
	RepliedAt     *string         `json:"replied_at"`
	IsVisible     bool            `json:"is_visible"`
	Editable      bool            `json:"editable"` // the author can still edit (48 h window)
	EditableUntil string          `json:"editable_until"`
	CreatedAt     string          `json:"created_at"`
	UpdatedAt     string          `json:"updated_at"`
}

type ReviewSummary struct {
	Average float64          `json:"average" example:"4.5"`
	Count   int64            `json:"count" example:"12"`
	Stars   map[string]int64 `json:"stars"` // "1".."5" (rounded)
}

type ReviewList struct {
	Summary ReviewSummary                 `json:"summary"`
	Reviews response.Page[ReviewResponse] `json:"reviews"`
}

type ReviewPage = response.Page[ReviewResponse]

// ------------------------------------------------------------------ calendar

type CalendarQuery struct {
	From   string `form:"from" binding:"omitempty,datetime=2006-01-02" example:"2026-12-01"` // default: today
	Days   int    `form:"days" binding:"omitempty,gte=1,lte=92" example:"62"`                // default 62
	RoomID string `form:"room_type_id" binding:"omitempty,uuid"`                             // only this room type
}

type CalendarRoom struct {
	RoomTypeID string `json:"room_type_id"`
	Free       int    `json:"free" example:"4"`
	Price      int    `json:"price" example:"9500"`
}

type CalendarDay struct {
	Date      string         `json:"date" example:"2026-12-20"`
	Available bool           `json:"available"`           // at least one room free that night
	MinPrice  *int           `json:"min_price,omitempty"` // cheapest free room that night
	Rooms     []CalendarRoom `json:"rooms"`
}

// CalendarResponse: per-night availability and price for the date-range picker.
type CalendarResponse struct {
	From string        `json:"from"`
	Days []CalendarDay `json:"days"`
}
