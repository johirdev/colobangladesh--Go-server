// Package coupon: district discount coupons for guide tours and hotel stays, funded by CholoBangladesh.
//
// Security, layer by layer (frontend checks are only for UX — every rule is enforced here):
//
//  1. Storage   — the code is never stored: only HMAC-SHA256(server key, normalised code) + a masked hint.
//  2. Input     — format check (A-Z 0-9 -, 4–32), auth (tourist), ownership of the booking.
//  3. Abuse     — per-user/IP rate limit on the route + a wrong-code counter (5 misses → 15 min block).
//  4. Rules     — status, start/end window (server clock), district, booking kind, minimum amount,
//     total + per-traveller usage limits, all under a row lock on the coupon (no over-use races).
//  5. Price     — the discount is computed and written onto the booking by the server; the browser never
//     sends an amount. Hotels keep their share, the integrity hash is re-signed.
//  6. Payment   — Recheck() runs again right before payment; an expired / paused coupon is removed and the
//     traveller sees "coupon time expired" before paying the full price.
//  7. Audit     — every coupon change is in the staff activity log with the admin's name.
package coupon

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"regexp"
	"strings"
	"time"

	"cholobangladesh-server/internal/shared"
	"cholobangladesh-server/pkg/response"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ------------------------------------------------------------------ rows

type couponRow struct {
	ID            uuid.UUID `gorm:"type:uuid;primaryKey"`
	CodeHash      string
	CodeHint      string
	Title         string
	Description   *string
	DistrictID    int64
	AppliesTo     string
	DiscountType  string
	DiscountValue int
	MaxDiscount   *int
	MinAmount     int
	StartsAt      time.Time
	EndsAt        time.Time
	UsageLimit    *int
	PerUserLimit  int
	Status        string
	CreatedBy     uuid.UUID  `gorm:"type:uuid"`
	UpdatedBy     *uuid.UUID `gorm:"type:uuid"`
	CreatedAt     time.Time
	UpdatedAt     time.Time
	DeletedAt     gorm.DeletedAt
}

func (couponRow) TableName() string { return "coupons" }

type redemptionRow struct {
	ID            uuid.UUID `gorm:"type:uuid;primaryKey"`
	CouponID      uuid.UUID `gorm:"type:uuid"`
	UserID        uuid.UUID `gorm:"type:uuid"`
	BookingKind   string
	BookingID     uuid.UUID `gorm:"type:uuid"`
	BookingCode   string
	BaseAmount    int
	Discount      int
	Status        string
	RemovedReason *string
	ClientIP      *string
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

func (redemptionRow) TableName() string { return "coupon_redemptions" }

// ------------------------------------------------------------------ service

type Service struct {
	db      *gorm.DB
	rdb     *redis.Client
	key     []byte
	targets map[string]shared.CouponTargets
	ops     shared.OpsLog
	now     func() time.Time
}

var _ shared.CouponRechecker = (*Service)(nil)

// NewService: the HMAC key is derived from DATA_ENCRYPTION_KEY with its own label (domain separation).
func NewService(db *gorm.DB, rdb *redis.Client, masterKey []byte, targets map[string]shared.CouponTargets, ops shared.OpsLog) *Service {
	m := hmac.New(sha256.New, masterKey)
	m.Write([]byte("cholobangladesh/coupon-code/v1"))
	if ops == nil {
		ops = shared.NopOps{}
	}
	return &Service{db: db, rdb: rdb, key: m.Sum(nil), targets: targets, ops: ops, now: func() time.Time { return time.Now().UTC() }}
}

var codeRE = regexp.MustCompile(`^[A-Z0-9-]{4,32}$`)

// normalize: " cox-summer25 " → "COX-SUMMER25"
func normalize(code string) (string, bool) {
	c := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(code), " ", ""))
	return c, codeRE.MatchString(c)
}

func (s *Service) hash(code string) string {
	m := hmac.New(sha256.New, s.key)
	m.Write([]byte(code))
	return hex.EncodeToString(m.Sum(nil))
}

func hint(code string) string {
	if len(code) <= 5 {
		return code[:1] + "•••"
	}
	return code[:3] + "•••" + code[len(code)-2:]
}

const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789" // no 0/O, 1/I

func generate(prefix string) string {
	b := make([]byte, 8)
	for i := range b {
		n, _ := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		b[i] = alphabet[n.Int64()]
	}
	return prefix + "-" + string(b)
}

