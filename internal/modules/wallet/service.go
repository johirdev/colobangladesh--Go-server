// Package wallet: guide earnings held in escrow until the tour, a hash-chained wallet ledger, payout accounts
// and withdrawals that master admins pay out manually (bKash / Nagad / Rocket / bank) — Fiverr-style.
//
//	payment confirmed ─▶ earning 'pending' (escrow) ─▶ tour ends ─▶ master admin releases ─▶ wallet +amount
//	guide withdraws (password) ─▶ wallet −amount (held) ─▶ master admin pays + transaction id ─▶ 'paid'
//	                                                     └─▶ rejected / cancelled ─▶ wallet +amount (returned)
//
// Every money row is HMAC-signed; the ledger is append-only and each entry signs the previous one (a chain),
// so a changed, deleted or inserted row is detected. All balance changes happen in ONE place (post) under a
// row lock on the guide's wallet.
package wallet

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"log/slog"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"

	userdomain "cholobangladesh-server/internal/modules/user/domain"
	"cholobangladesh-server/internal/shared"
	"cholobangladesh-server/pkg/phone"
	"cholobangladesh-server/pkg/secure"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Accounts is the user module's re-authentication.
type Accounts interface {
	ConfirmPassword(ctx context.Context, userID uuid.UUID, password string, meta userdomain.RequestMeta) error
}

// SplitVerifier checks a booking's signed commission split (booking module).
type SplitVerifier func(id uuid.UUID, total, commission, guide int, pct float64, rate *uuid.UUID, settledAt time.Time, hash string) bool

type Service struct {
	db       *gorm.DB
	cipher   *secure.Cipher
	key      []byte // signs earnings, ledger entries, withdrawals
	acctKey  []byte // HMAC of account numbers (duplicate detection)
	split    SplitVerifier
	accounts Accounts
	notify   shared.Notifier
	ops      shared.OpsLog
	now      func() time.Time
}

func derive(master []byte, label string) []byte {
	m := hmac.New(sha256.New, master)
	m.Write([]byte(label))
	return m.Sum(nil)
}

func NewService(db *gorm.DB, master []byte, split SplitVerifier, acc Accounts, n shared.Notifier, ops shared.OpsLog) (*Service, error) {
	c, err := secure.NewCipher(master)
	if err != nil {
		return nil, err
	}
	if n == nil {
		n = shared.NopNotifier{}
	}
	if ops == nil {
		ops = shared.NopOps{}
	}
	return &Service{db: db, cipher: c, key: derive(master, "cholobangladesh/guide-wallet/v1"),
		acctKey: derive(master, "cholobangladesh/payout-account-hash/v1"), split: split, accounts: acc, notify: n, ops: ops,
		now: func() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }}, nil
}

var dhaka = func() *time.Location {
	if l, err := time.LoadLocation("Asia/Dhaka"); err == nil {
		return l
	}
	return time.FixedZone("BST", 6*3600)
}()

func today() string { return time.Now().In(dhaka).Format(time.DateOnly) }

func ts(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }
func itoa(n int) string     { return strconv.Itoa(n) }

// ================================================================== rows

type earningRow struct {
	ID                uuid.UUID `gorm:"type:uuid;primaryKey"`
	BookingID         uuid.UUID `gorm:"type:uuid"`
	GuideID           uuid.UUID `gorm:"type:uuid"`
	BookingCode       string
	Gross             int
	Commission        int
	CommissionPercent float64
	Amount            int
	TourEnd           time.Time `gorm:"type:date"`
	Status            string
	DecidedBy         *uuid.UUID `gorm:"type:uuid"`
	DecidedAt         *time.Time
	DecisionNote      *string
	CreatedAt         time.Time
	Signature         string
}

func (earningRow) TableName() string { return "guide_earnings" }

func (s *Service) earningSig(e *earningRow) string {
	dec := ""
	if e.DecidedAt != nil {
		dec = ts(*e.DecidedAt)
	}
	return secure.HMACHex(s.key, "earning", e.ID.String(), e.BookingID.String(), e.GuideID.String(), itoa(e.Gross),
		itoa(e.Commission), itoa(e.Amount), e.Status, dec)
}

type walletRow struct {
	GuideID   uuid.UUID `gorm:"type:uuid;primaryKey"`
	Balance   int
	HeadSig   string
	Entries   int
	UpdatedAt time.Time
}

