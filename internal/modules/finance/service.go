// Package finance: the platform commission CholoBangladesh keeps on every paid booking (Fiverr-style),
// its signed history, and platform revenue.
//
// Security:
//   - only staff with finance.commission (the CEO by default) can change a rate; a reason is required
//   - rates are APPEND-ONLY (DB trigger) and every row is HMAC-signed; a row that fails its signature is
//     never used (the last valid rate wins) and an alert is logged
//   - bookings FREEZE the rate (guide: at payment confirmation; hotel: at request time) and keep the rate id,
//     so changing the rate never touches money that is already settled
package finance

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"cholobangladesh-server/internal/shared"
	"cholobangladesh-server/pkg/apperror"
	"cholobangladesh-server/pkg/secure"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

var (
	ErrBadKind    = apperror.New(http.StatusUnprocessableEntity, "COMMISSION_BAD_KIND", "kind must be guide or hotel")
	ErrBadPercent = apperror.New(http.StatusUnprocessableEntity, "COMMISSION_BAD_PERCENT", "the commission must be between 0% and 50%")
	ErrSame       = apperror.New(http.StatusConflict, "COMMISSION_UNCHANGED", "this is already the current rate")
)

type rateRow struct {
	ID        uuid.UUID `gorm:"type:uuid;primaryKey"`
	Kind      string
	Percent   float64
	Reason    string
	CreatedBy *uuid.UUID `gorm:"type:uuid"`
	CreatedAt time.Time
	Signature string
}

func (rateRow) TableName() string { return "commission_rates" }

type Service struct {
	db  *gorm.DB
	key []byte
	ops shared.OpsLog

	mu    sync.Mutex
	cache map[string]cached
}

type cached struct {
	rate shared.CommissionRate
	at   time.Time
}

var _ shared.CommissionRates = (*Service)(nil)

// DeriveKey: the rate-signing key, separated from every other key derived from DATA_ENCRYPTION_KEY.
func DeriveKey(master []byte) []byte {
	m := hmac.New(sha256.New, master)
	m.Write([]byte("cholobangladesh/commission-rates/v1"))
	return m.Sum(nil)
}

func NewService(db *gorm.DB, key []byte, ops shared.OpsLog) *Service {
	if ops == nil {
		ops = shared.NopOps{}
	}
	return &Service{db: db, key: key, ops: ops, cache: map[string]cached{}}
}

func pct(p float64) string { return strconv.FormatFloat(math.Round(p*100)/100, 'f', 2, 64) }

func (s *Service) sign(r *rateRow) string {
	by := ""
	if r.CreatedBy != nil {
		by = r.CreatedBy.String()
	}
	return secure.HMACHex(s.key, "commission_rate", r.ID.String(), r.Kind, pct(r.Percent), r.CreatedAt.UTC().Format(time.RFC3339Nano), by)
}

func (s *Service) valid(r *rateRow) bool { return secure.Equal(r.Signature, s.sign(r)) }

func validKind(k string) bool { return k == shared.CommissionGuide || k == shared.CommissionHotel }

