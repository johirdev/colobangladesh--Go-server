package finance

import (
	"context"
	"net/http"
	"time"

	"cholobangladesh-server/internal/http/middleware"
	"cholobangladesh-server/internal/shared"
	"cholobangladesh-server/internal/shared/web"
	"cholobangladesh-server/pkg/response"

	"github.com/gin-gonic/gin"
)

type Module struct {
	Service *Service
	d       *shared.Deps
}

func New(d *shared.Deps) *Module {
	return &Module{Service: NewService(d.DB, DeriveKey(d.Config.Security.DataEncryptionKey), d.Ops), d: d}
}

// Start writes the signed platform defaults (guide 20 %, hotel 10 %) the first time.
func (m *Module) Start(ctx context.Context) error { return m.Service.EnsureDefaults(ctx) }

func (m *Module) Routes(rg *gin.RouterGroup) {
	d := m.d
	g := rg.Group("/admin/finance", middleware.NoStore(), d.Auth(), middleware.RequireRole(shared.RoleAdmin))
	view := d.Perm(shared.PermFinanceView, shared.PermFinanceCommission)
	change := d.Perm(shared.PermFinanceCommission)
	limit := middleware.RateLimit(d.Limiter, "commission-change", 20, time.Hour, middleware.ByUserOrIP)
	g.GET("/commission", view, m.rates)
	g.PUT("/commission/:kind", change, limit, m.setRate)
	g.GET("/revenue", view, m.revenue)
}

func reply(c *gin.Context, msg string, data any, err error) {
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OK(c, http.StatusOK, msg, data)
}

// rates godoc
//
//	@Summary	Platform commission: current rates (guide / hotel) and their signed history
//	@Tags		21. Finance
//	@Produce	json
//	@Security	BearerAuth
//	@Success	200	{object}	response.Body{data=RatesResponse}
//	@Router		/admin/finance/commission [get]
func (m *Module) rates(c *gin.Context) {
	res, err := m.Service.Rates(c.Request.Context())
	reply(c, "", res, err)
}

// setRate godoc
//
//	@Summary		Change the platform commission (finance.commission — CEO by default)
//	@Description	Appends a new signed rate. Guide bookings use it from their next confirmed payment; for hotels it
//	@Description	also moves every hotel without its own negotiated rate (their next booking requests).
//	@Tags			21. Finance
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			kind	path		string			true	"guide | hotel"
//	@Param			body	body		SetRateRequest	true	"New percent + reason"
//	@Success		200		{object}	response.Body{data=RatesResponse}
//	@Router			/admin/finance/commission/{kind} [put]
func (m *Module) setRate(c *gin.Context) {
	var req SetRateRequest
	if !web.BindJSON(c, &req) {
		return
	}
	res, err := m.Service.SetRate(c.Request.Context(), web.UserID(c), c.Param("kind"), req)
	reply(c, "commission updated", res, err)
}

// revenue godoc
//
//	@Summary	Platform revenue from commission (month + all time)
//	@Tags		21. Finance
//	@Produce	json
//	@Security	BearerAuth
//	@Param		month	query		string	false	"YYYY-MM (default: this month)"
//	@Success	200		{object}	response.Body{data=RevenueResponse}
//	@Router		/admin/finance/revenue [get]
func (m *Module) revenue(c *gin.Context) {
	res, err := m.Service.Revenue(c.Request.Context(), c.Query("month"))
	reply(c, "", res, err)
}