func (walletRow) TableName() string { return "guide_wallets" }

type ledgerRow struct {
	ID           uuid.UUID `gorm:"type:uuid;primaryKey"`
	GuideID      uuid.UUID `gorm:"type:uuid"`
	Seq          int
	Kind         string
	Amount       int
	BalanceAfter int
	RefType      string
	RefID        uuid.UUID  `gorm:"type:uuid"`
	ActorID      *uuid.UUID `gorm:"type:uuid"`
	Note         *string
	CreatedAt    time.Time
	PrevSig      string
	Signature    string
}

func (ledgerRow) TableName() string { return "wallet_ledger" }

func (s *Service) ledgerSig(l *ledgerRow) string {
	return secure.HMACHex(s.key, "ledger", l.ID.String(), l.GuideID.String(), itoa(l.Seq), l.Kind, itoa(l.Amount),
		itoa(l.BalanceAfter), l.RefType, l.RefID.String(), ts(l.CreatedAt), l.PrevSig)
}

type withdrawalRow struct {
	ID            uuid.UUID `gorm:"type:uuid;primaryKey"`
	Code          string
	GuideID       uuid.UUID `gorm:"type:uuid"`
	Amount        int
	Status        string
	Method        string
	AccountName   string
	AccountEnc    string
	AccountLast4  string
	BankName      *string
	Branch        *string
	RoutingNumber *string
	TransactionID *string
	AdminNote     *string
	RejectReason  *string
	ReviewedBy    *uuid.UUID `gorm:"type:uuid"`
	ReviewedAt    *time.Time
	RequestedAt   time.Time
	RequestIP     *string
	Signature     string
}

func (withdrawalRow) TableName() string { return "guide_withdrawals" }

func (s *Service) withdrawalSig(w *withdrawalRow) string {
	trx := ""
	if w.TransactionID != nil {
		trx = *w.TransactionID
	}
	return secure.HMACHex(s.key, "withdrawal", w.ID.String(), w.GuideID.String(), itoa(w.Amount), w.Status, w.Method,
		w.AccountEnc, ts(w.RequestedAt), trx)
}

