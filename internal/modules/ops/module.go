package ops

import (
	"net/http"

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

func New(d *shared.Deps) *Module { return &Module{Service: NewService(d.DB), d: d} }

func (m *Module) Routes(rg *gin.RouterGroup) {
	adm := rg.Group("/admin/ops", middleware.NoStore(), m.d.Auth(), middleware.RequireRole(shared.RoleAdmin))
	adm.GET("/actions", m.d.Perm(shared.PermTeamView, shared.PermBookingsView, shared.PermHotelBookingsView), m.actions)
	adm.GET("/team", m.d.Perm(shared.PermTeamView), m.team)
	adm.PUT("/team/:id/target", m.d.Perm(shared.PermTeamTargets), m.setTarget)
}

func reply(c *gin.Context, msg string, data any, err error) {
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OK(c, http.StatusOK, msg, data)
}

// actions godoc
//
//	@Summary	Staff activity log (who completed / cancelled / confirmed what)
//	@Tags		18. Admin · Marketplace
//	@Produce	json
//	@Security	BearerAuth
//	@Param		query	query		ActionQuery	false	"Filters"
//	@Success	200		{object}	response.Body{data=ActionPage}
//	@Router		/admin/ops/actions [get]
func (m *Module) actions(c *gin.Context) {
	var q ActionQuery
	if !web.BindQuery(c, &q) {
		return
	}
	res, err := m.Service.Actions(c.Request.Context(), shared.AccessOf(c), q)
	reply(c, "", res, err)
}

// team godoc
//
//	@Summary	Admin team: this month's work per admin vs. their targets
//	@Tags		18. Admin · Marketplace
//	@Produce	json
//	@Security	BearerAuth
//	@Param		month	query		string	false	"YYYY-MM (default: this month, Dhaka time)"
//	@Success	200		{object}	response.Body{data=TeamResponse}
//	@Router		/admin/ops/team [get]
func (m *Module) team(c *gin.Context) {
	var q struct {
		Month string `form:"month" binding:"omitempty,datetime=2006-01"`
	}
	if !web.BindQuery(c, &q) {
		return
	}
	res, err := m.Service.Team(c.Request.Context(), shared.AccessOf(c), q.Month)
	reply(c, "", res, err)
}

// setTarget godoc
//
//	@Summary	Set an admin's monthly targets
//	@Tags		18. Admin · Marketplace
//	@Accept		json
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id		path		string			true	"Admin user ID"	format(uuid)
//	@Param		body	body		TargetRequest	true	"Targets"
//	@Success	200		{object}	response.Body{data=Target}
//	@Router		/admin/ops/team/{id}/target [put]
func (m *Module) setTarget(c *gin.Context) {
	id, ok := web.UUIDParam(c, "id")
	if !ok {
		return
	}
	var req TargetRequest
	if !web.BindJSON(c, &req) {
		return
	}
	res, err := m.Service.SetTarget(c.Request.Context(), shared.AccessOf(c), id, req)
	reply(c, "targets saved", res, err)
}

// ------------------------------------------------------------------ swagger page types
// response.Page[T] is generic and swag cannot document it, so each page is described by a named struct.

// ActionPage documents response.Page[ActionResponse] for swagger.
type ActionPage struct {
	Items []ActionResponse  `json:"items"`
	Meta  response.PageMeta `json:"meta"`
}
