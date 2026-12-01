// Package traveller: the traveller's dashboard in ONE read-only call — tours and hotel stays by state,
// the next trip, upcoming trips, money spent / saved, places visited, trips waiting for a review and the
// traveller's own reviews. Everything is scoped to the signed-in user (role = user).
package traveller

import (
	"context"
	"net/http"
	"strings"
	"time"

	"cholobangladesh-server/internal/http/middleware"
	"cholobangladesh-server/internal/shared"
	"cholobangladesh-server/internal/shared/web"
	"cholobangladesh-server/pkg/response"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type Module struct {
	db *gorm.DB
	d  *shared.Deps
}

func New(d *shared.Deps) *Module { return &Module{db: d.DB, d: d} }

func (m *Module) Routes(rg *gin.RouterGroup) {
	rg.GET("/me/overview", middleware.NoStore(), m.d.Auth(), middleware.RequireRole(shared.RoleUser), m.overview)
}

// ------------------------------------------------------------------ DTOs

type TourCounts struct {
	Pending   int64 `json:"pending"`   // waiting for the guide
	Upcoming  int64 `json:"upcoming"`  // accepted, not finished
	Completed int64 `json:"completed"` // done
	Cancelled int64 `json:"cancelled"` // cancelled / declined
	Total     int64 `json:"total"`
}

type StayCounts struct {
	Waiting   int64 `json:"waiting"`   // requested / waiting for payment
	Upcoming  int64 `json:"upcoming"`  // confirmed / checked in
	Completed int64 `json:"completed"` // stayed
	Cancelled int64 `json:"cancelled"` // cancelled / declined / expired / no-show
	Total     int64 `json:"total"`
}

type Trip struct {
	Kind     string  `json:"kind"` // tour | stay
	ID       string  `json:"id"`
	Code     string  `json:"code"`
	Title    string  `json:"title"`
	Subtitle *string `json:"subtitle,omitempty"` // guide name / room
	Place    *string `json:"place,omitempty"`
	Image    *string `json:"image,omitempty"`
	Start    string  `json:"start"`
	End      string  `json:"end"`
	Status   string  `json:"status"`
	Payment  string  `json:"payment_status"`
	Amount   int     `json:"amount"`
	CanPay   bool    `json:"can_pay"`
}

type Review struct {
	Kind      string    `json:"kind"` // tour | stay
	ID        string    `json:"id"`
	BookingID string    `json:"booking_id"`
	Rating    float64   `json:"rating"` // hotel reviews can be half stars (3.5)
	Title     *string   `json:"title,omitempty"`
	Comment   string    `json:"comment"`
	Target    string    `json:"target"` // guide / hotel name
	Place     *string   `json:"place,omitempty"`
	Image     *string   `json:"image,omitempty"`
	Reply     *string   `json:"reply,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type MonthSpend struct {
	Month  string `json:"month" example:"2026-12"`
	Label  string `json:"label" example:"Dec"`
	Tours  int64  `json:"tours"`
	Hotels int64  `json:"hotels"`
}

type Overview struct {
	Tours    TourCounts   `json:"tours"`
	Stays    StayCounts   `json:"stays"`
	Spent    int64        `json:"spent"` // paid tours + paid stays (৳)
	Saved    int64        `json:"saved"` // coupon discounts on paid bookings
	Places   int64        `json:"places_visited"`
	Spending []MonthSpend `json:"spending"` // last 6 months
	Next     *Trip        `json:"next,omitempty"`
	Upcoming []Trip       `json:"upcoming"`
	ToReview []Trip       `json:"to_review"`
	Reviews  []Review     `json:"reviews"`
	Reviewed int64        `json:"reviews_written"`
}

// ------------------------------------------------------------------ handler

// overview godoc
//
//	@Summary	Traveller dashboard: tours & stays by state, next trip, upcoming, spend, places, reviews to write, my reviews
//	@Tags		05. Account
//	@Produce	json
//	@Security	BearerAuth
//	@Success	200	{object}	response.Body{data=Overview}
//	@Router		/me/overview [get]
func (m *Module) overview(c *gin.Context) {
	res, err := m.build(c.Request.Context(), web.UserID(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OK(c, http.StatusOK, "", res)
}

var dhaka = func() *time.Location {
	if l, err := time.LoadLocation("Asia/Dhaka"); err == nil {
		return l
	}
	return time.FixedZone("BST", 6*3600)
}()

const tripCols = `kind, id, code, title, subtitle, place, image, start, "end", status, payment_status, amount, can_pay`

// tours + stays as one shape (used for "upcoming" and "to review")
const tripsSQL = `
SELECT 'tour' AS kind, b.id::text AS id, b.code, COALESCE(g.title, 'Guided tour') AS title, gp.full_name AS subtitle, s.title AS place,
       s.cover_image_url AS image, b.tour_date::text AS start, b.end_date::text AS "end", b.status, b.payment_status, b.total_amount AS amount,
       (b.status = 'accepted' AND b.payment_status = 'unpaid') AS can_pay, b.created_at
  FROM bookings b
  LEFT JOIN guide_gigs g ON g.id = b.gig_id
  LEFT JOIN tourist_spots s ON s.id = b.spot_id
  LEFT JOIN user_profiles gp ON gp.user_id = b.guide_id
 WHERE b.user_id = @u AND (%TOUR%)
UNION ALL
SELECT 'stay', h.id::text, h.code, ho.name, h.room_name, d.name, ho.cover_image_url, h.check_in::text, h.check_out::text, h.status,
       h.payment_status, h.total_amount, (h.status = 'pending_payment' AND h.payment_status = 'unpaid'), h.created_at
  FROM hotel_bookings h
  JOIN hotels ho ON ho.id = h.hotel_id
  LEFT JOIN districts d ON d.id = ho.district_id
 WHERE h.user_id = @u AND (%STAY%)`

func (m *Module) trips(ctx context.Context, user uuid.UUID, tour, stay, order string, limit int) ([]Trip, error) {
	q := strings.NewReplacer("%TOUR%", tour, "%STAY%", stay).Replace(tripsSQL)
	var out []Trip
	err := m.db.WithContext(ctx).Raw("SELECT "+tripCols+" FROM ("+q+") t ORDER BY "+order+" LIMIT @n",
		map[string]any{"u": user, "today": today(), "n": limit}).Scan(&out).Error
	if out == nil {
		out = []Trip{}
	}
	return out, err
}

func today() string { return time.Now().In(dhaka).Format(time.DateOnly) }

func (m *Module) build(ctx context.Context, user uuid.UUID) (*Overview, error) {
	db := m.db.WithContext(ctx)
	o := &Overview{}
	t := today()

	db.Raw(`SELECT COUNT(*) FILTER (WHERE status = 'pending'),
		COUNT(*) FILTER (WHERE status = 'accepted' AND end_date >= ?::date),
		COUNT(*) FILTER (WHERE status = 'completed'),
		COUNT(*) FILTER (WHERE status IN ('cancelled', 'rejected')), COUNT(*)
		FROM bookings WHERE user_id = ?`, t, user).Row().Scan(&o.Tours.Pending, &o.Tours.Upcoming, &o.Tours.Completed, &o.Tours.Cancelled, &o.Tours.Total)
	db.Raw(`SELECT COUNT(*) FILTER (WHERE status IN ('requested', 'pending_payment')),
		COUNT(*) FILTER (WHERE status IN ('confirmed', 'checked_in') AND check_out >= ?::date),
		COUNT(*) FILTER (WHERE status = 'completed'),
		COUNT(*) FILTER (WHERE status IN ('cancelled', 'rejected', 'expired', 'no_show')), COUNT(*)
		FROM hotel_bookings WHERE user_id = ?`, t, user).Row().Scan(&o.Stays.Waiting, &o.Stays.Upcoming, &o.Stays.Completed, &o.Stays.Cancelled, &o.Stays.Total)

	db.Raw(`SELECT
		COALESCE((SELECT SUM(total_amount) FROM bookings WHERE user_id = @u AND payment_status = 'paid'), 0) +
		COALESCE((SELECT SUM(total_amount) FROM hotel_bookings WHERE user_id = @u AND payment_status = 'paid'), 0),
		COALESCE((SELECT SUM(discount_amount) FROM bookings WHERE user_id = @u AND payment_status = 'paid'), 0) +
		COALESCE((SELECT SUM(discount_amount) FROM hotel_bookings WHERE user_id = @u AND payment_status = 'paid'), 0),
		(SELECT COUNT(DISTINCT spot_id) FROM bookings WHERE user_id = @u AND status = 'completed') +
		(SELECT COUNT(DISTINCT ho.district_id) FROM hotel_bookings h JOIN hotels ho ON ho.id = h.hotel_id
		   WHERE h.user_id = @u AND h.status = 'completed' AND ho.district_id NOT IN
		     (SELECT s.district_id FROM bookings b JOIN tourist_spots s ON s.id = b.spot_id WHERE b.user_id = @u AND b.status = 'completed')),
		(SELECT COUNT(*) FROM reviews WHERE user_id = @u) + (SELECT COUNT(*) FROM hotel_reviews WHERE user_id = @u)`,
		map[string]any{"u": user}).Row().Scan(&o.Spent, &o.Saved, &o.Places, &o.Reviewed)

	// spending per month (last 6, Dhaka time) — empty months are 0
	var spend []struct {
		Start  time.Time
		Tours  int64
		Hotels int64
	}
	if err := db.Raw(`WITH m AS (SELECT generate_series(date_trunc('month', now() AT TIME ZONE 'Asia/Dhaka') - interval '5 months',
			date_trunc('month', now() AT TIME ZONE 'Asia/Dhaka'), interval '1 month') AS start)
		SELECT m.start,
			COALESCE((SELECT SUM(total_amount) FROM bookings WHERE user_id = @u AND payment_status = 'paid'
				AND paid_at AT TIME ZONE 'Asia/Dhaka' >= m.start AND paid_at AT TIME ZONE 'Asia/Dhaka' < m.start + interval '1 month'), 0) AS tours,
			COALESCE((SELECT SUM(total_amount) FROM hotel_bookings WHERE user_id = @u AND payment_status = 'paid'
				AND paid_at AT TIME ZONE 'Asia/Dhaka' >= m.start AND paid_at AT TIME ZONE 'Asia/Dhaka' < m.start + interval '1 month'), 0) AS hotels
		FROM m ORDER BY m.start`, map[string]any{"u": user}).Scan(&spend).Error; err != nil {
		return nil, err
	}
	for _, s := range spend {
		o.Spending = append(o.Spending, MonthSpend{Month: s.Start.Format("2006-01"), Label: s.Start.Format("Jan"), Tours: s.Tours, Hotels: s.Hotels})
	}

	var err error
	// upcoming: open tours / stays that have not ended, soonest first
	if o.Upcoming, err = m.trips(ctx, user,
		"b.status IN ('pending', 'accepted') AND b.end_date >= CAST(@today AS date)",
		"h.status IN ('requested', 'pending_payment', 'confirmed', 'checked_in') AND h.check_out >= CAST(@today AS date)",
		"start, kind", 30); err != nil { // the dashboard shows 5; the count needs the rest
		return nil, err
	}
	for i := range o.Upcoming {
		if s := o.Upcoming[i].Status; s == "accepted" || s == "confirmed" || s == "checked_in" {
			o.Next = &o.Upcoming[i]
			break
		}
	}
	if o.Next == nil && len(o.Upcoming) > 0 {
		o.Next = &o.Upcoming[0]
	}
	// finished and paid, no review yet
	if o.ToReview, err = m.trips(ctx, user,
		"b.status = 'completed' AND b.payment_status = 'paid' AND NOT EXISTS (SELECT 1 FROM reviews r WHERE r.booking_id = b.id)",
		"h.status = 'completed' AND h.payment_status = 'paid' AND NOT EXISTS (SELECT 1 FROM hotel_reviews r WHERE r.booking_id = h.id)",
		`"end" DESC`, 6); err != nil {
		return nil, err
	}

	if err := db.Raw(`SELECT * FROM (
		SELECT 'tour' AS kind, r.id::text AS id, r.booking_id::text AS booking_id, r.rating, NULL::text AS title, r.comment,
		       COALESCE(gp.full_name, 'Guide') AS target, s.title AS place, s.cover_image_url AS image, r.guide_reply AS reply, r.created_at
		  FROM reviews r LEFT JOIN user_profiles gp ON gp.user_id = r.guide_id LEFT JOIN tourist_spots s ON s.id = r.spot_id
		 WHERE r.user_id = @u
		UNION ALL
		SELECT 'stay', r.id::text, r.booking_id::text, r.rating, r.title, r.comment, ho.name, d.name, ho.cover_image_url, r.hotel_reply, r.created_at
		  FROM hotel_reviews r JOIN hotels ho ON ho.id = r.hotel_id LEFT JOIN districts d ON d.id = ho.district_id
		 WHERE r.user_id = @u) x ORDER BY created_at DESC LIMIT 6`, map[string]any{"u": user}).Scan(&o.Reviews).Error; err != nil {
		return nil, err
	}
	if o.Reviews == nil {
		o.Reviews = []Review{}
	}
	return o, nil
}
