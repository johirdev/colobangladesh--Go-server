package wallet

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"cholobangladesh-server/internal/shared"
	"cholobangladesh-server/pkg/response"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ================================================================== earnings: release / reverse (payouts.review)

// Release moves a finished tour's earning from escrow into the guide's wallet (after a master admin checked it).
func (s *Service) Release(ctx context.Context, admin, id uuid.UUID, note string) (*EarningResponse, error) {
	if err := s.decide(ctx, &admin, id, "released", note, true); err != nil {
		return nil, err
	}
	return s.earning(ctx, id)
}

// Reverse cancels an earning in escrow (refund, no-show, dispute) — nothing reaches the wallet.
func (s *Service) Reverse(ctx context.Context, admin, id uuid.UUID, reason string) (*EarningResponse, error) {
	if err := s.decide(ctx, &admin, id, "reversed", reason, true); err != nil {
		return nil, err
	}
	return s.earning(ctx, id)
}

func (s *Service) decide(ctx context.Context, admin *uuid.UUID, id uuid.UUID, to, note string, strict bool) error {
	var e earningRow
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id).Take(&e).Error; err != nil {
			return ErrNotFound
		}
		if e.Status != "pending" {
			return ErrState
		}
		if s.earningSig(&e) != e.Signature {
			slog.Error("SECURITY: earning signature mismatch", "earning", e.ID, "booking", e.BookingCode)
			return ErrIntegrity
		}
		var b struct {
			Status            string
			PaymentStatus     string
			EndDate           time.Time
			TotalAmount       int
			CommissionAmount  *int
			GuideAmount       *int
			CommissionPercent *float64
			CommissionRateID  *uuid.UUID
			SettledAt         *time.Time
			MoneyHash         *string
		}
		if err := tx.Raw(`SELECT status, payment_status, end_date, total_amount, commission_amount, guide_amount, commission_percent,
			commission_rate_id, settled_at, money_hash FROM bookings WHERE id = ? FOR UPDATE`, e.BookingID).Scan(&b).Error; err != nil {
			return err
		}
		if to == "released" {
			if b.PaymentStatus != "paid" || b.Status == "cancelled" || b.Status == "rejected" {
				return ErrNotPaid
			}
			if strict && b.Status != "completed" && b.EndDate.Format(time.DateOnly) >= today() {
				return ErrTourNotDone
			}
			// the money must still match the booking's signed commission split
			if b.GuideAmount == nil || b.CommissionAmount == nil || b.CommissionPercent == nil || b.SettledAt == nil || b.MoneyHash == nil ||
				*b.GuideAmount != e.Amount || !s.split(e.BookingID, b.TotalAmount, *b.CommissionAmount, *b.GuideAmount, *b.CommissionPercent,
				b.CommissionRateID, *b.SettledAt, *b.MoneyHash) {
				slog.Error("SECURITY: booking split failed its integrity check at release", "booking", e.BookingCode)
				return ErrIntegrity
			}
		}
		now := s.now()
		e.Status, e.DecidedBy, e.DecidedAt = to, admin, &now
		if n := strings.TrimSpace(note); n != "" {
			e.DecisionNote = &n
		}
		e.Signature = s.earningSig(&e)
		if err := tx.Model(&earningRow{}).Where("id = ?", e.ID).Updates(map[string]any{"status": e.Status, "decided_by": e.DecidedBy,
			"decided_at": e.DecidedAt, "decision_note": e.DecisionNote, "signature": e.Signature}).Error; err != nil {
			return err
		}
		if to == "released" && e.Amount > 0 {
			return s.post(tx, e.GuideID, "earning_released", e.Amount, "earning", e.ID, admin, "tour "+e.BookingCode)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if admin != nil {
		action := map[string]string{"released": "earning.released", "reversed": "earning.reversed"}[to]
		s.ops.Record(ctx, shared.AdminAction{AdminID: *admin, Action: action, TargetType: "earning", TargetID: e.ID,
			TargetCode: e.BookingCode, Note: note, Meta: map[string]any{"amount": e.Amount, "guide_id": e.GuideID.String()}})
	}
	title, body := "৳"+itoa(e.Amount)+" added to your wallet 🎉", "Tour "+e.BookingCode+" was confirmed by CholoBangladesh. You can withdraw it now."
	if to == "reversed" {
		title, body = "Earning for "+e.BookingCode+" reversed", "Reason: "+note
	}
	s.notify.Notify(ctx, []uuid.UUID{e.GuideID}, shared.Notification{Type: "wallet." + to, Title: title, Body: body, Link: "/guide"})
	return nil
}