type accountRow struct {
	GuideID       uuid.UUID `gorm:"type:uuid;primaryKey"`
	Method        string
	AccountName   string
	AccountEnc    string
	AccountLast4  string
	AccountHash   string
	BankName      *string
	Branch        *string
	RoutingNumber *string
	CooldownUntil *time.Time
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

func (accountRow) TableName() string { return "guide_payout_accounts" }

// ================================================================== ledger (the ONLY place balances change)

// post appends one signed, chained entry and moves the balance. Must run inside a transaction.
func (s *Service) post(tx *gorm.DB, guide uuid.UUID, kind string, amount int, refType string, refID uuid.UUID, actor *uuid.UUID, note string) error {
	if err := tx.Exec("INSERT INTO guide_wallets (guide_id) VALUES (?) ON CONFLICT DO NOTHING", guide).Error; err != nil {
		return err
	}
	var w walletRow
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("guide_id = ?", guide).Take(&w).Error; err != nil {
		return err
	}
	// the cached head must match the last ledger entry, otherwise something was changed outside the app
	if w.Entries > 0 {
		var last ledgerRow
		if err := tx.Where("guide_id = ?", guide).Order("seq DESC").Take(&last).Error; err != nil {
			return err
		}
		if last.Seq != w.Entries || last.Signature != w.HeadSig || last.BalanceAfter != w.Balance || s.ledgerSig(&last) != last.Signature {
			slog.Error("SECURITY: wallet chain head mismatch", "guide", guide)
			return ErrIntegrity
		}
	} else if w.Balance != 0 {
		slog.Error("SECURITY: wallet balance without ledger entries", "guide", guide)
		return ErrIntegrity
	}
	balance := w.Balance + amount
	if balance < 0 {
		return ErrInsufficient
	}
	l := &ledgerRow{ID: uuid.Must(uuid.NewV7()), GuideID: guide, Seq: w.Entries + 1, Kind: kind, Amount: amount,
		BalanceAfter: balance, RefType: refType, RefID: refID, ActorID: actor, CreatedAt: s.now(), PrevSig: w.HeadSig}
	if note = strings.TrimSpace(note); note != "" {
		l.Note = &note
	}
	l.Signature = s.ledgerSig(l)
	if err := tx.Create(l).Error; err != nil {
		return err
	}
	return tx.Model(&walletRow{}).Where("guide_id = ?", guide).
		Updates(map[string]any{"balance": balance, "head_sig": l.Signature, "entries": l.Seq, "updated_at": s.now()}).Error
}

// VerifyChain re-computes every entry of a guide's ledger.
func (s *Service) VerifyChain(ctx context.Context, guide uuid.UUID) (bool, string) {
	var rows []ledgerRow
	s.db.WithContext(ctx).Where("guide_id = ?", guide).Order("seq").Find(&rows)
	var w walletRow
	if err := s.db.WithContext(ctx).Where("guide_id = ?", guide).Take(&w).Error; err != nil {
		if len(rows) == 0 {
			return true, ""
		}
		return false, "wallet row missing"
	}
	prev, bal := strings.Repeat("0", 64), 0
	for i := range rows {
		r := &rows[i]
		switch {
		case r.Seq != i+1:
			return false, "entry " + itoa(i+1) + " is missing"
		case r.PrevSig != prev:
			return false, "entry " + itoa(r.Seq) + " does not link to the previous one"
		case s.ledgerSig(r) != r.Signature:
			return false, "entry " + itoa(r.Seq) + " was changed"
		case bal+r.Amount != r.BalanceAfter:
			return false, "entry " + itoa(r.Seq) + " has a wrong balance"
		}
		prev, bal = r.Signature, r.BalanceAfter
	}
	if w.HeadSig != prev || w.Balance != bal || w.Entries != len(rows) {
		return false, "the wallet balance does not match its ledger"
	}
	return true, ""
}

// ================================================================== escrow: earnings from settled bookings

// Sync creates a signed 'pending' earning for every settled, paid guide booking that has none yet, and
// reverses pending earnings whose booking was refunded / cancelled. Idempotent; guide == nil → all guides.
func (s *Service) Sync(ctx context.Context, guide *uuid.UUID) error {
	var rows []struct {
		ID                uuid.UUID
		GuideID           uuid.UUID
		Code              string
		TotalAmount       int
		CommissionAmount  int
		GuideAmount       int
		CommissionPercent float64
		EndDate           time.Time
		SettledAt         time.Time
	}
	q := s.db.WithContext(ctx).Table("bookings b").
		Select("b.id, b.guide_id, b.code, b.total_amount, b.commission_amount, b.guide_amount, b.commission_percent, b.end_date, b.settled_at").
		Where("b.settled_at IS NOT NULL AND b.payment_status = 'paid' AND b.guide_amount IS NOT NULL").
		Where("NOT EXISTS (SELECT 1 FROM guide_earnings e WHERE e.booking_id = b.id)")
	if guide != nil {
		q = q.Where("b.guide_id = ?", *guide)
	}
	if err := q.Scan(&rows).Error; err != nil {
		return err
	}
	for _, b := range rows {
		e := &earningRow{ID: uuid.Must(uuid.NewV7()), BookingID: b.ID, GuideID: b.GuideID, BookingCode: b.Code, Gross: b.TotalAmount,
			Commission: b.CommissionAmount, CommissionPercent: b.CommissionPercent, Amount: b.GuideAmount, TourEnd: b.EndDate,
			Status: "pending", CreatedAt: b.SettledAt}
		e.Signature = s.earningSig(e)
		if err := s.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(e).Error; err != nil {
			return err
		}
	}
	// refunded / cancelled after payment → the escrow is reversed (nothing reaches the wallet)
	var dead []earningRow
	dq := s.db.WithContext(ctx).Table("guide_earnings e").Select("e.*").
		Joins("JOIN bookings b ON b.id = e.booking_id").
		Where("e.status = 'pending' AND (b.payment_status = 'refunded' OR b.status IN ('cancelled', 'rejected'))")
	if guide != nil {
		dq = dq.Where("e.guide_id = ?", *guide)
	}
	dq.Scan(&dead)
	for i := range dead {
		_ = s.decide(ctx, nil, dead[i].ID, "reversed", "booking refunded or cancelled", false)
	}
	return nil
}

// ================================================================== guide: payout account

var digits = regexp.MustCompile(`^\d{8,20}$`)

func (s *Service) SetAccount(ctx context.Context, guide uuid.UUID, req PayoutAccountRequest, meta userdomain.RequestMeta) (*PayoutAccountResponse, error) {
	if err := s.accounts.ConfirmPassword(ctx, guide, req.Password, meta); err != nil {
		return nil, err
	}
	number := strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(req.AccountNumber), " ", ""), "-", "")
	var bank, branch, routing *string
	if req.Method == "bank" {
		if !digits.MatchString(number) {
			return nil, ErrBadAccount.WithMessage("bank account numbers have 8–20 digits")
		}
		if strings.TrimSpace(req.BankName) == "" {
			return nil, ErrBankFields
		}
		bank, branch, routing = ptr(req.BankName), ptr(req.Branch), ptr(req.Routing)
		if routing != nil && !regexp.MustCompile(`^\d{9}$`).MatchString(*routing) {
			return nil, ErrBadAccount.WithMessage("the routing number has 9 digits")
		}
	} else {
		n, ok := phone.NormalizeBD(number)
		if !ok {
			return nil, ErrBadAccount.WithMessage("enter the Bangladeshi mobile number of your " + req.Method + " account")
		}
		number = "0" + strings.TrimPrefix(n, "+880")
	}
	enc, err := s.cipher.Encrypt(number)
	if err != nil {
		return nil, err
	}
	now := s.now()
	row := accountRow{GuideID: guide, Method: req.Method, AccountName: strings.TrimSpace(req.AccountName), AccountEnc: enc,
		AccountLast4: number[len(number)-4:], AccountHash: secure.HMACHex(s.acctKey, req.Method, number), BankName: bank,
		Branch: branch, RoutingNumber: routing, CreatedAt: now, UpdatedAt: now}
	var existing accountRow
	changed := s.db.WithContext(ctx).Where("guide_id = ?", guide).Take(&existing).Error == nil
	if changed {
		until := now.Add(Cooldown) // a takeover can't move money out immediately
		row.CooldownUntil, row.CreatedAt = &until, existing.CreatedAt
	}
	err = s.db.WithContext(ctx).Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "guide_id"}}, UpdateAll: true}).Create(&row).Error
	if err != nil {
		return nil, err
	}
	if changed {
		s.notify.Notify(ctx, []uuid.UUID{guide}, shared.Notification{Type: "wallet.account_changed",
			Title: "Your payout account was changed",
			Body:  "New: " + strings.ToUpper(req.Method) + " •••• " + row.AccountLast4 + ". Withdrawals are paused for 24 hours. Not you? Change your password now.",
			Link:  "/guide"})
	}
	return accountResponse(&row), nil
}

