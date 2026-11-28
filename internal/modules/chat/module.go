// Package chat is the direct-message module: travellers contact guides from the guide profile
// ("Contact me") before booking, and guides answer with text or gig cards to book from.
//
//	POST /conversations                     first message: traveller → guide, or guide → traveller
//	GET  /conversations/people?q=@johir     find someone to message by @username
//	GET  /people/:id                        public profile (chat headers, booking chat)
//	GET  /conversations                     my inbox (paged, ?q=, ?unread=true)
//	GET  /conversations/unread              badge counter
//	POST /conversations/delete              delete one or many conversations — for me only
//	GET  /conversations/with/:guideId       my conversation with a guide (or null)
//	GET  /conversations/:id                 one conversation
//	GET  /conversations/:id/profile         the other person's public profile (chat header)
//	GET  /conversations/:id/messages        messages (marks read)
//	POST /conversations/:id/messages        send text / gig card (guide)
//	PATCH  /conversations/:id/messages/:mid           edit my text message (15 min)
//	PUT    /conversations/:id/messages/:mid/reaction  react (one emoji per person)
//	DELETE /conversations/:id/messages/:mid/reaction  remove my reaction
//	POST /conversations/:id/read            mark read
//	GET  /guides/:id/status                 public: online, last seen, avg response time
//
// Live events (Socket.IO, user rooms): dm:new, dm:read, dm:edited, dm:reaction.
package chat

import (
	"context"
	"time"

	"cholobangladesh-server/internal/http/middleware"
	"cholobangladesh-server/internal/modules/chat/handler"
	"cholobangladesh-server/internal/modules/chat/repository"
	"cholobangladesh-server/internal/modules/chat/service"
	"cholobangladesh-server/internal/shared"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type Module struct {
	h   *handler.Handler
	svc *service.Service
	d   *shared.Deps
}

func New(d *shared.Deps) *Module {
	var mail service.Mailer
	if d.Mailer != nil {
		mail = d.Mailer
	}
	svc := service.New(repository.NewPostgres(d.DB), d.Redis, d.Notify, mail, d.Config.App.Name, d.Config.App.FrontendURL)
	return &Module{h: handler.New(svc), svc: svc, d: d}
}

// PresenceChanged is the realtime server's presence hook: contacts get a live `presence` event.
func (m *Module) PresenceChanged(ctx context.Context, userID uuid.UUID, online bool) {
	m.svc.PresenceChanged(ctx, userID, online)
}

func (m *Module) Routes(rg *gin.RouterGroup) {
	h, d := m.h, m.d
	sendLimit := middleware.RateLimit(d.Limiter, "dm", 60, time.Minute, middleware.ByUserOrIP)
	startLimit := middleware.RateLimit(d.Limiter, "dm-start", 30, time.Hour, middleware.ByUserOrIP)
	typingLimit := middleware.RateLimit(d.Limiter, "dm-typing", 40, time.Minute, middleware.ByUserOrIP)
	reportLimit := middleware.RateLimit(d.Limiter, "dm-report", 10, time.Hour, middleware.ByUserOrIP)

	searchLimit := middleware.RateLimit(d.Limiter, "dm-people", 60, time.Minute, middleware.ByUserOrIP)

	rg.GET("/guides/:id/status", h.GuideStatus)
	rg.GET("/people/:id", middleware.NoStore(), d.Auth(), h.PersonProfile)

	c := rg.Group("/conversations", middleware.NoStore(), d.Auth())
	{
		c.POST("", middleware.RequireRole(shared.RoleUser, shared.RoleGuide), startLimit, h.Start)
		c.GET("", h.List)
		c.GET("/unread", h.Unread)
		c.GET("/people", searchLimit, h.People)
		c.POST("/delete", h.Delete) // bulk "delete for me" (registered before /:id routes)
		c.GET("/with/:guideId", h.With)
		c.GET("/:id", h.Get)
		c.GET("/:id/profile", h.Profile)
		c.GET("/:id/messages", h.Messages)
		c.POST("/:id/messages", sendLimit, h.Send)
		c.PATCH("/:id/messages/:messageId", sendLimit, h.Edit)
		c.PUT("/:id/messages/:messageId/reaction", sendLimit, h.React)
		c.DELETE("/:id/messages/:messageId/reaction", sendLimit, h.Unreact)
		c.POST("/:id/read", h.Read)
		c.POST("/:id/typing", typingLimit, h.Typing)
		c.POST("/:id/block", h.Block)
		c.POST("/:id/unblock", h.Unblock)
		c.POST("/:id/report", reportLimit, h.Report)
	}
}