// ================================================================== traveller: apply / remove

const (
	failLimit  = 5
	failWindow = 15 * time.Minute
)

func failKey(user uuid.UUID) string { return "coupon:fail:" + user.String() }

func (s *Service) tooManyFailures(ctx context.Context, user uuid.UUID) bool {
	if s.rdb == nil {
		return false
	}
	n, _ := s.rdb.Get(ctx, failKey(user)).Int()
	return n >= failLimit
}

func (s *Service) fail(ctx context.Context, user uuid.UUID) {
	if s.rdb == nil {
		return
	}
	k := failKey(user)
	if n, err := s.rdb.Incr(ctx, k).Result(); err == nil && n == 1 {
		s.rdb.Expire(ctx, k, failWindow)
	}
}

// Apply validates a code for one of the traveller's bookings and writes the discount onto it.
func (s *Service) Apply(ctx context.Context, user uuid.UUID, req ApplyRequest, ip string) (*Quote, error) {
	if s.tooManyFailures(ctx, user) {
		return nil, ErrAttempts
	}
	code, ok := normalize(req.Code)
	if !ok {
		s.fail(ctx, user)
		return nil, ErrInvalid
	}
	t, err := s.target(ctx, req.Kind, req.BookingID, user)
	if err != nil {
		return nil, err
	}
	if !t.Open {
		return nil, ErrClosed
	}
	var c couponRow
	if err := s.db.WithContext(ctx).Where("code_hash = ?", s.hash(code)).Take(&c).Error; err != nil {
		s.fail(ctx, user)
		return nil, ErrInvalid
	}

	var discount int
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", c.ID).Take(&c).Error; err != nil {
			return ErrInvalid
		}
		d, err := s.check(tx, &c, t, user)
		if err != nil {
			return err
		}
		discount = d
		// one coupon per booking: a previous one is replaced
		if err := tx.Model(&redemptionRow{}).Where("booking_kind = ? AND booking_id = ? AND status = 'applied'", t.Kind, t.BookingID).
			Updates(map[string]any{"status": "removed", "removed_reason": "replaced by another coupon", "updated_at": s.now()}).Error; err != nil {
			return err
		}
		now := s.now()
		return tx.Create(&redemptionRow{ID: uuid.Must(uuid.NewV7()), CouponID: c.ID, UserID: user, BookingKind: t.Kind,
			BookingID: t.BookingID, BookingCode: t.Code, BaseAmount: t.BaseAmount, Discount: d, Status: "applied",
			ClientIP: &ip, CreatedAt: now, UpdatedAt: now}).Error
	})
	if err != nil {
		return nil, err
	}
	if err := s.targets[t.Kind].SetDiscount(ctx, t.BookingID, &shared.AppliedDiscount{CouponID: c.ID, Hint: c.CodeHint, Amount: discount}); err != nil {
		s.release(ctx, t.Kind, t.BookingID, "could not update the booking price")
		return nil, err
	}
	if s.rdb != nil {
		s.rdb.Del(ctx, failKey(user))
	}
	return &Quote{Title: c.Title, Hint: c.CodeHint, DistrictName: s.districtName(ctx, c.DistrictID), BaseAmount: t.BaseAmount,
		Discount: discount, TotalAmount: t.BaseAmount - discount, EndsAt: c.EndsAt}, nil
}

// Remove takes the coupon off the traveller's (unpaid) booking and restores the price.
func (s *Service) Remove(ctx context.Context, user uuid.UUID, req RemoveRequest) error {
	t, err := s.target(ctx, req.Kind, req.BookingID, user)
	if err != nil {
		return err
	}
	if !t.Open {
		return ErrClosed
	}
	s.release(ctx, t.Kind, t.BookingID, "removed by the traveller")
	return s.targets[t.Kind].SetDiscount(ctx, t.BookingID, nil)
}