func (s *Service) earning(ctx context.Context, id uuid.UUID) (*EarningResponse, error) {
	var e earningRow
	if err := s.db.WithContext(ctx).Where("id = ?", id).Take(&e).Error; err != nil {
		return nil, ErrNotFound
	}
	list, err := s.earnings(ctx, &e.GuideID, "", 1, 200, true)
	if err != nil {
		return nil, err
	}
	for _, x := range list {
		if x.ID == id.String() {
			return &x, nil
		}
	}
	return nil, ErrNotFound
}

func (s *Service) AdminEarnings(ctx context.Context, state string, guide *uuid.UUID, page int) (response.Page[EarningResponse], error) {
	if err := s.Sync(ctx, nil); err != nil {
		return response.Page[EarningResponse]{}, err
	}
	const limit = 30
	items, err := s.earnings(ctx, guide, state, page, limit, true)
	if err != nil {
		return response.Page[EarningResponse]{}, err
	}
	var total int64
	q := s.db.WithContext(ctx).Table("guide_earnings e").Joins("JOIN bookings b ON b.id = e.booking_id")
	if guide != nil {
		q = q.Where("e.guide_id = ?", *guide)
	}
	switch state {
	case "ready":
		q = q.Where("e.status = 'pending' AND (b.status = 'completed' OR b.end_date < ?::date)", today())
	case "in_escrow":
		q = q.Where("e.status = 'pending' AND NOT (b.status = 'completed' OR b.end_date < ?::date)", today())
	case "released", "reversed":
		q = q.Where("e.status = ?", state)
	}
	q.Count(&total)
	return response.NewPage(items, max(page, 1), limit, total), nil
}

// ================================================================== withdrawals: pay / reject (payouts.pay)

func (s *Service) AdminWithdrawals(ctx context.Context, status string, page int) (response.Page[WithdrawalResponse], error) {
	const limit = 30
	items, err := s.withdrawals(ctx, nil, status, page, limit, true)
	if err != nil {
		return response.Page[WithdrawalResponse]{}, err
	}
	var total int64
	q := s.db.WithContext(ctx).Model(&withdrawalRow{})
	if status != "" {
		q = q.Where("status = ?", status)
	}
	q.Count(&total)
	return response.NewPage(items, max(page, 1), limit, total), nil
}

// RevealAccount decrypts the payout number of a withdrawal so the master admin can send the money (audited).
func (s *Service) RevealAccount(ctx context.Context, admin, id uuid.UUID) (map[string]string, error) {
	var w withdrawalRow
	if err := s.db.WithContext(ctx).Where("id = ?", id).Take(&w).Error; err != nil {
		return nil, ErrNotFound
	}
	if s.withdrawalSig(&w) != w.Signature {
		return nil, ErrIntegrity
	}
	number, err := s.cipher.Decrypt(w.AccountEnc)
	if err != nil {
		return nil, ErrIntegrity
	}
	s.ops.Record(ctx, shared.AdminAction{AdminID: admin, Action: "payout.account_viewed", TargetType: "withdrawal", TargetID: w.ID,
		TargetCode: w.Code, Meta: map[string]any{"guide_id": w.GuideID.String()}})
	return map[string]string{"account_number": number, "account_name": w.AccountName, "method": w.Method}, nil
}

func (s *Service) MarkPaid(ctx context.Context, admin, id uuid.UUID, req PaidRequest) (*WithdrawalResponse, error) {
	trx := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(req.TransactionID), " ", ""))
	var w withdrawalRow
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id).Take(&w).Error; err != nil {
			return ErrNotFound
		}
		if w.Status != "requested" {
			return ErrState
		}
		if s.withdrawalSig(&w) != w.Signature {
			slog.Error("SECURITY: withdrawal signature mismatch", "withdrawal", w.Code)
			return ErrIntegrity
		}
		now := s.now()
		w.Status, w.TransactionID, w.ReviewedBy, w.ReviewedAt, w.AdminNote = "paid", &trx, &admin, &now, ptr(req.Note)
		w.Signature = s.withdrawalSig(&w)
		err := tx.Model(&withdrawalRow{}).Where("id = ?", w.ID).Updates(map[string]any{"status": w.Status, "transaction_id": trx,
			"reviewed_by": admin, "reviewed_at": now, "admin_note": w.AdminNote, "signature": w.Signature}).Error
		if err != nil && strings.Contains(err.Error(), "guide_withdrawals_trx_uq") {
			return ErrTrxUsed
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	s.ops.Record(ctx, shared.AdminAction{AdminID: admin, Action: "withdrawal.paid", TargetType: "withdrawal", TargetID: w.ID,
		TargetCode: w.Code, Note: req.Note, Meta: map[string]any{"amount": w.Amount, "transaction_id": trx, "method": w.Method}})
	s.notify.Notify(ctx, []uuid.UUID{w.GuideID}, shared.Notification{Type: "wallet.withdrawal_paid",
		Title: "৳" + itoa(w.Amount) + " sent to your " + strings.ToUpper(w.Method) + " 💸",
		Body:  "Withdrawal " + w.Code + " was paid to •••• " + w.AccountLast4 + ". Transaction ID: " + trx + ".", Link: "/guide"})
	return s.withdrawalResponse(ctx, &w, true), nil
}

