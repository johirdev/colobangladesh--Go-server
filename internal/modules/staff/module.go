package staff

import (
	"context"
	"net/http"
	"time"

	"cholobangladesh-server/internal/http/middleware"
	"cholobangladesh-server/internal/modules/user/domain"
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

func New(d *shared.Deps, acc Accounts) *Module {
	return &Module{Service: NewService(d.DB, d.Redis, acc, d.Notify), d: d}
}

// Start makes sure the platform always has an active CEO.
func (m *Module) Start(ctx context.Context) error {
	return m.Service.EnsureCEO(ctx, m.d.Config.Admin.Email)
}

// Routes: /admin/staff/* — every route is checked against the caller's staff permissions.
func (m *Module) Routes(rg *gin.RouterGroup) {
	d := m.d
	g := rg.Group("/admin/staff", middleware.NoStore(), d.Auth(), middleware.RequireRole(shared.RoleAdmin))
	view, manage := d.Perm(shared.PermStaffView), d.Perm(shared.PermStaffManage)
	sensitive := middleware.RateLimit(d.Limiter, "staff-manage", 60, time.Hour, middleware.ByUserOrIP)

	g.GET("/me", m.me)
	g.GET("", view, m.list)
	g.GET("/org", view, m.org)
	g.GET("/roles", view, m.roles)
	g.PUT("/roles/:role", view, sensitive, m.setRole) // CEO only (checked in the service)
	g.GET("/audit", view, m.audit)
	g.GET("/:id", view, m.get)
	g.POST("", manage, sensitive, m.create)
	g.PATCH("/:id", manage, sensitive, m.update)
	g.PATCH("/:id/status", manage, sensitive, m.status)
	g.POST("/:id/move-team", manage, sensitive, m.moveTeam)
	g.DELETE("/:id", manage, sensitive, m.remove)
}

func reply(c *gin.Context, status int, msg string, data any, err error) {
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OK(c, status, msg, data)
}

func meta(c *gin.Context) domain.RequestMeta {
	return domain.RequestMeta{IP: c.ClientIP(), UserAgent: c.Request.UserAgent()}
}

func withID(c *gin.Context, fn func(id uuid.UUID)) {
	if id, ok := web.UUIDParam(c, "id"); ok {
		fn(id)
	}
}

// me godoc
//
//	@Summary	My staff role, permissions and manager (drives the admin console menu)
//	@Tags		19. Admin · Staff & roles
//	@Produce	json
//	@Security	BearerAuth
//	@Success	200	{object}	response.Body{data=MeResponse}
//	@Router		/admin/staff/me [get]
func (m *Module) me(c *gin.Context) {
	a, err := m.Service.Access(c.Request.Context(), web.UserID(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	res, err := m.Service.Me(c.Request.Context(), a)
	reply(c, http.StatusOK, "", res, err)
}

// list godoc
//
//	@Summary	Staff members (scoped: master admins see their team)
//	@Tags		19. Admin · Staff & roles
//	@Produce	json
//	@Security	BearerAuth
//	@Param		query	query		ListQuery	false	"Filters"
//	@Success	200		{object}	response.Body{data=MemberPage}
//	@Router		/admin/staff [get]
func (m *Module) list(c *gin.Context) {
	var q ListQuery
	if !web.BindQuery(c, &q) {
		return
	}
	res, err := m.Service.List(c.Request.Context(), shared.AccessOf(c), q)
	reply(c, http.StatusOK, "", res, err)
}

// org godoc
//
//	@Summary	Org chart: CEO → master admins → super admins
//	@Tags		19. Admin · Staff & roles
//	@Produce	json
//	@Security	BearerAuth
//	@Success	200	{object}	response.Body{data=OrgResponse}
//	@Router		/admin/staff/org [get]
func (m *Module) org(c *gin.Context) {
	res, err := m.Service.Org(c.Request.Context(), shared.AccessOf(c))
	reply(c, http.StatusOK, "", res, err)
}

// get godoc
//
//	@Summary	One staff member
//	@Tags		19. Admin · Staff & roles
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id	path		string	true	"Staff user ID"	format(uuid)
//	@Success	200	{object}	response.Body{data=MemberResponse}
//	@Router		/admin/staff/{id} [get]
func (m *Module) get(c *gin.Context) {
	withID(c, func(id uuid.UUID) {
		res, err := m.Service.Get(c.Request.Context(), shared.AccessOf(c), id)
		reply(c, http.StatusOK, "", res, err)
	})
}

// create godoc
//
//	@Summary		Create a staff member (CEO: any role; master admin: super admins in their team)
//	@Tags			19. Admin · Staff & roles
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			body	body		CreateRequest	true	"New staff member"
//	@Success		201		{object}	response.Body{data=MemberResponse}
//	@Router			/admin/staff [post]
func (m *Module) create(c *gin.Context) {
	var req CreateRequest
	if !web.BindJSON(c, &req) {
		return
	}
	res, err := m.Service.Create(c.Request.Context(), shared.AccessOf(c), req, meta(c))
	reply(c, http.StatusCreated, "staff member created", res, err)
}

// update godoc
//
//	@Summary	Edit a staff member (name, title, role, manager)
//	@Tags		19. Admin · Staff & roles
//	@Accept		json
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id		path		string			true	"Staff user ID"	format(uuid)
//	@Param		body	body		UpdateRequest	true	"Changes"
//	@Success	200		{object}	response.Body{data=MemberResponse}
//	@Router		/admin/staff/{id} [patch]
func (m *Module) update(c *gin.Context) {
	withID(c, func(id uuid.UUID) {
		var req UpdateRequest
		if !web.BindJSON(c, &req) {
			return
		}
		res, err := m.Service.Update(c.Request.Context(), shared.AccessOf(c), id, req, meta(c))
		reply(c, http.StatusOK, "staff member updated", res, err)
	})
}

// status godoc
//
//	@Summary	Ban (suspend + sign out everywhere) or re-activate a staff member
//	@Tags		19. Admin · Staff & roles
//	@Accept		json
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id		path		string			true	"Staff user ID"	format(uuid)
//	@Param		body	body		StatusRequest	true	"Active + reason"
//	@Success	200		{object}	response.Body{data=MemberResponse}
//	@Router		/admin/staff/{id}/status [patch]
func (m *Module) status(c *gin.Context) {
	withID(c, func(id uuid.UUID) {
		var req StatusRequest
		if !web.BindJSON(c, &req) {
			return
		}
		res, err := m.Service.SetStatus(c.Request.Context(), shared.AccessOf(c), id, req, meta(c))
		reply(c, http.StatusOK, "status updated", res, err)
	})
}

// moveTeam godoc
//
//	@Summary	Move all super admins of a master admin to another master admin (CEO)
//	@Tags		19. Admin · Staff & roles
//	@Accept		json
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id		path		string			true	"Current master admin ID"	format(uuid)
//	@Param		body	body		MoveTeamRequest	true	"New master admin"
//	@Success	200		{object}	response.Body{data=map[string]int64}
//	@Router		/admin/staff/{id}/move-team [post]
func (m *Module) moveTeam(c *gin.Context) {
	withID(c, func(id uuid.UUID) {
		var req MoveTeamRequest
		if !web.BindJSON(c, &req) {
			return
		}
		n, err := m.Service.MoveTeam(c.Request.Context(), shared.AccessOf(c), id, req, meta(c))
		reply(c, http.StatusOK, "team moved", map[string]int64{"moved": n}, err)
	})
}

// remove godoc
//
//	@Summary	Delete a staff member (account is soft-deleted and signed out; history is kept)
//	@Tags		19. Admin · Staff & roles
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id	path		string	true	"Staff user ID"	format(uuid)
//	@Success	200	{object}	response.Body
//	@Router		/admin/staff/{id} [delete]
func (m *Module) remove(c *gin.Context) {
	withID(c, func(id uuid.UUID) {
		err := m.Service.Delete(c.Request.Context(), shared.AccessOf(c), id, meta(c))
		reply(c, http.StatusOK, "staff member deleted", nil, err)
	})
}

// roles godoc
//
//	@Summary	Roles and their permissions (+ the permission catalog by module)
//	@Tags		19. Admin · Staff & roles
//	@Produce	json
//	@Security	BearerAuth
//	@Success	200	{object}	response.Body{data=RolesResponse}
//	@Router		/admin/staff/roles [get]
func (m *Module) roles(c *gin.Context) {
	res, err := m.Service.Roles(c.Request.Context())
	reply(c, http.StatusOK, "", res, err)
}

// setRole godoc
//
//	@Summary	Replace a role's permissions (CEO only; master_admin / super_admin)
//	@Tags		19. Admin · Staff & roles
//	@Accept		json
//	@Produce	json
//	@Security	BearerAuth
//	@Param		role	path		string					true	"master_admin | super_admin"
//	@Param		body	body		RolePermissionsRequest	true	"Permission keys"
//	@Success	200		{object}	response.Body{data=RolesResponse}
//	@Router		/admin/staff/roles/{role} [put]
func (m *Module) setRole(c *gin.Context) {
	var req RolePermissionsRequest
	if !web.BindJSON(c, &req) {
		return
	}
	res, err := m.Service.SetRolePermissions(c.Request.Context(), shared.AccessOf(c), c.Param("role"), req, meta(c))
	reply(c, http.StatusOK, "permissions saved", res, err)
}

// audit godoc
//
//	@Summary	Staff audit log (who created / changed / banned / deleted whom)
//	@Tags		19. Admin · Staff & roles
//	@Produce	json
//	@Security	BearerAuth
//	@Param		query	query		AuditQuery	false	"Filters"
//	@Success	200		{object}	response.Body{data=AuditPage}
//	@Router		/admin/staff/audit [get]
func (m *Module) audit(c *gin.Context) {
	var q AuditQuery
	if !web.BindQuery(c, &q) {
		return
	}
	res, err := m.Service.Audit(c.Request.Context(), shared.AccessOf(c), q)
	reply(c, http.StatusOK, "", res, err)
}

// ------------------------------------------------------------------ swagger page types
// response.Page[T] is generic and swag cannot document it, so each page is described by a named struct.

// MemberPage documents response.Page[MemberResponse] for swagger.
type MemberPage struct {
	Items []MemberResponse  `json:"items"`
	Meta  response.PageMeta `json:"meta"`
}

// AuditPage documents response.Page[AuditResponse] for swagger.
type AuditPage struct {
	Items []AuditResponse   `json:"items"`
	Meta  response.PageMeta `json:"meta"`
}
