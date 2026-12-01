package shared

import (
	"context"
	"slices"

	"cholobangladesh-server/internal/http/middleware"
	"cholobangladesh-server/pkg/apperror"
	"cholobangladesh-server/pkg/response"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// ============================================================================
// Staff hierarchy & permissions (owned by the staff module).
//
//	CEO ──▶ Master admins ──▶ Super admins
//	 │        (manage guides, users,     (support travellers, guides
//	 │         hotels, payments; monitor   and hotels by phone / chat)
//	 │         their super admins)
//	 └─ full access, always; the only role that edits role permissions.
//
// Every staff member signs in through the normal account system (users.role = "admin"); what they
// may do comes from staff_members + staff_role_permissions and is checked on EVERY admin route.
// An admin account without a staff record has no access at all (fail closed).
// ============================================================================

type StaffRole string

const (
	StaffCEO    StaffRole = "ceo"
	StaffMaster StaffRole = "master_admin"
	StaffSuper  StaffRole = "super_admin"
)

// Rank orders the hierarchy: you can only manage staff of a LOWER rank (the CEO manages everyone).
func (r StaffRole) Rank() int {
	switch r {
	case StaffCEO:
		return 3
	case StaffMaster:
		return 2
	case StaffSuper:
		return 1
	}
	return 0
}

func (r StaffRole) Valid() bool { return r.Rank() > 0 }

// Permission keys, grouped into admin-console modules. Add a module here and it appears in the
// CEO's permission matrix and the console menu automatically.
const (
	PermDashboard = "dashboard.view"

	PermUsersView   = "users.view"
	PermUsersManage = "users.manage" // suspend / reactivate, change tourist ↔ moderator

	PermGuidesView   = "guides.view"
	PermGuidesVerify = "guides.verify" // NID / selfie KYC decisions
	PermGigsManage   = "gigs.manage"   // gig status, gig quota

	PermHotelsView    = "hotels.view"
	PermHotelsManage  = "hotels.manage"  // approve / suspend hotels, commission, featured
	PermHotelsPayouts = "hotels.payouts" // pay hotels out

	PermBookingsView   = "bookings.view"
	PermBookingsManage = "bookings.manage" // complete / cancel guide bookings
	PermTripPlansView  = "trip_plans.view"

	PermHotelBookingsView   = "hotel_bookings.view"
	PermHotelBookingsManage = "hotel_bookings.manage" // phone-confirm with the hotel, cancel stays

	PermPaymentsView   = "payments.view"
	PermPaymentsManage = "payments.manage" // verify manual payments, refunds, payment numbers

	PermReviewsModerate = "reviews.moderate"
	PermChatSupport     = "chat.support" // write into traveller ↔ guide chats
	PermContentManage   = "content.manage"

	PermTeamView    = "team.view"    // admin team stats & activity (scoped to your team)
	PermTeamTargets = "team.targets" // set monthly targets for your team

	PermPayoutsView   = "payouts.view"   // guide wallets, earnings, withdrawals
	PermPayoutsReview = "payouts.review" // release a guide's earning after the tour (or reverse it)
	PermPayoutsPay    = "payouts.pay"    // see payout account numbers, mark withdrawals paid / rejected

	PermFinanceView       = "finance.view"       // platform commission rates, history and revenue
	PermFinanceCommission = "finance.commission" // change the platform commission (guides / hotels)

	PermCouponsView   = "coupons.view"   // see district discount coupons and their use
	PermCouponsManage = "coupons.manage" // create / edit / pause coupons, rotate codes

	PermStaffView   = "staff.view"   // see staff (scoped to your team)
	PermStaffManage = "staff.manage" // create / edit / ban / delete LOWER-ranked staff
)

type PermissionDef struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	// Sensitive permissions move money or personal documents — shown with a warning in the matrix.
	Sensitive bool `json:"sensitive,omitempty"`
}

type PermissionModule struct {
	Key         string          `json:"key"`
	Label       string          `json:"label"`
	Description string          `json:"description"`
	Permissions []PermissionDef `json:"permissions"`
}