// Recheck (called by booking / hotel right before payment).
func (s *Service) Recheck(ctx context.Context, kind string, bookingID uuid.UUID) error {
	var r redemptionRow
	err := s.db.WithContext(ctx).Where("booking_kind = ? AND booking_id = ? AND status = 'applied'", kind, bookingID).Take(&r).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	tg := s.targets[kind]
	if tg == nil {
		return nil
	}
	t, err := tg.CouponTarget(ctx, bookingID)
	if err != nil {
		return err
	}
	if !t.Open {
		return nil // paid / closed meanwhile: nothing to re-price
	}
	var discount int
	var reason error
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var c couponRow
		if err := tx.Unscoped().Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", r.CouponID).Take(&c).Error; err != nil {
			reason = ErrInvalid
			return nil
		}
		if c.DeletedAt.Valid {
			reason = ErrPaused
			return nil
		}
		d, err := s.check(tx, &c, t, r.UserID)
		if err != nil {
			reason = err
			return nil
		}
		discount = d
		return nil
	})
	if err != nil {
		return err
	}
	if reason != nil {
		s.release(ctx, kind, bookingID, reasonText(reason))
		if err := tg.SetDiscount(ctx, bookingID, nil); err != nil {
			return err
		}
		return reason // e.g. COUPON_EXPIRED → "coupon time expired", price restored
	}
	if discount != r.Discount {
		s.db.WithContext(ctx).Model(&redemptionRow{}).Where("id = ?", r.ID).Updates(map[string]any{"discount": discount, "updated_at": s.now()})
	}
	var c couponRow
	s.db.WithContext(ctx).Unscoped().Select("id, code_hint").Where("id = ?", r.CouponID).Take(&c)
	return tg.SetDiscount(ctx, bookingID, &shared.AppliedDiscount{CouponID: r.CouponID, Hint: c.CodeHint, Amount: discount})
}

// check applies every rule and returns the discount in Taka. Runs inside the coupon row lock.
func (s *Service) check(tx *gorm.DB, c *couponRow, t *shared.DiscountTarget, user uuid.UUID) (int, error) {
	now := s.now()
	switch {
	case c.Status != "active":
		return 0, ErrPaused
	case now.Before(c.StartsAt):
		return 0, ErrNotStarted.WithMessage("this coupon starts on " + c.StartsAt.In(dhaka).Format("2 Jan 2006, 3:04 PM"))
	case !now.Before(c.EndsAt):
		return 0, ErrExpired
	case c.AppliesTo != "both" && c.AppliesTo != t.Kind:
		if c.AppliesTo == shared.CouponHotel {
			return 0, ErrWrongKind.WithMessage("this coupon works only for hotel stays")
		}
		return 0, ErrWrongKind.WithMessage("this coupon works only for guided tours")
	case c.DistrictID != t.DistrictID:
		return 0, ErrWrongDistrict.WithMessage("this coupon works only for bookings in " + s.districtNameTx(tx, c.DistrictID))
	case t.BaseAmount < c.MinAmount:
		return 0, ErrMinAmount.WithMessage(fmt.Sprintf("this coupon needs a booking of at least ৳%d", c.MinAmount))
	}
	if c.UsageLimit != nil {
		n, err := s.usage(tx, c.ID, t.BookingID, nil)
		if err != nil {
			return 0, err
		}
		if n >= int64(*c.UsageLimit) {
			return 0, ErrLimit
		}
	}
	n, err := s.usage(tx, c.ID, t.BookingID, &user)
	if err != nil {
		return 0, err
	}
	if n >= int64(c.PerUserLimit) {
		return 0, ErrUserLimit
	}
	d := c.DiscountValue
	if c.DiscountType == "percent" {
		d = t.BaseAmount * c.DiscountValue / 100
		if c.MaxDiscount != nil && d > *c.MaxDiscount {
			d = *c.MaxDiscount
		}
	}
	if d >= t.BaseAmount { // the traveller always pays at least ৳1 (payment gateway minimum)
		d = t.BaseAmount - 1
	}
	if d <= 0 {
		return 0, ErrMinAmount.WithMessage("this booking is too small for this coupon")
	}
	return d, nil
}

