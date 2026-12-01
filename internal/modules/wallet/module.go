package wallet

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"cholobangladesh-server/internal/http/middleware"
	userdomain "cholobangladesh-server/internal/modules/user/domain"
	"cholobangladesh-server/internal/shared"
	"cholobangladesh-server/internal/shared/web"
	"cholobangladesh-server/pkg/response"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type Module struct {
	Service *Service
	d       *shared.Deps
}

func New(d *shared.Deps, split SplitVerifier, acc Accounts) (*Module, error) {
	svc, err := NewService(d.DB, d.Config.Security.DataEncryptionKey, split, acc, d.Notify, d.Ops)
	if err != nil {
		return nil, err
	}
	return &Module{Service: svc, d: d}, nil
}

// Start creates escrow entries for settled bookings every 10 minutes (lists also sync on read).
func (m *Module) Start(ctx context.Context) {
	go func() {
		t := time.NewTicker(10 * time.Minute)
		defer t.Stop()
		for {
			_ = m.Service.Sync(ctx, nil)
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
}

func (m *Module) Routes(rg *gin.RouterGroup) {
	d := m.d
	auth := d.Auth()
	sensitive := middleware.RateLimit(d.Limiter, "wallet-sensitive", 10, time.Hour, middleware.ByUserOrIP)

	// guide: own wallet only
	g := rg.Group("/wallet/me", middleware.NoStore(), auth, middleware.RequireRole(shared.RoleGuide))
	g.GET("", m.dashboard)
	g.GET("/stats", m.stats)
	g.GET("/earnings", m.myEarnings)
	g.GET("/withdrawals", m.myWithdrawals)
	g.PUT("/payout-account", sensitive, m.setAccount)
	g.POST("/withdrawals", sensitive, m.withdraw)
	g.POST("/withdrawals/:id/cancel", m.cancel)

	// staff
	a := rg.Group("/admin/payouts", middleware.NoStore(), auth, middleware.RequireRole(shared.RoleAdmin))
	view := d.Perm(shared.PermPayoutsView, shared.PermPayoutsReview, shared.PermPayoutsPay)
	review, pay := d.Perm(shared.PermPayoutsReview), d.Perm(shared.PermPayoutsPay)
	payLimit := middleware.RateLimit(d.Limiter, "payout-pay", 200, time.Hour, middleware.ByUserOrIP)
	a.GET("/summary", view, m.summary)
	a.GET("/earnings", view, m.adminEarnings)
	a.POST("/earnings/:id/release", review, m.release)
	a.POST("/earnings/:id/reverse", review, m.reverse)
	a.GET("/withdrawals", view, m.adminWithdrawals)
	a.GET("/withdrawals/:id/account", pay, payLimit, m.reveal)
	a.POST("/withdrawals/:id/paid", pay, payLimit, m.paid)
	a.POST("/withdrawals/:id/reject", pay, payLimit, m.reject)
	a.GET("/wallets", view, m.wallets)
	a.GET("/wallets/:id", view, m.wallet)
}

func reply(c *gin.Context, msg string, data any, err error) {
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OK(c, http.StatusOK, msg, data)
}

func meta(c *gin.Context) userdomain.RequestMeta {
	return userdomain.RequestMeta{IP: c.ClientIP(), UserAgent: c.Request.UserAgent()}
}

func page(c *gin.Context) int { p, _ := strconv.Atoi(c.Query("page")); return p }

func withID(c *gin.Context, fn func(uuid.UUID)) {
	if id, ok := web.UUIDParam(c, "id"); ok {
		fn(id)
	}
}

// dashboard godoc
//
//	@Summary	My wallet: available / escrow / awaiting review / in withdrawal, this month, payout account, history
//	@Tags		22. Guide wallet & payouts
//	@Produce	json
//	@Security	BearerAuth
//	@Success	200	{object}	response.Body{data=DashboardResponse}
//	@Router		/wallet/me [get]
func (m *Module) dashboard(c *gin.Context) {
	res, err := m.Service.Dashboard(c.Request.Context(), web.UserID(c))
	reply(c, "", res, err)
}

// stats godoc
//
//	@Summary	My bookings and earnings per day / week / month / year (dashboard charts) + all-time counts
//	@Tags		22. Guide wallet & payouts
//	@Produce	json
//	@Security	BearerAuth
//	@Param		range	query		string	false	"day (7 days) | week (12) | month (12, default) | year (5)"
//	@Success	200		{object}	response.Body{data=StatsResponse}
//	@Router		/wallet/me/stats [get]
func (m *Module) stats(c *gin.Context) {
	res, err := m.Service.Stats(c.Request.Context(), web.UserID(c), c.Query("range"))
	reply(c, "", res, err)
}

// myEarnings godoc
//
//	@Summary	My earnings (state: in_escrow | ready | released | reversed)
//	@Tags		22. Guide wallet & payouts
//	@Produce	json
//	@Security	BearerAuth
//	@Param		state	query		string	false	"Filter"
//	@Param		page	query		int		false	"Page"
//	@Success	200		{object}	response.Body{data=[]EarningResponse}
//	@Router		/wallet/me/earnings [get]
func (m *Module) myEarnings(c *gin.Context) {
	res, err := m.Service.GuideEarnings(c.Request.Context(), web.UserID(c), c.Query("state"), page(c))
	reply(c, "", res, err)
}

// myWithdrawals godoc
//
//	@Summary	My withdrawals
//	@Tags		22. Guide wallet & payouts
//	@Produce	json
//	@Security	BearerAuth
//	@Param		page	query		int	false	"Page"
//	@Success	200		{object}	response.Body{data=[]WithdrawalResponse}
//	@Router		/wallet/me/withdrawals [get]
func (m *Module) myWithdrawals(c *gin.Context) {
	res, err := m.Service.GuideWithdrawals(c.Request.Context(), web.UserID(c), page(c))
	reply(c, "", res, err)
}

// setAccount godoc
//
//	@Summary		Save my payout account (bKash / Nagad / Rocket / Upay / bank) — password required
//	@Description	The number is stored encrypted. Changing it pauses withdrawals for 24 hours and notifies you.
//	@Tags			22. Guide wallet & payouts
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			body	body		PayoutAccountRequest	true	"Account + current password"
//	@Success		200		{object}	response.Body{data=PayoutAccountResponse}
//	@Router			/wallet/me/payout-account [put]
func (m *Module) setAccount(c *gin.Context) {
	var req PayoutAccountRequest
	if !web.BindJSON(c, &req) {
		return
	}
	res, err := m.Service.SetAccount(c.Request.Context(), web.UserID(c), req, meta(c))
	reply(c, "payout account saved", res, err)
}

// withdraw godoc
//
//	@Summary	Request a withdrawal of my available balance — password required
//	@Tags		22. Guide wallet & payouts
//	@Accept		json
//	@Produce	json
//	@Security	BearerAuth
//	@Param		body	body		WithdrawRequest	true	"Amount + current password"
//	@Success	200		{object}	response.Body{data=WithdrawalResponse}
//	@Router		/wallet/me/withdrawals [post]
func (m *Module) withdraw(c *gin.Context) {
	var req WithdrawRequest
	if !web.BindJSON(c, &req) {
		return
	}
	res, err := m.Service.Withdraw(c.Request.Context(), web.UserID(c), req, meta(c))
	reply(c, "withdrawal requested", res, err)
}

// cancel godoc
//
//	@Summary	Cancel my unpaid withdrawal (money returns to the wallet)
//	@Tags		22. Guide wallet & payouts
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id	path		string	true	"Withdrawal ID"	format(uuid)
//	@Success	200	{object}	response.Body{data=WithdrawalResponse}
//	@Router		/wallet/me/withdrawals/{id}/cancel [post]
func (m *Module) cancel(c *gin.Context) {
	withID(c, func(id uuid.UUID) {
		res, err := m.Service.CancelWithdrawal(c.Request.Context(), web.UserID(c), id)
		reply(c, "withdrawal cancelled", res, err)
	})
}

// summary godoc
//
//	@Summary	Payout work queues: earnings ready to release, withdrawals to pay
//	@Tags		22. Guide wallet & payouts
//	@Produce	json
//	@Security	BearerAuth
//	@Success	200	{object}	response.Body{data=SummaryResponse}
//	@Router		/admin/payouts/summary [get]
func (m *Module) summary(c *gin.Context) {
	res, err := m.Service.Summary(c.Request.Context())
	reply(c, "", res, err)
}

// adminEarnings godoc
//
//	@Summary	Guide earnings (state: ready | in_escrow | released | reversed)
//	@Tags		22. Guide wallet & payouts
//	@Produce	json
//	@Security	BearerAuth
//	@Param		state		query		string	false	"Filter"
//	@Param		guide_id	query		string	false	"One guide"
//	@Param		page		query		int		false	"Page"
//	@Success	200			{object}	response.Body{data=EarningPage}
//	@Router		/admin/payouts/earnings [get]
func (m *Module) adminEarnings(c *gin.Context) {
	var guide *uuid.UUID
	if id, err := uuid.Parse(c.Query("guide_id")); err == nil {
		guide = &id
	}
	res, err := m.Service.AdminEarnings(c.Request.Context(), c.Query("state"), guide, page(c))
	reply(c, "", res, err)
}

// release godoc
//
//	@Summary	Release a finished tour's earning into the guide's wallet (payouts.review)
//	@Tags		22. Guide wallet & payouts
//	@Accept		json
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id		path		string			true	"Earning ID"	format(uuid)
//	@Param		body	body		DecisionRequest	true	"What was checked"
//	@Success	200		{object}	response.Body{data=EarningResponse}
//	@Router		/admin/payouts/earnings/{id}/release [post]
func (m *Module) release(c *gin.Context) {
	withID(c, func(id uuid.UUID) {
		var req DecisionRequest
		if !web.BindJSON(c, &req) {
			return
		}
		res, err := m.Service.Release(c.Request.Context(), web.UserID(c), id, req.Note)
		reply(c, "earning released", res, err)
	})
}

// reverse godoc
//
//	@Summary	Reverse an earning in escrow (refund / dispute) (payouts.review)
//	@Tags		22. Guide wallet & payouts
//	@Accept		json
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id		path		string			true	"Earning ID"	format(uuid)
//	@Param		body	body		DecisionRequest	true	"Reason"
//	@Success	200		{object}	response.Body{data=EarningResponse}
//	@Router		/admin/payouts/earnings/{id}/reverse [post]
func (m *Module) reverse(c *gin.Context) {
	withID(c, func(id uuid.UUID) {
		var req DecisionRequest
		if !web.BindJSON(c, &req) {
			return
		}
		res, err := m.Service.Reverse(c.Request.Context(), web.UserID(c), id, req.Note)
		reply(c, "earning reversed", res, err)
	})
}

// adminWithdrawals godoc
//
//	@Summary	Guide withdrawals (status: requested | paid | rejected | cancelled)
//	@Tags		22. Guide wallet & payouts
//	@Produce	json
//	@Security	BearerAuth
//	@Param		status	query		string	false	"Filter"
//	@Param		page	query		int		false	"Page"
//	@Success	200		{object}	response.Body{data=WithdrawalPage}
//	@Router		/admin/payouts/withdrawals [get]
func (m *Module) adminWithdrawals(c *gin.Context) {
	res, err := m.Service.AdminWithdrawals(c.Request.Context(), c.Query("status"), page(c))
	reply(c, "", res, err)
}

// reveal godoc
//
//	@Summary	Show the full payout account number of a withdrawal (payouts.pay, audited)
//	@Tags		22. Guide wallet & payouts
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id	path		string	true	"Withdrawal ID"	format(uuid)
//	@Success	200	{object}	response.Body{data=map[string]string}
//	@Router		/admin/payouts/withdrawals/{id}/account [get]
func (m *Module) reveal(c *gin.Context) {
	withID(c, func(id uuid.UUID) {
		res, err := m.Service.RevealAccount(c.Request.Context(), web.UserID(c), id)
		reply(c, "", res, err)
	})
}

// paid godoc
//
//	@Summary	Mark a withdrawal paid with the bKash / bank transaction id (payouts.pay)
//	@Tags		22. Guide wallet & payouts
//	@Accept		json
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id		path		string		true	"Withdrawal ID"	format(uuid)
//	@Param		body	body		PaidRequest	true	"Transaction id"
//	@Success	200		{object}	response.Body{data=WithdrawalResponse}
//	@Router		/admin/payouts/withdrawals/{id}/paid [post]
func (m *Module) paid(c *gin.Context) {
	withID(c, func(id uuid.UUID) {
		var req PaidRequest
		if !web.BindJSON(c, &req) {
			return
		}
		res, err := m.Service.MarkPaid(c.Request.Context(), web.UserID(c), id, req)
		reply(c, "withdrawal paid", res, err)
	})
}

// reject godoc
//
//	@Summary	Reject a withdrawal — the money returns to the guide's wallet (payouts.pay)
//	@Tags		22. Guide wallet & payouts
//	@Accept		json
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id		path		string			true	"Withdrawal ID"	format(uuid)
//	@Param		body	body		RejectRequest	true	"Reason"
//	@Success	200		{object}	response.Body{data=WithdrawalResponse}
//	@Router		/admin/payouts/withdrawals/{id}/reject [post]
func (m *Module) reject(c *gin.Context) {
	withID(c, func(id uuid.UUID) {
		var req RejectRequest
		if !web.BindJSON(c, &req) {
			return
		}
		res, err := m.Service.Reject(c.Request.Context(), web.UserID(c), id, req.Reason)
		reply(c, "withdrawal rejected", res, err)
	})
}

// wallets godoc
//
//	@Summary	All guide wallets
//	@Tags		22. Guide wallet & payouts
//	@Produce	json
//	@Security	BearerAuth
//	@Param		q		query		string	false	"Name or email"
//	@Param		page	query		int		false	"Page"
//	@Success	200		{object}	response.Body{data=WalletPage}
//	@Router		/admin/payouts/wallets [get]
func (m *Module) wallets(c *gin.Context) {
	res, err := m.Service.Wallets(c.Request.Context(), c.Query("q"), page(c))
	reply(c, "", res, err)
}

// wallet godoc
//
//	@Summary	One guide's wallet: balances, payout account, ledger with chain check, earnings, withdrawals
//	@Tags		22. Guide wallet & payouts
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id	path		string	true	"Guide user ID"	format(uuid)
//	@Success	200	{object}	response.Body{data=WalletDetail}
//	@Router		/admin/payouts/wallets/{id} [get]
func (m *Module) wallet(c *gin.Context) {
	withID(c, func(id uuid.UUID) {
		res, err := m.Service.Wallet(c.Request.Context(), id)
		reply(c, "", res, err)
	})
}

// ------------------------------------------------------------------ swagger page types
// response.Page[T] is generic and swag cannot document it, so each page is described by a named struct.

// EarningPage documents response.Page[EarningResponse] for swagger.
type EarningPage struct {
	Items []EarningResponse `json:"items"`
	Meta  response.PageMeta `json:"meta"`
}

// WithdrawalPage documents response.Page[WithdrawalResponse] for swagger.
type WithdrawalPage struct {
	Items []WithdrawalResponse `json:"items"`
	Meta  response.PageMeta    `json:"meta"`
}

// WalletPage documents response.Page[WalletRow] for swagger.
type WalletPage struct {
	Items []WalletRow       `json:"items"`
	Meta  response.PageMeta `json:"meta"`
}
