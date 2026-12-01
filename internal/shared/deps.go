// Package shared holds infrastructure dependencies passed to every module.
package shared

import (
	"cholobangladesh-server/internal/config"
	"cholobangladesh-server/internal/http/middleware"
	"cholobangladesh-server/internal/platform/captcha"
	"cholobangladesh-server/internal/platform/mailer"
	"cholobangladesh-server/internal/platform/oauth"
	"cholobangladesh-server/internal/platform/sms"
	"cholobangladesh-server/internal/platform/storage"
	"cholobangladesh-server/pkg/ratelimit"
	"cholobangladesh-server/pkg/token"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

type Deps struct {
	Config  *config.Config
	DB      *gorm.DB
	Redis   *redis.Client
	Tokens  *token.Manager
	Limiter *ratelimit.Limiter
	Captcha *captcha.Turnstile
	Mailer  *mailer.SMTP
	SMS     *sms.BulkSMSBD
	Storage *storage.Cloudinary // nil when CLOUDINARY_URL is not set
	OAuth   *oauth.Verifier

	// Notify stores inbox items and pushes live events (set by main; NopNotifier until then).
	Notify Notifier

	// Ops records staff actions (who completed / cancelled / confirmed what). Set by main.
	Ops OpsLog

	// Staff answers "what may this admin do?" (CEO / master admin / super admin permissions). Set by main.
	Staff StaffAccess

	// Coupons: booking / hotel re-check an applied coupon before payment (Impl set by main).
	Coupons *CouponHook

	// Commission: current platform commission per booking kind (finance module, set by main).
	Commission CommissionRates

	// Sessions validates access tokens against server-side state (revocation,
	// suspension). Set by main after the user module is built.
	Sessions middleware.SessionValidator
}

// Auth returns the JWT + session middleware for feature modules.
func (d *Deps) Auth() gin.HandlerFunc { return middleware.Auth(d.Tokens, d.Sessions) }

// Role names shared by every module (owned by the user module's domain).
const (
	RoleUser      = "user"
	RoleGuide     = "guide"
	RoleAdmin     = "admin"
	RoleModerator = "moderator"
	RoleHotel     = "hotel"
)