func (s *Service) account(ctx context.Context, guide uuid.UUID) *accountRow {
	var a accountRow
	if err := s.db.WithContext(ctx).Where("guide_id = ?", guide).Take(&a).Error; err != nil {
		return nil
	}
	return &a
}

func accountResponse(a *accountRow) *PayoutAccountResponse {
	r := &PayoutAccountResponse{Method: a.Method, AccountName: a.AccountName, Masked: "•••• " + a.AccountLast4, BankName: a.BankName,
		Branch: a.Branch, UpdatedAt: a.UpdatedAt}
	if a.CooldownUntil != nil && a.CooldownUntil.After(time.Now()) {
		r.CooldownUntil = a.CooldownUntil
	}
	return r
}

// ================================================================== guide: withdrawals

func (s *Service) Withdraw(ctx context.Context, guide uuid.UUID, req WithdrawRequest, meta userdomain.RequestMeta) (*WithdrawalResponse, error) {
	if req.Amount < MinWithdrawal {
		return nil, ErrMin
	}
	if req.Amount > MaxWithdrawal {
		return nil, ErrMax
	}
	if err := s.accounts.ConfirmPassword(ctx, guide, req.Password, meta); err != nil {
		return nil, err
	}
	a := s.account(ctx, guide)
	if a == nil {
		return nil, ErrNoAccount
	}
	if a.CooldownUntil != nil && a.CooldownUntil.After(time.Now()) {
		return nil, ErrCooldown
	}
	w := &withdrawalRow{ID: uuid.Must(uuid.NewV7()), Code: "WD-" + randCode(8), GuideID: guide, Amount: req.Amount, Status: "requested",
		Method: a.Method, AccountName: a.AccountName, AccountEnc: a.AccountEnc, AccountLast4: a.AccountLast4, BankName: a.BankName,
		Branch: a.Branch, RoutingNumber: a.RoutingNumber, RequestedAt: s.now(), RequestIP: ptr(meta.IP)}
	w.Signature = s.withdrawalSig(w)
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(w).Error; err != nil {
			if strings.Contains(err.Error(), "guide_withdrawals_one_open") {
				return ErrOpenRequest
			}
			return err
		}
		return s.post(tx, guide, "withdrawal_hold", -req.Amount, "withdrawal", w.ID, &guide, "withdrawal "+w.Code+" requested")
	})
	if err != nil {
		return nil, err
	}
	s.notify.NotifyRole(ctx, shared.RoleAdmin, shared.Notification{Type: "wallet.withdrawal_requested",
		Title: "Guide withdrawal " + w.Code, Body: "৳" + itoa(w.Amount) + " to " + strings.ToUpper(w.Method) + " •••• " + w.AccountLast4,
		Link: "/admin/payouts"})
	return s.withdrawalResponse(ctx, w, false), nil
}