// usage counts live uses: applied on a booking that is paid, or still open and unpaid (excluding this one).
func (s *Service) usage(tx *gorm.DB, couponID, except uuid.UUID, user *uuid.UUID) (int64, error) {
	q := `SELECT COUNT(*) FROM coupon_redemptions r
		LEFT JOIN bookings b ON r.booking_kind = 'guide' AND b.id = r.booking_id
		LEFT JOIN hotel_bookings h ON r.booking_kind = 'hotel' AND h.id = r.booking_id
		WHERE r.coupon_id = ? AND r.status = 'applied' AND r.booking_id <> ?
		  AND ((r.booking_kind = 'guide' AND (b.payment_status IN ('paid', 'submitted') OR (b.payment_status = 'unpaid' AND b.status IN ('pending', 'accepted'))))
		    OR (r.booking_kind = 'hotel' AND (h.payment_status = 'paid' OR (h.payment_status = 'unpaid' AND h.status IN ('requested', 'pending_payment')))))`
	args := []any{couponID, except}
	if user != nil {
		q += " AND r.user_id = ?"
		args = append(args, *user)
	}
	var n int64
	err := tx.Raw(q, args...).Scan(&n).Error
	return n, err
}

func (s *Service) release(ctx context.Context, kind string, bookingID uuid.UUID, reason string) {
	err := s.db.WithContext(context.WithoutCancel(ctx)).Model(&redemptionRow{}).
		Where("booking_kind = ? AND booking_id = ? AND status = 'applied'", kind, bookingID).
		Updates(map[string]any{"status": "removed", "removed_reason": reason, "updated_at": s.now()}).Error
	if err != nil {
		slog.Error("coupon: release", "booking", bookingID, "err", err)
	}
}

func (s *Service) target(ctx context.Context, kind, bookingID string, user uuid.UUID) (*shared.DiscountTarget, error) {
	tg := s.targets[kind]
	id, err := uuid.Parse(bookingID)
	if tg == nil || err != nil {
		return nil, ErrBooking
	}
	t, err := tg.CouponTarget(ctx, id)
	if err != nil || t.UserID != user { // someone else's booking looks exactly like a missing one
		return nil, ErrBooking
	}
	return t, nil
}

func reasonText(err error) string {
	msg := err.Error()
	if len(msg) > 120 {
		msg = msg[:120]
	}
	return msg
}

var dhaka = func() *time.Location {
	if l, err := time.LoadLocation("Asia/Dhaka"); err == nil {
		return l
	}
	return time.FixedZone("BST", 6*3600)
}()

func (s *Service) districtName(ctx context.Context, id int64) string {
	return s.districtNameTx(s.db.WithContext(ctx), id)
}

func (s *Service) districtNameTx(tx *gorm.DB, id int64) string {
	var name string
	tx.Raw("SELECT name FROM districts WHERE id = ?", id).Scan(&name)
	if name == "" {
		return "its district"
	}
	return name
}

// ================================================================== admin

func (s *Service) Create(ctx context.Context, admin uuid.UUID, req CouponRequest) (*CreatedResponse, error) {
	if err := validRules(req.DiscountType, req.DiscountValue, req.StartsAt, req.EndsAt); err != nil {
		return nil, err
	}
	district := s.districtName(ctx, req.DistrictID)
	if district == "its district" {
		return nil, ErrBadDistrict
	}
	code := req.Code
	if code == "" {
		code = generate(prefixFor(district))
	}
	code, ok := normalize(code)
	if !ok {
		return nil, ErrInvalid.WithMessage("codes use letters, digits and dashes (4–32)")
	}
	per := req.PerUserLimit
	if per == 0 {
		per = 1
	}
	now := s.now()
	row := couponRow{ID: uuid.Must(uuid.NewV7()), CodeHash: s.hash(code), CodeHint: hint(code), Title: strings.TrimSpace(req.Title),
		Description: trimPtr(req.Description), DistrictID: req.DistrictID, AppliesTo: req.AppliesTo, DiscountType: req.DiscountType,
		DiscountValue: req.DiscountValue, MaxDiscount: req.MaxDiscount, MinAmount: req.MinAmount, StartsAt: req.StartsAt.UTC(),
		EndsAt: req.EndsAt.UTC(), UsageLimit: req.UsageLimit, PerUserLimit: per, Status: "active", CreatedBy: admin, CreatedAt: now, UpdatedAt: now}
	if err := s.db.WithContext(ctx).Create(&row).Error; err != nil {
		if strings.Contains(err.Error(), "code_hash") {
			return nil, ErrCodeTaken
		}
		return nil, err
	}
	s.record(ctx, admin, &row, "coupon.created", "", map[string]any{"district": district, "value": row.DiscountValue, "type": row.DiscountType})
	c, err := s.Get(ctx, row.ID)
	if err != nil {
		return nil, err
	}
	return &CreatedResponse{Coupon: *c, Code: code}, nil
}

