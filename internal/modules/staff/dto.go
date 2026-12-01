package staff

import (
	"net/http"
	"time"

	"cholobangladesh-server/internal/shared"
	"cholobangladesh-server/pkg/apperror"
)

var (
	ErrNotFound      = apperror.New(http.StatusNotFound, "STAFF_NOT_FOUND", "staff member not found")
	ErrRank          = apperror.New(http.StatusForbidden, "STAFF_RANK", "you can only manage staff below your own role")
	ErrNotYourTeam   = apperror.New(http.StatusForbidden, "STAFF_NOT_YOUR_TEAM", "this staff member is not in your team")
	ErrSelf          = apperror.New(http.StatusConflict, "STAFF_SELF", "you cannot do this to your own account")
	ErrLastCEO       = apperror.New(http.StatusConflict, "STAFF_LAST_CEO", "the platform needs at least one active CEO")
	ErrHasTeam       = apperror.New(http.StatusConflict, "STAFF_HAS_TEAM", "this master admin still has super admins — move them to another master admin first")
	ErrBadManager    = apperror.New(http.StatusUnprocessableEntity, "STAFF_BAD_MANAGER", "a super admin must report to an active master admin")
	ErrCEOOnly       = apperror.New(http.StatusForbidden, "STAFF_CEO_ONLY", "only the CEO can change role permissions")
	ErrBadPermission = apperror.New(http.StatusUnprocessableEntity, "STAFF_BAD_PERMISSION", "unknown permission")
)

// ------------------------------------------------------------------ requests

type ListQuery struct {
	Role      string `form:"role" binding:"omitempty,oneof=ceo master_admin super_admin"`
	Status    string `form:"status" binding:"omitempty,oneof=active suspended"`
	ReportsTo string `form:"reports_to" binding:"omitempty,uuid"`
	Q         string `form:"q" binding:"omitempty,max=100"`
	Page      int    `form:"page" binding:"omitempty,gte=1"`
	Limit     int    `form:"limit" binding:"omitempty,gte=1,lte=100"`
}

type CreateRequest struct {
	Email     string  `json:"email" binding:"required,email,max=254" example:"admin1@cholobangladesh.com"`
	FullName  string  `json:"full_name" binding:"required,min=2,max=100" example:"Nusrat Jahan"`
	Phone     string  `json:"phone" binding:"omitempty,max=20" example:"01712345678"`
	Password  string  `json:"password" binding:"required,strong_password" example:"Secret123"`
	StaffRole string  `json:"staff_role" binding:"required,oneof=ceo master_admin super_admin" example:"super_admin"`
	ReportsTo *string `json:"reports_to" binding:"omitempty,uuid"` // master admin of a super admin
	Title     string  `json:"title" binding:"omitempty,max=80" example:"Support — Cox's Bazar"`
}

type UpdateRequest struct {
	FullName  *string `json:"full_name" binding:"omitempty,min=2,max=100"`
	Title     *string `json:"title" binding:"omitempty,max=80"`
	StaffRole *string `json:"staff_role" binding:"omitempty,oneof=ceo master_admin super_admin"`
	ReportsTo *string `json:"reports_to" binding:"omitempty,uuid"`
}

type StatusRequest struct {
	Active bool   `json:"active"`
	Reason string `json:"reason" binding:"required,min=3,max=300" example:"Left the company"`
}

type MoveTeamRequest struct {
	To string `json:"to" binding:"required,uuid"` // the master admin who takes over the team
}

type RolePermissionsRequest struct {
	Permissions []string `json:"permissions" binding:"max=100,dive,max=60"`
}

// ------------------------------------------------------------------ responses

type PersonRef struct {
	ID        string  `json:"id"`
	FullName  string  `json:"full_name"`
	Email     *string `json:"email,omitempty"`
	AvatarURL *string `json:"avatar_url,omitempty"`
	StaffRole string  `json:"staff_role,omitempty"`
}

type MemberResponse struct {
	ID          string     `json:"id"`
	FullName    string     `json:"full_name"`
	Email       *string    `json:"email,omitempty"`
	Phone       *string    `json:"phone,omitempty"`
	AvatarURL   *string    `json:"avatar_url,omitempty"`
	Username    *string    `json:"username,omitempty"`
	StaffRole   string     `json:"staff_role"`
	Title       *string    `json:"title,omitempty"`
	Status      string     `json:"status"`
	ReportsTo   *PersonRef `json:"reports_to,omitempty"`
	TeamSize    int64      `json:"team_size"`
	LastLoginAt *time.Time `json:"last_login_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	CreatedBy   *PersonRef `json:"created_by,omitempty"`
	// What the CALLER may do with this member (drives the buttons in the console).
	CanEdit   bool `json:"can_edit"`
	CanBan    bool `json:"can_ban"`
	CanDelete bool `json:"can_delete"`
}

type MeResponse struct {
	ID          string     `json:"id"`
	StaffRole   string     `json:"staff_role"`
	RoleLabel   string     `json:"role_label"`
	Title       *string    `json:"title,omitempty"`
	Permissions []string   `json:"permissions"`
	ReportsTo   *PersonRef `json:"reports_to,omitempty"`
	TeamSize    int64      `json:"team_size"`
}

type RoleResponse struct {
	Role        string   `json:"role"`
	Label       string   `json:"label"`
	Description string   `json:"description"`
	Rank        int      `json:"rank"`
	Permissions []string `json:"permissions"`
	Editable    bool     `json:"editable"` // false for the CEO (always everything)
	Members     int64    `json:"members"`
}

type RolesResponse struct {
	Modules []shared.PermissionModule `json:"modules"`
	Roles   []RoleResponse            `json:"roles"`
}

type OrgMaster struct {
	Member MemberResponse   `json:"member"`
	Team   []MemberResponse `json:"team"`
}

type OrgResponse struct {
	CEOs       []MemberResponse `json:"ceos"`
	Masters    []OrgMaster      `json:"masters"`
	Unassigned []MemberResponse `json:"unassigned"` // super admins whose master is gone (should be empty)
}

type AuditQuery struct {
	TargetID string `form:"target_id" binding:"omitempty,uuid"`
	Page     int    `form:"page" binding:"omitempty,gte=1"`
	Limit    int    `form:"limit" binding:"omitempty,gte=1,lte=100"`
}

type AuditResponse struct {
	ID        string         `json:"id"`
	Event     string         `json:"event"`
	Actor     *PersonRef     `json:"actor,omitempty"`
	Target    *PersonRef     `json:"target,omitempty"`
	Before    map[string]any `json:"before,omitempty"`
	After     map[string]any `json:"after,omitempty"`
	IPAddress *string        `json:"ip_address,omitempty"`
	CreatedAt time.Time      `json:"created_at"`
}

var roleInfo = map[shared.StaffRole][2]string{
	shared.StaffCEO:    {"CEO", "Full access to everything. Creates and manages all staff and decides what each role may do."},
	shared.StaffMaster: {"Master admin", "Runs the marketplace — guides, users, hotels and payments — and monitors the super admins in their team."},
	shared.StaffSuper:  {"Super admin", "Serves travellers, guides and hotels through chat and phone. Reports to one master admin."},
}
