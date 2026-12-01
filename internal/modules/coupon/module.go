package coupon

import (
	"net/http"
	"strconv"
	"time"

	"cholobangladesh-server/internal/http/middleware"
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

// New wires the coupon module to the two kinds of bookings it can discount.
func New(d *shared.Deps, guide, hotel shared.CouponTargets) *Module {
	svc := NewService(d.DB, d.Redis, d.Config.Security.DataEncryptionKey,
		map[string]shared.CouponTargets{shared.CouponGuide: guide, shared.CouponHotel: hotel}, d.Ops)
	return &Module{Service: svc, d: d}
}

func (m *Module) Routes(rg *gin.RouterGroup) {
	d := m.d
	auth := d.Auth()

	// traveller: apply / remove a code on their own unpaid booking (rate-limited against guessing)
	applyLimit := middleware.RateLimit(d.Limiter, "coupon-apply", 20, 10*time.Minute, middleware.ByUserOrIP)
	t := rg.Group("/coupons", middleware.NoStore(), auth, middleware.RequireRole(shared.RoleUser), applyLimit)
	t.POST("/apply", m.apply)
	t.POST("/remove", m.remove)

	// staff: CEO by default; other roles only if the CEO grants coupons.view / coupons.manage
	adm := rg.Group("/admin/coupons", middleware.NoStore(), auth, middleware.RequireRole(shared.RoleAdmin))
	view, manage := d.Perm(shared.PermCouponsView, shared.PermCouponsManage), d.Perm(shared.PermCouponsManage)
	sensitive := middleware.RateLimit(d.Limiter, "coupon-admin", 120, time.Hour, middleware.ByUserOrIP)
	adm.GET("", view, m.list)
	adm.GET("/:id", view, m.get)
	adm.GET("/:id/redemptions", view, m.redemptions)
	adm.POST("", manage, sensitive, m.create)
	adm.PATCH("/:id", manage, sensitive, m.update)
	adm.POST("/:id/rotate", manage, sensitive, m.rotate)
	adm.DELETE("/:id", manage, sensitive, m.remove2)
}

func reply(c *gin.Context, status int, msg string, data any, err error) {
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OK(c, status, msg, data)
}

func withID(c *gin.Context, fn func(uuid.UUID)) {
	if id, ok := web.UUIDParam(c, "id"); ok {
		fn(id)
	}
}

// apply godoc
//
//	@Summary		Apply a district discount coupon to my unpaid booking
//	@Description	The server checks the code, the district, the time window and the limits, then writes the
//	@Description	discount onto the booking. It is checked again right before payment.
//	@Tags			20. Coupons
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			body	body		ApplyRequest	true	"Code + booking"
//	@Success		200		{object}	response.Body{data=Quote}
//	@Router			/coupons/apply [post]
func (m *Module) apply(c *gin.Context) {
	var req ApplyRequest
	if !web.BindJSON(c, &req) {
		return
	}
	res, err := m.Service.Apply(c.Request.Context(), web.UserID(c), req, c.ClientIP())
	reply(c, http.StatusOK, "coupon applied", res, err)
}

// remove godoc
//
//	@Summary	Remove the coupon from my unpaid booking (price is restored)
//	@Tags		20. Coupons
//	@Accept		json
//	@Produce	json
//	@Security	BearerAuth
//	@Param		body	body		RemoveRequest	true	"Booking"
//	@Success	200		{object}	response.Body
//	@Router		/coupons/remove [post]
func (m *Module) remove(c *gin.Context) {
	var req RemoveRequest
	if !web.BindJSON(c, &req) {
		return
	}
	err := m.Service.Remove(c.Request.Context(), web.UserID(c), req)
	reply(c, http.StatusOK, "coupon removed", nil, err)
}

// list godoc
//
//	@Summary	Discount coupons with usage (coupons.view)
//	@Tags		20. Coupons
//	@Produce	json
//	@Security	BearerAuth
//	@Param		query	query		ListQuery	false	"Filters"
//	@Success	200		{object}	response.Body{data=CouponPage}
//	@Router		/admin/coupons [get]
func (m *Module) list(c *gin.Context) {
	var q ListQuery
	if !web.BindQuery(c, &q) {
		return
	}
	res, err := m.Service.List(c.Request.Context(), q)
	reply(c, http.StatusOK, "", res, err)
}

// get godoc
//
//	@Summary	One coupon (coupons.view)
//	@Tags		20. Coupons
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id	path		string	true	"Coupon ID"	format(uuid)
//	@Success	200	{object}	response.Body{data=CouponResponse}
//	@Router		/admin/coupons/{id} [get]
func (m *Module) get(c *gin.Context) {
	withID(c, func(id uuid.UUID) {
		res, err := m.Service.Get(c.Request.Context(), id)
		reply(c, http.StatusOK, "", res, err)
	})
}

// redemptions godoc
//
//	@Summary	Bookings that used this coupon (coupons.view)
//	@Tags		20. Coupons
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id		path		string	true	"Coupon ID"	format(uuid)
//	@Param		page	query		int		false	"Page"
//	@Success	200		{object}	response.Body{data=RedemptionPage}
//	@Router		/admin/coupons/{id}/redemptions [get]
func (m *Module) redemptions(c *gin.Context) {
	withID(c, func(id uuid.UUID) {
		page, _ := strconv.Atoi(c.Query("page"))
		res, err := m.Service.Redemptions(c.Request.Context(), id, page)
		reply(c, http.StatusOK, "", res, err)
	})
}

// create godoc
//
//	@Summary		Create a district coupon (coupons.manage) — the plain code is returned ONCE
//	@Tags			20. Coupons
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			body	body		CouponRequest	true	"Coupon"
//	@Success		201		{object}	response.Body{data=CreatedResponse}
//	@Router			/admin/coupons [post]
func (m *Module) create(c *gin.Context) {
	var req CouponRequest
	if !web.BindJSON(c, &req) {
		return
	}
	res, err := m.Service.Create(c.Request.Context(), web.UserID(c), req)
	reply(c, http.StatusCreated, "coupon created", res, err)
}

// update godoc
//
//	@Summary	Edit / pause / resume a coupon (coupons.manage)
//	@Tags		20. Coupons
//	@Accept		json
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id		path		string			true	"Coupon ID"	format(uuid)
//	@Param		body	body		UpdateRequest	true	"Changes"
//	@Success	200		{object}	response.Body{data=CouponResponse}
//	@Router		/admin/coupons/{id} [patch]
func (m *Module) update(c *gin.Context) {
	withID(c, func(id uuid.UUID) {
		var req UpdateRequest
		if !web.BindJSON(c, &req) {
			return
		}
		res, err := m.Service.Update(c.Request.Context(), web.UserID(c), id, req)
		reply(c, http.StatusOK, "coupon updated", res, err)
	})
}

// rotate godoc
//
//	@Summary	Give a coupon a new code (old code stops at once; new code returned ONCE)
//	@Tags		20. Coupons
//	@Accept		json
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id		path		string				true	"Coupon ID"	format(uuid)
//	@Param		body	body		map[string]string	false	"{\"code\": \"optional custom code\"}"
//	@Success	200		{object}	response.Body{data=CreatedResponse}
//	@Router		/admin/coupons/{id}/rotate [post]
func (m *Module) rotate(c *gin.Context) {
	withID(c, func(id uuid.UUID) {
		var req struct {
			Code string `json:"code" binding:"omitempty,min=4,max=32"`
		}
		if c.Request.ContentLength > 0 && !web.BindJSON(c, &req) {
			return
		}
		res, err := m.Service.Rotate(c.Request.Context(), web.UserID(c), id, req.Code)
		reply(c, http.StatusOK, "new code created", res, err)
	})
}

// remove2 godoc
//
//	@Summary	Delete a coupon (coupons.manage)
//	@Tags		20. Coupons
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id	path		string	true	"Coupon ID"	format(uuid)
//	@Success	200	{object}	response.Body
//	@Router		/admin/coupons/{id} [delete]
func (m *Module) remove2(c *gin.Context) {
	withID(c, func(id uuid.UUID) {
		reply(c, http.StatusOK, "coupon deleted", nil, m.Service.Delete(c.Request.Context(), web.UserID(c), id))
	})
}

// ------------------------------------------------------------------ swagger page types
// response.Page[T] is generic and swag cannot document it, so each page is described by a named struct.

// CouponPage documents response.Page[CouponResponse] for swagger.
type CouponPage struct {
	Items []CouponResponse  `json:"items"`
	Meta  response.PageMeta `json:"meta"`
}

// RedemptionPage documents response.Page[RedemptionResponse] for swagger.
type RedemptionPage struct {
	Items []RedemptionResponse `json:"items"`
	Meta  response.PageMeta    `json:"meta"`
}