// PermissionCatalog is the single list of everything a staff role can be allowed to do.
var PermissionCatalog = []PermissionModule{
	{Key: "overview", Label: "Overview", Description: "Admin console home and platform numbers.", Permissions: []PermissionDef{
		{Key: PermDashboard, Label: "See the dashboard"}}},
	{Key: "users", Label: "Users", Description: "Traveller and moderator accounts.", Permissions: []PermissionDef{
		{Key: PermUsersView, Label: "See users"}, {Key: PermUsersManage, Label: "Suspend / reactivate users, change roles"}}},
	{Key: "guides", Label: "Guides", Description: "Guide KYC and gigs.", Permissions: []PermissionDef{
		{Key: PermGuidesView, Label: "See guides & verifications"}, {Key: PermGuidesVerify, Label: "Approve / reject NID verification", Sensitive: true},
		{Key: PermGigsManage, Label: "Moderate gigs and gig quotas"}}},
	{Key: "hotels", Label: "Hotels", Description: "Hotel listings, commission and payouts.", Permissions: []PermissionDef{
		{Key: PermHotelsView, Label: "See hotels"}, {Key: PermHotelsManage, Label: "Approve / suspend hotels, commission, featured"},
		{Key: PermHotelsPayouts, Label: "Create hotel payouts", Sensitive: true}}},
	{Key: "bookings", Label: "Guide bookings", Description: "Tours booked with guides.", Permissions: []PermissionDef{
		{Key: PermBookingsView, Label: "See bookings"}, {Key: PermBookingsManage, Label: "Complete / cancel bookings"},
		{Key: PermTripPlansView, Label: "See trip plans"}}},
	{Key: "hotel_bookings", Label: "Hotel bookings", Description: "Hotel stays booked by travellers.", Permissions: []PermissionDef{
		{Key: PermHotelBookingsView, Label: "See hotel bookings"}, {Key: PermHotelBookingsManage, Label: "Confirm with hotels by phone, cancel stays"}}},
	{Key: "payments", Label: "Payments", Description: "Online & manual payments, refunds, payment numbers.", Permissions: []PermissionDef{
		{Key: PermPaymentsView, Label: "See payments & transactions"}, {Key: PermPaymentsManage, Label: "Verify payments, refunds, payment numbers", Sensitive: true}}},
	{Key: "support", Label: "Support", Description: "Talking to travellers, guides and hotels.", Permissions: []PermissionDef{
		{Key: PermChatSupport, Label: "Write in traveller ↔ guide chats"}, {Key: PermReviewsModerate, Label: "Hide / show reviews"}}},
	{Key: "content", Label: "Content", Description: "Destinations, places and map data.", Permissions: []PermissionDef{
		{Key: PermContentManage, Label: "Edit destinations & places"}}},
	{Key: "payouts", Label: "Guide payouts", Description: "Guide earnings (escrow until the tour ends), wallets and withdrawals.", Permissions: []PermissionDef{
		{Key: PermPayoutsView, Label: "See guide wallets & payouts"}, {Key: PermPayoutsReview, Label: "Release / reverse earnings after a tour", Sensitive: true},
		{Key: PermPayoutsPay, Label: "See payout accounts, pay / reject withdrawals", Sensitive: true}}},
	{Key: "finance", Label: "Finance", Description: "Platform commission on guide and hotel bookings, and platform revenue.", Permissions: []PermissionDef{
		{Key: PermFinanceView, Label: "See commission rates & platform revenue"}, {Key: PermFinanceCommission, Label: "Change the platform commission", Sensitive: true}}},
	{Key: "coupons", Label: "Discount coupons", Description: "District discount coupons for tours and hotel stays (funded by CholoBangladesh).", Permissions: []PermissionDef{
		{Key: PermCouponsView, Label: "See coupons & redemptions"}, {Key: PermCouponsManage, Label: "Create / edit / pause coupons", Sensitive: true}}},
	{Key: "team", Label: "Team performance", Description: "Who handled what, monthly targets.", Permissions: []PermissionDef{
		{Key: PermTeamView, Label: "See team stats & activity"}, {Key: PermTeamTargets, Label: "Set monthly targets"}}},
	{Key: "staff", Label: "Staff management", Description: "Admin accounts and the org chart.", Permissions: []PermissionDef{
		{Key: PermStaffView, Label: "See staff"}, {Key: PermStaffManage, Label: "Create / edit / ban / delete lower-ranked staff", Sensitive: true}}},
}

// KnownPermission reports whether key is in the catalog.
func KnownPermission(key string) bool {
	for _, m := range PermissionCatalog {
		for _, p := range m.Permissions {
			if p.Key == key {
				return true
			}
		}
	}
	return false
}

// AllPermissions is every key in the catalog (the CEO always has all of them).
func AllPermissions() []string {
	var out []string
	for _, m := range PermissionCatalog {
		for _, p := range m.Permissions {
			out = append(out, p.Key)
		}
	}
	return out
}

// Access is what one staff member may do right now.
type Access struct {
	UserID    uuid.UUID
	Role      StaffRole
	ReportsTo *uuid.UUID
	Perms     []string
	// Team: the staff ids this member may see in team / staff views (self + direct reports; nil = everyone).
	Team []uuid.UUID
}

func (a *Access) Has(perm string) bool {
	if a == nil {
		return false
	}
	return a.Role == StaffCEO || slices.Contains(a.Perms, perm)
}

// Sees reports whether this member may see staff member id in team / staff views.
func (a *Access) Sees(id uuid.UUID) bool {
	return a != nil && (a.Team == nil || slices.Contains(a.Team, id))
}

// StaffAccess is implemented by the staff module (cached).
type StaffAccess interface {
	Access(ctx context.Context, userID uuid.UUID) (*Access, error)
}

var ErrNoStaffAccess = apperror.New(403, "STAFF_PERMISSION_DENIED", "your admin role does not allow this action")

const ctxAccess = "staff.access"

// Perm guards an admin route: the caller must be an admin WITH a staff record holding one of perms.
// Use after Auth + RequireRole(admin).
func (d *Deps) Perm(perms ...string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if middleware.Role(c) != RoleAdmin {
			response.Fail(c, apperror.ErrForbidden)
			return
		}
		d.checkPerm(c, perms)
	}
}

// AdminPerm guards routes shared with other roles (e.g. GET /bookings/:id): only admins are checked.
func (d *Deps) AdminPerm(perms ...string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if middleware.Role(c) != RoleAdmin {
			c.Next()
			return
		}
		d.checkPerm(c, perms)
	}
}

func (d *Deps) checkPerm(c *gin.Context, perms []string) {
	if d.Staff == nil {
		response.Fail(c, ErrNoStaffAccess)
		return
	}
	a, err := d.Staff.Access(c.Request.Context(), middleware.UserID(c))
	if err != nil || a == nil {
		response.Fail(c, ErrNoStaffAccess)
		return
	}
	for _, p := range perms {
		if a.Has(p) {
			c.Set(ctxAccess, a)
			c.Next()
			return
		}
	}
	response.Fail(c, ErrNoStaffAccess)
}

// AccessOf returns the staff access a Perm / AdminPerm guard loaded for this request (nil for non-admins).
func AccessOf(c *gin.Context) *Access {
	v, _ := c.Get(ctxAccess)
	a, _ := v.(*Access)
	return a
}
