package wallet

import (
	"net/http"
	"time"

	"cholobangladesh-server/pkg/apperror"
)

const (
	MinWithdrawal = 500     // ৳
	MaxWithdrawal = 200_000 // ৳ per request
	Cooldown      = 24 * time.Hour
)

var (
	ErrNoAccount    = apperror.New(http.StatusUnprocessableEntity, "PAYOUT_ACCOUNT_MISSING", "add your bKash / Nagad / bank account first")
	ErrCooldown     = apperror.New(http.StatusConflict, "PAYOUT_ACCOUNT_COOLDOWN", "for your security, withdrawals are paused for 24 hours after the payout account changes")
	ErrMin          = apperror.New(http.StatusUnprocessableEntity, "WITHDRAWAL_TOO_SMALL", "the minimum withdrawal is ৳500")
	ErrMax          = apperror.New(http.StatusUnprocessableEntity, "WITHDRAWAL_TOO_LARGE", "the maximum per withdrawal is ৳200,000")
	ErrInsufficient = apperror.New(http.StatusUnprocessableEntity, "WALLET_INSUFFICIENT", "the amount is more than your available balance")
	ErrOpenRequest  = apperror.New(http.StatusConflict, "WITHDRAWAL_OPEN", "you already have a withdrawal waiting — cancel it or wait until it is paid")
	ErrNotFound     = apperror.New(http.StatusNotFound, "PAYOUT_NOT_FOUND", "not found")
	ErrState        = apperror.New(http.StatusConflict, "PAYOUT_STATE", "this action is not possible in the current status")
	ErrTourNotDone  = apperror.New(http.StatusConflict, "TOUR_NOT_FINISHED", "release is possible only after the tour has ended or was marked completed")
	ErrNotPaid      = apperror.New(http.StatusConflict, "BOOKING_NOT_PAID", "the booking is not paid (refunded or cancelled) — reverse this earning instead")
	ErrIntegrity    = apperror.New(http.StatusConflict, "WALLET_INTEGRITY", "a money record failed its integrity check — the security team has been alerted")
	ErrTrxUsed      = apperror.New(http.StatusConflict, "PAYOUT_TRX_USED", "this transaction id was already recorded for another payout")
	ErrBadAccount   = apperror.New(http.StatusUnprocessableEntity, "PAYOUT_ACCOUNT_INVALID", "enter a valid account number")
	ErrBankFields   = apperror.New(http.StatusUnprocessableEntity, "PAYOUT_BANK_FIELDS", "bank name is required for bank transfers")
)

// ------------------------------------------------------------------ guide

type PayoutAccountRequest struct {
	Method        string `json:"method" binding:"required,oneof=bkash nagad rocket upay bank" example:"bkash"`
	AccountName   string `json:"account_name" binding:"required,min=2,max=100" example:"Rahim Uddin"`
	AccountNumber string `json:"account_number" binding:"required,min=6,max=30" example:"01711000001"`
	BankName      string `json:"bank_name" binding:"omitempty,max=100" example:"BRAC Bank"`
	Branch        string `json:"branch" binding:"omitempty,max=100" example:"Gulshan"`
	Routing       string `json:"routing_number" binding:"omitempty,max=20" example:"060261726"`
	Password      string `json:"password" binding:"required,max=128"` // re-authentication
}

type WithdrawRequest struct {
	Amount   int    `json:"amount" binding:"required,gte=1" example:"2000"`
	Password string `json:"password" binding:"required,max=128"`
}

type PayoutAccountResponse struct {
	Method        string     `json:"method"`
	AccountName   string     `json:"account_name"`
	Masked        string     `json:"masked" example:"•••• 0001"`
	BankName      *string    `json:"bank_name,omitempty"`
	Branch        *string    `json:"branch,omitempty"`
	CooldownUntil *time.Time `json:"cooldown_until,omitempty"` // withdrawals paused until then
	UpdatedAt     time.Time  `json:"updated_at"`
}