func (s *Service) Update(ctx context.Context, admin, id uuid.UUID, req UpdateRequest) (*CouponResponse, error) {
	var c couponRow
	if err := s.db.WithContext(ctx).Where("id = ?", id).Take(&c).Error; err != nil {
		return nil, ErrNotFound
	}
	f := map[string]any{"updated_by": admin, "updated_at": s.now()}
	if req.Title != nil {
		f["title"] = strings.TrimSpace(*req.Title)
	}
	if req.Description != nil {
		f["description"] = trimPtr(*req.Description)
	}
	typ, val, start, end := c.DiscountType, c.DiscountValue, c.StartsAt, c.EndsAt
	if req.DiscountType != nil {
		typ, f["discount_type"] = *req.DiscountType, *req.DiscountType
	}
	if req.DiscountValue != nil {
		val, f["discount_value"] = *req.DiscountValue, *req.DiscountValue
	}
	if req.StartsAt != nil {
		start, f["starts_at"] = req.StartsAt.UTC(), req.StartsAt.UTC()
	}
	if req.EndsAt != nil {
		end, f["ends_at"] = req.EndsAt.UTC(), req.EndsAt.UTC()
	}
	if err := validRules(typ, val, start, end); err != nil {
		return nil, err
	}
	if req.MaxDiscount != nil {
		f["max_discount"] = zeroNil(*req.MaxDiscount)
	}
	if req.MinAmount != nil {
		f["min_amount"] = *req.MinAmount
	}
	if req.UsageLimit != nil {
		f["usage_limit"] = zeroNil(*req.UsageLimit)
	}
	if req.PerUserLimit != nil {
		f["per_user_limit"] = *req.PerUserLimit
	}
	event := "coupon.updated"
	if req.Status != nil && *req.Status != c.Status {
		f["status"] = *req.Status
		event = map[string]string{"paused": "coupon.paused", "active": "coupon.resumed"}[*req.Status]
	}
	if err := s.db.WithContext(ctx).Model(&couponRow{}).Where("id = ?", id).Updates(f).Error; err != nil {
		return nil, err
	}
	s.record(ctx, admin, &c, event, "", nil)
	return s.Get(ctx, id)
}

// Rotate gives the coupon a new code (the old one stops working at once). The new code is shown once.
func (s *Service) Rotate(ctx context.Context, admin, id uuid.UUID, code string) (*CreatedResponse, error) {
	var c couponRow
	if err := s.db.WithContext(ctx).Where("id = ?", id).Take(&c).Error; err != nil {
		return nil, ErrNotFound
	}
	if code == "" {
		code = generate(prefixFor(s.districtName(ctx, c.DistrictID)))
	}
	code, ok := normalize(code)
	if !ok {
		return nil, ErrInvalid.WithMessage("codes use letters, digits and dashes (4–32)")
	}
	err := s.db.WithContext(ctx).Model(&couponRow{}).Where("id = ?", id).
		Updates(map[string]any{"code_hash": s.hash(code), "code_hint": hint(code), "updated_by": admin, "updated_at": s.now()}).Error
	if err != nil {
		if strings.Contains(err.Error(), "code_hash") {
			return nil, ErrCodeTaken
		}
		return nil, err
	}
	s.record(ctx, admin, &c, "coupon.code_rotated", "", nil)
	r, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	return &CreatedResponse{Coupon: *r, Code: code}, nil
}

// Delete hides the coupon; unpaid bookings using it lose the discount at their payment re-check.
func (s *Service) Delete(ctx context.Context, admin, id uuid.UUID) error {
	var c couponRow
	if err := s.db.WithContext(ctx).Where("id = ?", id).Take(&c).Error; err != nil {
		return ErrNotFound
	}
	if err := s.db.WithContext(ctx).Delete(&couponRow{}, "id = ?", id).Error; err != nil {
		return err
	}
	s.record(ctx, admin, &c, "coupon.deleted", "", nil)
	return nil
}

func (s *Service) Get(ctx context.Context, id uuid.UUID) (*CouponResponse, error) {
	rows, err := s.listRows(ctx, s.db.WithContext(ctx).Where("c.id = ?", id))
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, ErrNotFound
	}
	return &rows[0], nil
}

