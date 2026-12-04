// Package group is the group-chat module: travellers plan trips together in traveller groups, guides
// talk in guide groups (e.g. all Cox's Bazar guides). 1–200 members; owner / admins / members.
//
//	POST   /groups                                   create (name + members)
//	GET    /groups                                   my groups (paged, ?q=)
//	GET    /groups/unread                            badge counter
//	GET    /groups/:id                               group + members
//	PATCH  /groups/:id                               rename (admins)
//	DELETE /groups/:id                               delete (owner)
//	PUT    /groups/:id/photo · DELETE                group photo (admins)
//	PUT    /groups/:id/mute                          mute for me
//	POST   /groups/:id/leave                         leave
//	POST   /groups/:id/members                       add (admins)
//	PATCH  /groups/:id/members/:userId               make / remove admin
//	DELETE /groups/:id/members/:userId               remove (admins)
//	GET    /groups/:id/messages · POST               history / send
//	PATCH  /groups/:id/messages/:messageId · DELETE  edit (15 min) / remove
//	PUT    /groups/:id/messages/:messageId/pin · DELETE   pin / unpin (admins)
//	PUT    /groups/:id/messages/:messageId/reaction · DELETE   emoji reaction (👍 ❤️ 😂 😮 😢 🙏)
//	GET    /groups/:id/pins                          pinned messages
//	POST   /groups/:id/read · /typing
//
// Live events (Socket.IO, user rooms): group:new, group:message, group:reaction, group:updated, group:removed, group:typing.
package group

import (
	"time"

	"cholobangladesh-server/internal/http/middleware"
	"cholobangladesh-server/internal/modules/group/handler"
	"cholobangladesh-server/internal/modules/group/repository"
	"cholobangladesh-server/internal/modules/group/service"
	"cholobangladesh-server/internal/shared"

	"github.com/gin-gonic/gin"
)

type Module struct {
	h *handler.Handler
	d *shared.Deps
}

func New(d *shared.Deps) *Module {
	svc := service.New(repository.NewPostgres(d.DB), d.Redis, d.Notify, d.Storage, d.Config.Security.MaxUploadBytes)
	return &Module{h: handler.New(svc), d: d}
}

func (m *Module) Routes(rg *gin.RouterGroup) {
	h, d := m.h, m.d
	sendLimit := middleware.RateLimit(d.Limiter, "grp-send", 60, time.Minute, middleware.ByUserOrIP)
	createLimit := middleware.RateLimit(d.Limiter, "grp-create", 20, time.Hour, middleware.ByUserOrIP)
	manageLimit := middleware.RateLimit(d.Limiter, "grp-manage", 120, time.Hour, middleware.ByUserOrIP)
	typingLimit := middleware.RateLimit(d.Limiter, "grp-typing", 40, time.Minute, middleware.ByUserOrIP)

	g := rg.Group("/groups", middleware.NoStore(), d.Auth(), middleware.RequireRole(shared.RoleUser, shared.RoleGuide))
	{
		g.POST("", createLimit, h.Create)
		g.GET("", h.List)
		g.GET("/unread", h.Unread)
		g.GET("/:id", h.Get)
		g.PATCH("/:id", manageLimit, h.Rename)
		g.DELETE("/:id", h.Delete)
		g.PUT("/:id/photo", manageLimit, h.UploadPhoto)
		g.DELETE("/:id/photo", manageLimit, h.DeletePhoto)
		g.PUT("/:id/mute", h.Mute)
		g.POST("/:id/leave", h.Leave)
		g.POST("/:id/members", manageLimit, h.AddMembers)
		g.PATCH("/:id/members/:userId", manageLimit, h.SetRole)
		g.DELETE("/:id/members/:userId", manageLimit, h.RemoveMember)
		g.GET("/:id/messages", h.Messages)
		g.POST("/:id/messages", sendLimit, h.Send)
		g.PATCH("/:id/messages/:messageId", sendLimit, h.Edit)
		g.DELETE("/:id/messages/:messageId", sendLimit, h.Unsend)
		g.PUT("/:id/messages/:messageId/pin", manageLimit, h.Pin)
		g.DELETE("/:id/messages/:messageId/pin", manageLimit, h.Unpin)
		g.PUT("/:id/messages/:messageId/reaction", sendLimit, h.React)
		g.DELETE("/:id/messages/:messageId/reaction", sendLimit, h.Unreact)
		g.GET("/:id/pins", h.Pins)
		g.POST("/:id/read", h.Read)
		g.POST("/:id/typing", typingLimit, h.Typing)
	}
}