func (s *Service) Reject(ctx context.Context, admin, id uuid.UUID, reason string) (*WithdrawalResponse, error) {
	var w withdrawalRow
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id).Take(&w).Error; err != nil {
			return ErrNotFound
		}
		if w.Status != "requested" {
			return ErrState
		}
		if s.withdrawalSig(&w) != w.Signature {
			return ErrIntegrity
		}
		now := s.now()
		r := strings.TrimSpace(reason)
		w.Status, w.RejectReason, w.ReviewedBy, w.ReviewedAt = "rejected", &r, &admin, &now
		w.Signature = s.withdrawalSig(&w)
		if err := tx.Model(&withdrawalRow{}).Where("id = ?", w.ID).Updates(map[string]any{"status": w.Status, "reject_reason": r,
			"reviewed_by": admin, "reviewed_at": now, "signature": w.Signature}).Error; err != nil {
			return err
		}
		return s.post(tx, w.GuideID, "withdrawal_returned", w.Amount, "withdrawal", w.ID, &admin, "withdrawal "+w.Code+" rejected")
	})
	if err != nil {
		return nil, err
	}
	s.ops.Record(ctx, shared.AdminAction{AdminID: admin, Action: "withdrawal.rejected", TargetType: "withdrawal", TargetID: w.ID,
		TargetCode: w.Code, Note: reason, Meta: map[string]any{"amount": w.Amount}})
	s.notify.Notify(ctx, []uuid.UUID{w.GuideID}, shared.Notification{Type: "wallet.withdrawal_rejected",
		Title: "Withdrawal " + w.Code + " was not paid", Body: "৳" + itoa(w.Amount) + " is back in your wallet. Reason: " + reason, Link: "/guide"})
	return s.withdrawalResponse(ctx, &w, true), nil
}

// ================================================================== overview (payouts.view)

func (s *Service) Summary(ctx context.Context) (*SummaryResponse, error) {
	if err := s.Sync(ctx, nil); err != nil {
		return nil, err
	}
	r := &SummaryResponse{}
	t := today()
	s.db.WithContext(ctx).Raw(`SELECT
		COUNT(*) FILTER (WHERE e.status = 'pending' AND (b.status = 'completed' OR b.end_date < ?::date)),
		COALESCE(SUM(e.amount) FILTER (WHERE e.status = 'pending' AND (b.status = 'completed' OR b.end_date < ?::date)), 0),
		COUNT(*) FILTER (WHERE e.status = 'pending' AND NOT (b.status = 'completed' OR b.end_date < ?::date)),
		COALESCE(SUM(e.amount) FILTER (WHERE e.status = 'pending' AND NOT (b.status = 'completed' OR b.end_date < ?::date)), 0)
		FROM guide_earnings e JOIN bookings b ON b.id = e.booking_id`, t, t, t, t).
		Row().Scan(&r.ReadyCount, &r.ReadyAmount, &r.EscrowCount, &r.EscrowAmount)
	now := time.Now().In(dhaka)
	from := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, dhaka)
	s.db.WithContext(ctx).Raw(`SELECT COUNT(*) FILTER (WHERE status = 'requested'), COALESCE(SUM(amount) FILTER (WHERE status = 'requested'), 0),
		COALESCE(SUM(amount) FILTER (WHERE status = 'paid' AND reviewed_at >= ?), 0) FROM guide_withdrawals`, from).
		Row().Scan(&r.RequestedCount, &r.RequestedSum, &r.PaidMonth)
	s.db.WithContext(ctx).Raw("SELECT COALESCE(SUM(balance), 0) FROM guide_wallets").Scan(&r.WalletsTotal)
	return r, nil
}