func (s *Service) List(ctx context.Context, q ListQuery) (response.Page[CouponResponse], error) {
	page, limit := max(q.Page, 1), q.Limit
	if limit < 1 || limit > 100 {
		limit = 25
	}
	db := s.db.WithContext(ctx)
	if q.DistrictID > 0 {
		db = db.Where("c.district_id = ?", q.DistrictID)
	}
	switch q.State {
	case "paused":
		db = db.Where("c.status = 'paused'")
	case "scheduled":
		db = db.Where("c.status = 'active' AND c.starts_at > now()")
	case "expired":
		db = db.Where("c.ends_at <= now()")
	case "live":
		db = db.Where("c.status = 'active' AND c.starts_at <= now() AND c.ends_at > now()")
	}
	if t := strings.TrimSpace(q.Q); t != "" {
		like := "%" + strings.ReplaceAll(strings.ReplaceAll(t, "%", `\%`), "_", `\_`) + "%"
		db = db.Where("(c.title ILIKE ? OR c.code_hint ILIKE ?)", like, like)
	}
	var total int64
	if err := db.Session(&gorm.Session{}).Table("coupons c").Where("c.deleted_at IS NULL").Count(&total).Error; err != nil {
		return response.Page[CouponResponse]{}, err
	}
	rows, err := s.listRows(ctx, db.Session(&gorm.Session{}).Order("c.created_at DESC").Offset((page-1)*limit).Limit(limit))
	if err != nil {
		return response.Page[CouponResponse]{}, err
	}
	return response.NewPage(rows, page, limit, total), nil
}

// listRow is flat on purpose: GORM Scan does not fill a nested struct from c.*
type listRow struct {
	ID            uuid.UUID
	CodeHint      string
	Title         string
	Description   *string
	DistrictID    int64
	AppliesTo     string
	DiscountType  string
	DiscountValue int
	MaxDiscount   *int
	MinAmount     int
	StartsAt      time.Time
	EndsAt        time.Time
	UsageLimit    *int
	PerUserLimit  int
	Status        string
	CreatedAt     time.Time
	UpdatedAt     time.Time
	DistrictName  string
	CreatorName   *string
	Used          int64
	Pending       int64
	DiscountGiven int64
}

const statsCols = `c.id, c.code_hint, c.title, c.description, c.district_id, c.applies_to, c.discount_type, c.discount_value,
	c.max_discount, c.min_amount, c.starts_at, c.ends_at, c.usage_limit, c.per_user_limit, c.status, c.created_at, c.updated_at, d.name AS district_name, p.full_name AS creator_name,
	(SELECT COUNT(*) FROM coupon_redemptions r LEFT JOIN bookings b ON r.booking_kind = 'guide' AND b.id = r.booking_id
	   LEFT JOIN hotel_bookings h ON r.booking_kind = 'hotel' AND h.id = r.booking_id
	   WHERE r.coupon_id = c.id AND r.status = 'applied' AND COALESCE(b.payment_status, h.payment_status) = 'paid') AS used,
	(SELECT COUNT(*) FROM coupon_redemptions r LEFT JOIN bookings b ON r.booking_kind = 'guide' AND b.id = r.booking_id
	   LEFT JOIN hotel_bookings h ON r.booking_kind = 'hotel' AND h.id = r.booking_id
	   WHERE r.coupon_id = c.id AND r.status = 'applied' AND COALESCE(b.payment_status, h.payment_status) IN ('unpaid', 'submitted')) AS pending,
	(SELECT COALESCE(SUM(r.discount), 0) FROM coupon_redemptions r LEFT JOIN bookings b ON r.booking_kind = 'guide' AND b.id = r.booking_id
	   LEFT JOIN hotel_bookings h ON r.booking_kind = 'hotel' AND h.id = r.booking_id
	   WHERE r.coupon_id = c.id AND r.status = 'applied' AND COALESCE(b.payment_status, h.payment_status) = 'paid') AS discount_given`