// CancelWithdrawal: the guide takes back a request that was not paid yet (money returns to the wallet).
func (s *Service) CancelWithdrawal(ctx context.Context, guide, id uuid.UUID) (*WithdrawalResponse, error) {
	var w withdrawalRow
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND guide_id = ?", id, guide).Take(&w).Error; err != nil {
			return ErrNotFound
		}
		if w.Status != "requested" {
			return ErrState
		}
		if s.withdrawalSig(&w) != w.Signature {
			return ErrIntegrity
		}
		w.Status = "cancelled"
		now := s.now()
		w.ReviewedAt = &now
		w.Signature = s.withdrawalSig(&w)
		if err := tx.Model(&withdrawalRow{}).Where("id = ?", w.ID).
			Updates(map[string]any{"status": w.Status, "reviewed_at": now, "signature": w.Signature}).Error; err != nil {
			return err
		}
		return s.post(tx, guide, "withdrawal_returned", w.Amount, "withdrawal", w.ID, &guide, "withdrawal "+w.Code+" cancelled by the guide")
	})
	if err != nil {
		return nil, err
	}
	return s.withdrawalResponse(ctx, &w, false), nil
}

// ================================================================== guide: dashboard

func (s *Service) Dashboard(ctx context.Context, guide uuid.UUID) (*DashboardResponse, error) {
	if err := s.Sync(ctx, &guide); err != nil {
		return nil, err
	}
	res := &DashboardResponse{Balances: s.balances(ctx, guide), MinWithdraw: MinWithdrawal}
	res.Month = s.month(ctx, guide)
	if a := s.account(ctx, guide); a != nil {
		res.Account = accountResponse(a)
	}
	switch {
	case res.Account == nil:
		res.WhyNot = "Add your bKash / Nagad / bank account to withdraw."
	case res.Account.CooldownUntil != nil:
		res.WhyNot = "Your payout account changed recently — withdrawals open again on " + res.Account.CooldownUntil.In(dhaka).Format("2 Jan, 3:04 PM") + "."
	case res.Balances.InWithdrawal > 0:
		res.WhyNot = "You have a withdrawal waiting to be paid."
	case res.Balances.Available < MinWithdrawal:
		res.WhyNot = "You can withdraw from ৳" + itoa(MinWithdrawal) + "."
	default:
		res.CanWithdraw = true
	}
	var err error
	if res.Earnings, err = s.earnings(ctx, &guide, "", 1, 20, false); err != nil {
		return nil, err
	}
	if res.Withdrawals, err = s.withdrawals(ctx, &guide, "", 1, 20, false); err != nil {
		return nil, err
	}
	return res, nil
}

func (s *Service) balances(ctx context.Context, guide uuid.UUID) Balances {
	var b Balances
	s.db.WithContext(ctx).Raw("SELECT COALESCE((SELECT balance FROM guide_wallets WHERE guide_id = ?), 0)", guide).Scan(&b.Available)
	s.db.WithContext(ctx).Raw(`SELECT COALESCE(SUM(e.amount) FILTER (WHERE e.status = 'pending' AND NOT (b.status = 'completed' OR b.end_date < ?::date)), 0),
		COALESCE(SUM(e.amount) FILTER (WHERE e.status = 'pending' AND (b.status = 'completed' OR b.end_date < ?::date)), 0),
		COALESCE(SUM(e.amount) FILTER (WHERE e.status = 'released'), 0)
		FROM guide_earnings e JOIN bookings b ON b.id = e.booking_id WHERE e.guide_id = ?`, today(), today(), guide).
		Row().Scan(&b.InEscrow, &b.AwaitingReview, &b.Earned)
	s.db.WithContext(ctx).Raw(`SELECT COALESCE(SUM(amount) FILTER (WHERE status = 'requested'), 0), COALESCE(SUM(amount) FILTER (WHERE status = 'paid'), 0)
		FROM guide_withdrawals WHERE guide_id = ?`, guide).Row().Scan(&b.InWithdrawal, &b.Withdrawn)
	return b
}