// EnsureDefaults writes the signed platform defaults (guide 20%, hotel 10%) on first start.
func (s *Service) EnsureDefaults(ctx context.Context) error {
	for kind, p := range map[string]float64{shared.CommissionGuide: shared.DefaultGuideCommission, shared.CommissionHotel: shared.DefaultHotelCommission} {
		var n int64
		if err := s.db.WithContext(ctx).Model(&rateRow{}).Where("kind = ?", kind).Count(&n).Error; err != nil {
			return err
		}
		if n > 0 {
			continue
		}
		if _, err := s.insert(ctx, kind, p, "Platform default", nil); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) insert(ctx context.Context, kind string, p float64, reason string, by *uuid.UUID) (*rateRow, error) {
	r := &rateRow{ID: uuid.Must(uuid.NewV7()), Kind: kind, Percent: math.Round(p*100) / 100, Reason: reason, CreatedBy: by,
		CreatedAt: time.Now().UTC().Truncate(time.Microsecond)} // Postgres keeps µs: sign what is stored
	r.Signature = s.sign(r)
	return r, s.db.WithContext(ctx).Create(r).Error
}

// Current returns the newest rate of a kind whose signature verifies (cached 30 s).
func (s *Service) Current(ctx context.Context, kind string) (shared.CommissionRate, error) {
	if !validKind(kind) {
		return shared.CommissionRate{}, ErrBadKind
	}
	s.mu.Lock()
	c, ok := s.cache[kind]
	s.mu.Unlock()
	if ok && time.Since(c.at) < 30*time.Second {
		return c.rate, nil
	}
	var rows []rateRow
	if err := s.db.WithContext(ctx).Where("kind = ?", kind).Order("created_at DESC").Limit(20).Find(&rows).Error; err != nil {
		return shared.CommissionRate{}, err
	}
	for i := range rows {
		if s.valid(&rows[i]) {
			r := shared.CommissionRate{ID: rows[i].ID, Percent: rows[i].Percent}
			s.mu.Lock()
			s.cache[kind] = cached{rate: r, at: time.Now()}
			s.mu.Unlock()
			return r, nil
		}
		slog.Error("SECURITY: commission rate failed its signature check — ignored", "id", rows[i].ID, "kind", kind)
	}
	return shared.CommissionRate{}, errors.New("no valid commission rate for " + kind)
}

func (s *Service) forget(kind string) {
	s.mu.Lock()
	delete(s.cache, kind)
	s.mu.Unlock()
}

// SetRate appends a new signed rate. For hotels it also moves every hotel WITHOUT its own negotiated rate.
func (s *Service) SetRate(ctx context.Context, admin uuid.UUID, kind string, req SetRateRequest) (*RatesResponse, error) {
	if !validKind(kind) {
		return nil, ErrBadKind
	}
	if req.Percent < 0 || req.Percent > 50 {
		return nil, ErrBadPercent
	}
	cur, err := s.Current(ctx, kind)
	if err == nil && math.Abs(cur.Percent-req.Percent) < 0.005 {
		return nil, ErrSame
	}
	var moved int64
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		r := &rateRow{ID: uuid.Must(uuid.NewV7()), Kind: kind, Percent: math.Round(req.Percent*100) / 100,
			Reason: strings.TrimSpace(req.Reason), CreatedBy: &admin, CreatedAt: time.Now().UTC().Truncate(time.Microsecond)}
		r.Signature = s.sign(r)
		if err := tx.Create(r).Error; err != nil {
			return err
		}
		if kind == shared.CommissionHotel {
			res := tx.Exec("UPDATE hotels SET commission_percent = ?, updated_at = now() WHERE NOT commission_custom AND deleted_at IS NULL", r.Percent)
			if res.Error != nil {
				return res.Error
			}
			moved = res.RowsAffected
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.forget(kind)
	before := 0.0
	if cur.ID != uuid.Nil {
		before = cur.Percent
	}
	s.ops.Record(ctx, shared.AdminAction{AdminID: admin, Action: "commission.changed", TargetType: "commission",
		TargetID: uuid.NewSHA1(uuid.NameSpaceOID, []byte("commission/"+kind)), TargetCode: kind, Note: req.Reason,
		Meta: map[string]any{"kind": kind, "from": before, "to": req.Percent, "hotels_moved": moved}})
	return s.Rates(ctx)
}

// ------------------------------------------------------------------ read models

func (s *Service) Rates(ctx context.Context) (*RatesResponse, error) {
	// flat on purpose: GORM Scan does not fill an embedded struct from r.*
	var rows []struct {
		ID        uuid.UUID
		Kind      string
		Percent   float64
		Reason    string
		CreatedBy *uuid.UUID
		CreatedAt time.Time
		Signature string
		ByName    *string
		ByEmail   *string
	}
	err := s.db.WithContext(ctx).Table("commission_rates r").
		Select("r.id, r.kind, r.percent, r.reason, r.created_by, r.created_at, r.signature, p.full_name AS by_name, u.email AS by_email").
		Joins("LEFT JOIN users u ON u.id = r.created_by").Joins("LEFT JOIN user_profiles p ON p.user_id = r.created_by").
		Order("r.created_at DESC").Limit(100).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	res := &RatesResponse{History: []RateResponse{}}
	for _, k := range []string{shared.CommissionGuide, shared.CommissionHotel} {
		c, err := s.Current(ctx, k)
		if err != nil {
			return nil, err
		}
		cr := CurrentRate{Kind: k, Percent: c.Percent, RateID: c.ID.String()}
		if k == shared.CommissionHotel {
			s.db.WithContext(ctx).Raw("SELECT COUNT(*) FILTER (WHERE NOT commission_custom), COUNT(*) FILTER (WHERE commission_custom) FROM hotels WHERE deleted_at IS NULL").
				Row().Scan(&cr.HotelsOnDefault, &cr.HotelsCustom)
		}
		res.Current = append(res.Current, cr)
	}
	for i := range rows {
		r := &rows[i]
		row := rateRow{ID: r.ID, Kind: r.Kind, Percent: r.Percent, Reason: r.Reason, CreatedBy: r.CreatedBy, CreatedAt: r.CreatedAt, Signature: r.Signature}
		item := RateResponse{ID: r.ID.String(), Kind: r.Kind, Percent: r.Percent, Reason: r.Reason, CreatedAt: r.CreatedAt,
			SignatureOK: s.valid(&row), ByName: r.ByName, ByEmail: r.ByEmail}
		res.History = append(res.History, item)
	}
	return res, nil
}

// Revenue: what the platform earned from commission (paid bookings) in a month and in total.
func (s *Service) Revenue(ctx context.Context, month string) (*RevenueResponse, error) {
	loc := dhaka
	from, err := time.ParseInLocation("2006-01", month, loc)
	if err != nil {
		now := time.Now().In(loc)
		from = time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, loc)
	}
	to := from.AddDate(0, 1, 0)
	res := &RevenueResponse{Month: from.Format("2006-01")}
	q := func(sql string, args ...any) (r RevenueLine) {
		s.db.WithContext(ctx).Raw(sql, args...).Row().Scan(&r.Bookings, &r.Gross, &r.Commission, &r.ProviderShare, &r.Discounts)
		return r
	}
	const guideQ = `SELECT COUNT(*), COALESCE(SUM(total_amount),0), COALESCE(SUM(commission_amount),0), COALESCE(SUM(guide_amount),0),
		COALESCE(SUM(discount_amount),0) FROM bookings WHERE payment_status = 'paid' AND settled_at IS NOT NULL`
	const hotelQ = `SELECT COUNT(*), COALESCE(SUM(total_amount),0), COALESCE(SUM(commission_amount),0), COALESCE(SUM(hotel_amount),0),
		COALESCE(SUM(discount_amount),0) FROM hotel_bookings WHERE payment_status = 'paid'`
	res.GuideMonth = q(guideQ+" AND settled_at >= ? AND settled_at < ?", from, to)
	res.GuideTotal = q(guideQ)
	res.HotelMonth = q(hotelQ+" AND paid_at >= ? AND paid_at < ?", from, to)
	res.HotelTotal = q(hotelQ)
	return res, nil
}

var dhaka = func() *time.Location {
	if l, err := time.LoadLocation("Asia/Dhaka"); err == nil {
		return l
	}
	return time.FixedZone("BST", 6*3600)
}()

// ------------------------------------------------------------------ DTOs

type SetRateRequest struct {
	Percent float64 `json:"percent" binding:"gte=0,lte=50" example:"20"`
	Reason  string  `json:"reason" binding:"required,min=5,max=300" example:"Winter campaign: lower guide fee"`
}

type CurrentRate struct {
	Kind            string  `json:"kind"`
	Percent         float64 `json:"percent"`
	RateID          string  `json:"rate_id"`
	HotelsOnDefault int64   `json:"hotels_on_default,omitempty"`
	HotelsCustom    int64   `json:"hotels_custom,omitempty"`
}

type RateResponse struct {
	ID          string    `json:"id"`
	Kind        string    `json:"kind"`
	Percent     float64   `json:"percent"`
	Reason      string    `json:"reason"`
	ByName      *string   `json:"by_name,omitempty"`
	ByEmail     *string   `json:"by_email,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	SignatureOK bool      `json:"signature_ok"`
}

type RatesResponse struct {
	Current []CurrentRate  `json:"current"`
	History []RateResponse `json:"history"`
}

type RevenueLine struct {
	Bookings      int64 `json:"bookings"`
	Gross         int64 `json:"gross"`          // what travellers paid
	Commission    int64 `json:"commission"`     // platform revenue (after platform-funded coupons)
	ProviderShare int64 `json:"provider_share"` // guides' / hotels' share
	Discounts     int64 `json:"discounts"`      // coupons funded by the platform
}

type RevenueResponse struct {
	Month      string      `json:"month"`
	GuideMonth RevenueLine `json:"guide_month"`
	GuideTotal RevenueLine `json:"guide_total"`
	HotelMonth RevenueLine `json:"hotel_month"`
	HotelTotal RevenueLine `json:"hotel_total"`
}

func (r RevenueLine) String() string {
	return fmt.Sprintf("%d bookings, ৳%d", r.Bookings, r.Commission)
}