type EarningResponse struct {
	ID          string  `json:"id"`
	BookingID   string  `json:"booking_id"`
	BookingCode string  `json:"booking_code"`
	TourTitle   string  `json:"tour_title,omitempty"`
	Traveller   string  `json:"traveller,omitempty"`
	GuideName   string  `json:"guide_name,omitempty"` // admin
	GuideID     string  `json:"guide_id,omitempty"`   // admin
	Gross       int     `json:"gross"`
	Commission  int     `json:"commission"`
	Percent     float64 `json:"commission_percent"`
	Amount      int     `json:"amount"`
	TourEnd     string  `json:"tour_end"`
	Status      string  `json:"status"` // pending | released | reversed
	// State: for pending ones — "in_escrow" (tour not finished) or "ready" (waiting for a master admin)
	State        string     `json:"state"`
	BookingState string     `json:"booking_status"`
	DecidedBy    string     `json:"decided_by,omitempty"`
	DecidedAt    *time.Time `json:"decided_at,omitempty"`
	Note         *string    `json:"note,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	IntegrityOK  *bool      `json:"integrity_ok,omitempty"` // admin
}

type WithdrawalResponse struct {
	ID            string     `json:"id"`
	Code          string     `json:"code"`
	GuideID       string     `json:"guide_id,omitempty"`
	GuideName     string     `json:"guide_name,omitempty"`
	GuidePhone    string     `json:"guide_phone,omitempty"`
	Amount        int        `json:"amount"`
	Status        string     `json:"status"`
	Method        string     `json:"method"`
	AccountName   string     `json:"account_name"`
	Masked        string     `json:"masked"`
	BankName      *string    `json:"bank_name,omitempty"`
	Branch        *string    `json:"branch,omitempty"`
	Routing       *string    `json:"routing_number,omitempty"`
	TransactionID *string    `json:"transaction_id,omitempty"`
	AdminNote     *string    `json:"admin_note,omitempty"`
	RejectReason  *string    `json:"reject_reason,omitempty"`
	ReviewedBy    string     `json:"reviewed_by,omitempty"`
	ReviewedAt    *time.Time `json:"reviewed_at,omitempty"`
	RequestedAt   time.Time  `json:"requested_at"`
	// admin: how many OTHER guides use the same payout account number (fraud signal)
	SharedAccount *int64 `json:"shared_account,omitempty"`
	IntegrityOK   *bool  `json:"integrity_ok,omitempty"`
}

type Balances struct {
	Available      int `json:"available"`       // can be withdrawn now
	InEscrow       int `json:"in_escrow"`       // paid, tour not finished yet
	AwaitingReview int `json:"awaiting_review"` // tour finished, waiting for a master admin
	InWithdrawal   int `json:"in_withdrawal"`   // requested, not paid yet
	Withdrawn      int `json:"withdrawn"`       // paid out, all time
	Earned         int `json:"earned"`          // released, all time
}

type MonthStats struct {
	Month      string `json:"month"`
	Bookings   int64  `json:"bookings"`   // new bookings this month
	PaidTours  int64  `json:"paid_tours"` // payments confirmed this month
	Completed  int64  `json:"completed"`  // tours completed this month
	Gross      int64  `json:"gross"`      // travellers paid
	Commission int64  `json:"commission"` // CholoBangladesh fee
	Earnings   int64  `json:"earnings"`   // your share
}

type DashboardResponse struct {
	Balances    Balances               `json:"balances"`
	Month       MonthStats             `json:"month"`
	Account     *PayoutAccountResponse `json:"payout_account,omitempty"`
	CanWithdraw bool                   `json:"can_withdraw"`
	WhyNot      string                 `json:"why_not,omitempty"`
	MinWithdraw int                    `json:"min_withdrawal"`
	Earnings    []EarningResponse      `json:"earnings"`
	Withdrawals []WithdrawalResponse   `json:"withdrawals"`
}

type LedgerEntry struct {
	Seq          int       `json:"seq"`
	Kind         string    `json:"kind"`
	Amount       int       `json:"amount"`
	BalanceAfter int       `json:"balance_after"`
	RefType      string    `json:"ref_type"`
	RefID        string    `json:"ref_id"`
	Note         *string   `json:"note,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

// ------------------------------------------------------------------ admin

type DecisionRequest struct {
	Note string `json:"note" binding:"required,min=5,max=500" example:"Called the traveller — tour went well"`
}

type PaidRequest struct {
	TransactionID string `json:"transaction_id" binding:"required,min=4,max=64" example:"9KD7AB2X1Q"`
	Note          string `json:"note" binding:"omitempty,max=500"`
}

type RejectRequest struct {
	Reason string `json:"reason" binding:"required,min=5,max=300" example:"Account name does not match the guide"`
}

type SummaryResponse struct {
	ReadyCount     int64 `json:"ready_count"`
	ReadyAmount    int64 `json:"ready_amount"`
	EscrowCount    int64 `json:"escrow_count"`
	EscrowAmount   int64 `json:"escrow_amount"`
	RequestedCount int64 `json:"requested_count"`
	RequestedSum   int64 `json:"requested_amount"`
	PaidMonth      int64 `json:"paid_this_month"`
	WalletsTotal   int64 `json:"wallets_total"` // sum of all available balances
}

type WalletRow struct {
	GuideID    string   `json:"guide_id"`
	GuideName  string   `json:"guide_name"`
	Email      string   `json:"email,omitempty"`
	Balances   Balances `json:"balances"`
	Entries    int      `json:"entries"`
	HasAccount bool     `json:"has_payout_account"`
}

type WalletDetail struct {
	WalletRow
	Account     *PayoutAccountResponse `json:"payout_account,omitempty"`
	ChainOK     bool                   `json:"chain_ok"`
	ChainError  string                 `json:"chain_error,omitempty"`
	Ledger      []LedgerEntry          `json:"ledger"`
	Earnings    []EarningResponse      `json:"earnings"`
	Withdrawals []WithdrawalResponse   `json:"withdrawals"`
}

// ------------------------------------------------------------------ guide charts

type StatsBucket struct {
	Start    string `json:"start" example:"2026-12-01"` // first day of the bucket (Dhaka time)
	Label    string `json:"label" example:"Dec"`
	Bookings int64  `json:"bookings"` // new bookings created
	Paid     int64  `json:"paid"`     // payments confirmed
	Earnings int64  `json:"earnings"` // guide's share of confirmed payments (৳)
}

type StatusCounts struct {
	Pending   int64 `json:"pending"`
	Accepted  int64 `json:"accepted"`
	Completed int64 `json:"completed"`
	Cancelled int64 `json:"cancelled"` // cancelled + declined
	Total     int64 `json:"total"`
}

type StatsResponse struct {
	Range   string        `json:"range"` // day | week | month | year
	Buckets []StatsBucket `json:"buckets"`
	Totals  StatusCounts  `json:"totals"` // all time
}