func (s *Service) month(ctx context.Context, guide uuid.UUID) MonthStats {
	now := time.Now().In(dhaka)
	from := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, dhaka)
	to := from.AddDate(0, 1, 0)
	m := MonthStats{Month: from.Format("2006-01")}
	s.db.WithContext(ctx).Raw(`SELECT
		COUNT(*) FILTER (WHERE created_at >= ? AND created_at < ?),
		COUNT(*) FILTER (WHERE settled_at >= ? AND settled_at < ? AND payment_status = 'paid'),
		COUNT(*) FILTER (WHERE completed_at >= ? AND completed_at < ?),
		COALESCE(SUM(total_amount) FILTER (WHERE settled_at >= ? AND settled_at < ? AND payment_status = 'paid'), 0),
		COALESCE(SUM(commission_amount) FILTER (WHERE settled_at >= ? AND settled_at < ? AND payment_status = 'paid'), 0),
		COALESCE(SUM(guide_amount) FILTER (WHERE settled_at >= ? AND settled_at < ? AND payment_status = 'paid'), 0)
		FROM bookings WHERE guide_id = ?`, from, to, from, to, from, to, from, to, from, to, from, to, guide).
		Row().Scan(&m.Bookings, &m.PaidTours, &m.Completed, &m.Gross, &m.Commission, &m.Earnings)
	return m
}

// ================================================================== shared read models

type earningView struct {
	ID                uuid.UUID
	BookingID         uuid.UUID
	GuideID           uuid.UUID
	BookingCode       string
	Gross             int
	Commission        int
	CommissionPercent float64
	Amount            int
	TourEnd           time.Time
	Status            string
	DecidedBy         *uuid.UUID
	DecidedAt         *time.Time
	DecisionNote      *string
	CreatedAt         time.Time
	Signature         string
	BookingStatus     string
	TourTitle         *string
	Traveller         *string
	GuideName         *string
	DeciderName       *string
}

// state: "" | ready | in_escrow | released | reversed
func (s *Service) earnings(ctx context.Context, guide *uuid.UUID, state string, page, limit int, admin bool) ([]EarningResponse, error) {
	q := s.db.WithContext(ctx).Table("guide_earnings e").
		Select(`e.id, e.booking_id, e.guide_id, e.booking_code, e.gross, e.commission, e.commission_percent, e.amount, b.end_date AS tour_end,
			e.status, e.decided_by, e.decided_at, e.decision_note, e.created_at, e.signature, b.status AS booking_status,
			g.title AS tour_title, tp.full_name AS traveller, gp.full_name AS guide_name, dp.full_name AS decider_name`).
		Joins("JOIN bookings b ON b.id = e.booking_id").
		Joins("LEFT JOIN guide_gigs g ON g.id = b.gig_id").
		Joins("LEFT JOIN user_profiles tp ON tp.user_id = b.user_id").
		Joins("LEFT JOIN user_profiles gp ON gp.user_id = e.guide_id").
		Joins("LEFT JOIN user_profiles dp ON dp.user_id = e.decided_by")
	if guide != nil {
		q = q.Where("e.guide_id = ?", *guide)
	}
	t := today()
	switch state {
	case "ready":
		q = q.Where("e.status = 'pending' AND (b.status = 'completed' OR b.end_date < ?::date)", t).Order("b.end_date")
	case "in_escrow":
		q = q.Where("e.status = 'pending' AND NOT (b.status = 'completed' OR b.end_date < ?::date)", t).Order("b.end_date")
	case "released", "reversed":
		q = q.Where("e.status = ?", state).Order("e.decided_at DESC")
	default:
		q = q.Order("e.created_at DESC")
	}
	var rows []earningView
	if err := q.Offset((max(page, 1) - 1) * limit).Limit(limit).Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]EarningResponse, 0, len(rows))
	for _, r := range rows {
		e := EarningResponse{ID: r.ID.String(), BookingID: r.BookingID.String(), BookingCode: r.BookingCode, TourTitle: deref(r.TourTitle),
			Traveller: deref(r.Traveller), Gross: r.Gross, Commission: r.Commission, Percent: r.CommissionPercent, Amount: r.Amount,
			TourEnd: r.TourEnd.Format(time.DateOnly), Status: r.Status, BookingState: r.BookingStatus, DecidedAt: r.DecidedAt,
			Note: r.DecisionNote, CreatedAt: r.CreatedAt, DecidedBy: deref(r.DeciderName)}
		e.State = r.Status
		if r.Status == "pending" {
			e.State = "in_escrow"
			if r.BookingStatus == "completed" || r.TourEnd.Format(time.DateOnly) < t {
				e.State = "ready"
			}
		}
		if admin {
			e.GuideID, e.GuideName = r.GuideID.String(), deref(r.GuideName)
			row := earningRow{ID: r.ID, BookingID: r.BookingID, GuideID: r.GuideID, Gross: r.Gross, Commission: r.Commission,
				Amount: r.Amount, Status: r.Status, DecidedAt: r.DecidedAt}
			ok := s.earningSig(&row) == r.Signature
			e.IntegrityOK = &ok
		}
		out = append(out, e)
	}
	return out, nil
}