func (s *Service) listRows(ctx context.Context, db *gorm.DB) ([]CouponResponse, error) {
	var rows []listRow
	err := db.Table("coupons c").Select(statsCols).
		Joins("JOIN districts d ON d.id = c.district_id").
		Joins("LEFT JOIN user_profiles p ON p.user_id = c.created_by").
		Where("c.deleted_at IS NULL").Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	now := s.now()
	out := make([]CouponResponse, 0, len(rows))
	for _, r := range rows {
		state := "live"
		switch {
		case r.Status == "paused":
			state = "paused"
		case !now.Before(r.EndsAt):
			state = "expired"
		case now.Before(r.StartsAt):
			state = "scheduled"
		}
		cr := CouponResponse{ID: r.ID.String(), Hint: r.CodeHint, Title: r.Title, Description: r.Description, DistrictID: r.DistrictID,
			DistrictName: r.DistrictName, AppliesTo: r.AppliesTo, DiscountType: r.DiscountType, DiscountValue: r.DiscountValue,
			MaxDiscount: r.MaxDiscount, MinAmount: r.MinAmount, StartsAt: r.StartsAt, EndsAt: r.EndsAt, UsageLimit: r.UsageLimit,
			PerUserLimit: r.PerUserLimit, Status: r.Status, State: state, Used: r.Used, Pending: r.Pending,
			DiscountGiven: r.DiscountGiven, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
		if r.CreatorName != nil {
			cr.CreatedBy = *r.CreatorName
		}
		out = append(out, cr)
	}
	return out, nil
}

// Redemptions: every booking that used (or tried) this coupon.
func (s *Service) Redemptions(ctx context.Context, id uuid.UUID, page int) (response.Page[RedemptionResponse], error) {
	page = max(page, 1)
	const limit = 30
	var total int64
	if err := s.db.WithContext(ctx).Model(&redemptionRow{}).Where("coupon_id = ?", id).Count(&total).Error; err != nil {
		return response.Page[RedemptionResponse]{}, err
	}
	var rows []struct {
		redemptionRow
		UserName      *string
		PaymentStatus *string
		BookingStatus *string
	}
	err := s.db.WithContext(ctx).Table("coupon_redemptions r").
		Select(`r.*, p.full_name AS user_name, COALESCE(b.payment_status, h.payment_status) AS payment_status,
			COALESCE(b.status, h.status) AS booking_status`).
		Joins("LEFT JOIN user_profiles p ON p.user_id = r.user_id").
		Joins("LEFT JOIN bookings b ON r.booking_kind = 'guide' AND b.id = r.booking_id").
		Joins("LEFT JOIN hotel_bookings h ON r.booking_kind = 'hotel' AND h.id = r.booking_id").
		Where("r.coupon_id = ?", id).Order("r.created_at DESC").Offset((page - 1) * limit).Limit(limit).Scan(&rows).Error
	if err != nil {
		return response.Page[RedemptionResponse]{}, err
	}
	out := make([]RedemptionResponse, 0, len(rows))
	for _, r := range rows {
		out = append(out, RedemptionResponse{ID: r.ID.String(), Kind: r.BookingKind, BookingID: r.BookingID.String(),
			BookingCode: r.BookingCode, UserID: r.UserID.String(), UserName: deref(r.UserName), BaseAmount: r.BaseAmount,
			Discount: r.Discount, Status: r.Status, Payment: deref(r.PaymentStatus), BookingStatus: deref(r.BookingStatus),
			RemovedReason: r.RemovedReason, CreatedAt: r.CreatedAt})
	}
	return response.NewPage(out, page, limit, total), nil
}

// ------------------------------------------------------------------ helpers

func validRules(typ string, val int, start, end time.Time) error {
	if !end.After(start) {
		return ErrBadWindow
	}
	if typ == "percent" && (val < 1 || val > 90) {
		return ErrBadValue
	}
	return nil
}

func (s *Service) record(ctx context.Context, admin uuid.UUID, c *couponRow, action, note string, meta map[string]any) {
	if meta == nil {
		meta = map[string]any{}
	}
	meta["title"] = c.Title
	s.ops.Record(ctx, shared.AdminAction{AdminID: admin, Action: action, TargetType: "coupon", TargetID: c.ID,
		TargetCode: c.CodeHint, Note: note, Meta: meta})
}

// prefixFor: "Cox's Bazar" → "COX"
func prefixFor(district string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(district) {
		if r >= 'A' && r <= 'Z' {
			b.WriteRune(r)
		}
		if b.Len() == 3 {
			break
		}
	}
	if b.Len() < 3 {
		return "CBD"
	}
	return b.String()
}

func trimPtr(s string) *string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	return &s
}

func zeroNil(v int) *int {
	if v == 0 {
		return nil
	}
	return &v
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