func (s *Service) Wallets(ctx context.Context, q string, page int) (response.Page[WalletRow], error) {
	const limit = 30
	db := s.db.WithContext(ctx).Table("users u").Select("u.id, u.email, p.full_name, w.entries, (a.guide_id IS NOT NULL) AS has_account").
		Joins("LEFT JOIN user_profiles p ON p.user_id = u.id").
		Joins("LEFT JOIN guide_wallets w ON w.guide_id = u.id").
		Joins("LEFT JOIN guide_payout_accounts a ON a.guide_id = u.id").
		Where("u.role = 'guide' AND u.deleted_at IS NULL")
	if t := strings.TrimSpace(q); t != "" {
		like := "%" + strings.ReplaceAll(strings.ReplaceAll(t, "%", `\%`), "_", `\_`) + "%"
		db = db.Where("(p.full_name ILIKE ? OR u.email ILIKE ?)", like, like)
	}
	var total int64
	db.Session(&gorm.Session{}).Count(&total)
	var rows []struct {
		ID         uuid.UUID
		Email      *string
		FullName   *string
		Entries    *int
		HasAccount bool
	}
	if err := db.Order("w.balance DESC NULLS LAST, p.full_name").Offset((max(page, 1) - 1) * limit).Limit(limit).Scan(&rows).Error; err != nil {
		return response.Page[WalletRow]{}, err
	}
	out := make([]WalletRow, 0, len(rows))
	for _, r := range rows {
		w := WalletRow{GuideID: r.ID.String(), GuideName: deref(r.FullName), Email: deref(r.Email), Balances: s.balances(ctx, r.ID), HasAccount: r.HasAccount}
		if r.Entries != nil {
			w.Entries = *r.Entries
		}
		out = append(out, w)
	}
	return response.NewPage(out, max(page, 1), limit, total), nil
}

func (s *Service) Wallet(ctx context.Context, guide uuid.UUID) (*WalletDetail, error) {
	if err := s.Sync(ctx, &guide); err != nil {
		return nil, err
	}
	var g struct {
		Email    *string
		FullName *string
		Role     string
	}
	if err := s.db.WithContext(ctx).Raw("SELECT u.email, p.full_name, u.role FROM users u LEFT JOIN user_profiles p ON p.user_id = u.id WHERE u.id = ?", guide).
		Scan(&g).Error; err != nil || g.Role != "guide" {
		return nil, ErrNotFound
	}
	d := &WalletDetail{WalletRow: WalletRow{GuideID: guide.String(), GuideName: deref(g.FullName), Email: deref(g.Email), Balances: s.balances(ctx, guide)}}
	if a := s.account(ctx, guide); a != nil {
		d.Account, d.HasAccount = accountResponse(a), true
	}
	d.ChainOK, d.ChainError = s.VerifyChain(ctx, guide)
	var ledger []ledgerRow
	s.db.WithContext(ctx).Where("guide_id = ?", guide).Order("seq DESC").Limit(100).Find(&ledger)
	d.Entries = len(ledger)
	for _, l := range ledger {
		d.Ledger = append(d.Ledger, LedgerEntry{Seq: l.Seq, Kind: l.Kind, Amount: l.Amount, BalanceAfter: l.BalanceAfter, RefType: l.RefType,
			RefID: l.RefID.String(), Note: l.Note, CreatedAt: l.CreatedAt})
	}
	if d.Ledger == nil {
		d.Ledger = []LedgerEntry{}
	}
	var err error
	if d.Earnings, err = s.earnings(ctx, &guide, "", 1, 50, true); err != nil {
		return nil, err
	}
	if d.Withdrawals, err = s.withdrawals(ctx, &guide, "", 1, 50, true); err != nil {
		return nil, err
	}
	return d, nil
}

// GuideEarnings / GuideWithdrawals: the guide's own lists (paged).
func (s *Service) GuideEarnings(ctx context.Context, guide uuid.UUID, state string, page int) ([]EarningResponse, error) {
	if err := s.Sync(ctx, &guide); err != nil {
		return nil, err
	}
	return s.earnings(ctx, &guide, state, page, 30, false)
}

func (s *Service) GuideWithdrawals(ctx context.Context, guide uuid.UUID, page int) ([]WithdrawalResponse, error) {
	return s.withdrawals(ctx, &guide, "", page, 30, false)
}