func (s *Service) withdrawals(ctx context.Context, guide *uuid.UUID, status string, page, limit int, admin bool) ([]WithdrawalResponse, error) {
	q := s.db.WithContext(ctx).Model(&withdrawalRow{})
	if guide != nil {
		q = q.Where("guide_id = ?", *guide)
	}
	if status != "" {
		q = q.Where("status = ?", status)
	}
	order := "requested_at DESC"
	if status == "requested" {
		order = "requested_at" // oldest first in the work queue
	}
	var rows []withdrawalRow
	if err := q.Order(order).Offset((max(page, 1) - 1) * limit).Limit(limit).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]WithdrawalResponse, 0, len(rows))
	for i := range rows {
		out = append(out, *s.withdrawalResponse(ctx, &rows[i], admin))
	}
	return out, nil
}

func (s *Service) withdrawalResponse(ctx context.Context, w *withdrawalRow, admin bool) *WithdrawalResponse {
	r := &WithdrawalResponse{ID: w.ID.String(), Code: w.Code, Amount: w.Amount, Status: w.Status, Method: w.Method, AccountName: w.AccountName,
		Masked: "•••• " + w.AccountLast4, BankName: w.BankName, Branch: w.Branch, TransactionID: w.TransactionID, AdminNote: w.AdminNote,
		RejectReason: w.RejectReason, ReviewedAt: w.ReviewedAt, RequestedAt: w.RequestedAt}
	if w.ReviewedBy != nil {
		var name string
		s.db.WithContext(ctx).Raw("SELECT full_name FROM user_profiles WHERE user_id = ?", *w.ReviewedBy).Scan(&name)
		r.ReviewedBy = name
	}
	if admin {
		var g struct {
			FullName string
			Phone    *string
		}
		s.db.WithContext(ctx).Raw("SELECT p.full_name, u.phone FROM users u LEFT JOIN user_profiles p ON p.user_id = u.id WHERE u.id = ?", w.GuideID).Scan(&g)
		r.GuideID, r.GuideName, r.GuidePhone, r.Routing = w.GuideID.String(), g.FullName, deref(g.Phone), w.RoutingNumber
		var shared int64
		s.db.WithContext(ctx).Raw(`SELECT COUNT(*) FROM guide_payout_accounts a WHERE a.guide_id <> ? AND a.account_hash =
			(SELECT account_hash FROM guide_payout_accounts WHERE guide_id = ?)`, w.GuideID, w.GuideID).Scan(&shared)
		r.SharedAccount = &shared
		ok := s.withdrawalSig(w) == w.Signature
		r.IntegrityOK = &ok
	}
	return r
}

// ------------------------------------------------------------------ helpers

const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"

func randCode(n int) string {
	b := make([]byte, n)
	for i := range b {
		x, _ := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		b[i] = alphabet[x.Int64()]
	}
	return string(b)
}

func ptr(s string) *string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	return &s
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
