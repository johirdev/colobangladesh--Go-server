// Package staff is the management module: the staff hierarchy (CEO → master admins → super admins),
// role permissions and the staff audit log. Every admin route asks Access() what the caller may do.
//
// Hierarchy rules (enforced here, never only in the UI):
//   - you manage only staff of a LOWER rank; the CEO manages everyone (other CEOs included)
//   - a master admin manages only the super admins who report to them (if granted staff.manage)
//   - a super admin always reports to one active master admin
//   - nobody bans / deletes / demotes themselves; the last active CEO cannot be removed
//   - a master admin with a team cannot be removed or demoted before the team is moved
//   - only the CEO edits role permissions; the CEO itself always has every permission
package staff

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"cholobangladesh-server/internal/modules/user/domain"
	usersvc "cholobangladesh-server/internal/modules/user/service"
	"cholobangladesh-server/internal/shared"
	"cholobangladesh-server/pkg/response"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

// Accounts is the user module's staff-login API (passwords, sessions, ban, delete).
type Accounts interface {
	CreateStaffAccount(ctx context.Context, actorID uuid.UUID, in usersvc.StaffAccountInput, meta domain.RequestMeta) (uuid.UUID, error)
	SetStaffAccountActive(ctx context.Context, actorID, id uuid.UUID, active bool, reason string, meta domain.RequestMeta) error
	DeleteStaffAccount(ctx context.Context, actorID, id uuid.UUID, meta domain.RequestMeta) error
	UpdateStaffName(ctx context.Context, id uuid.UUID, fullName string) error
}

type Service struct {
	db     *gorm.DB
	rdb    *redis.Client
	acc    Accounts
	notify shared.Notifier
}

func NewService(db *gorm.DB, rdb *redis.Client, acc Accounts, n shared.Notifier) *Service {
	if n == nil {
		n = shared.NopNotifier{}
	}
	return &Service{db: db, rdb: rdb, acc: acc, notify: n}
}

var _ shared.StaffAccess = (*Service)(nil)

// ------------------------------------------------------------------ rows

type memberRow struct {
	UserID    uuid.UUID  `gorm:"type:uuid;primaryKey"`
	StaffRole string     `gorm:"column:staff_role"`
	ReportsTo *uuid.UUID `gorm:"type:uuid"`
	Title     *string
	CreatedBy *uuid.UUID `gorm:"type:uuid"`
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (memberRow) TableName() string { return "staff_members" }

type auditRow struct {
	ID        uuid.UUID  `gorm:"type:uuid;primaryKey"`
	ActorID   *uuid.UUID `gorm:"type:uuid"`
	TargetID  *uuid.UUID `gorm:"type:uuid"`
	Event     string
	Before    []byte `gorm:"type:jsonb"`
	After     []byte `gorm:"type:jsonb"`
	IPAddress *string
	UserAgent *string
	CreatedAt time.Time
}

func (auditRow) TableName() string { return "staff_audit_log" }

// view = staff_members ⨝ users ⨝ user_profiles
type view struct {
	UserID      uuid.UUID
	StaffRole   string
	ReportsTo   *uuid.UUID
	Title       *string
	CreatedBy   *uuid.UUID
	CreatedAt   time.Time
	Email       *string
	Phone       *string
	Username    *string
	Status      string
	LastLoginAt *time.Time
	FullName    *string
	AvatarURL   *string
	TeamSize    int64
}

const viewCols = `s.user_id, s.staff_role, s.reports_to, s.title, s.created_by, s.created_at,
	u.email, u.phone, u.username, u.status, u.last_login_at, p.full_name, p.avatar_url,
	(SELECT COUNT(*) FROM staff_members t JOIN users tu ON tu.id = t.user_id AND tu.deleted_at IS NULL WHERE t.reports_to = s.user_id) AS team_size`

func (s *Service) views(ctx context.Context) *gorm.DB {
	return s.db.WithContext(ctx).Table("staff_members s").Select(viewCols).
		Joins("JOIN users u ON u.id = s.user_id AND u.deleted_at IS NULL AND u.role = 'admin'").
		Joins("LEFT JOIN user_profiles p ON p.user_id = s.user_id")
}

func (s *Service) view(ctx context.Context, id uuid.UUID) (*view, error) {
	var v view
	err := s.views(ctx).Where("s.user_id = ?", id).Take(&v).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	return &v, err
}

// ================================================================== access (hot path, cached)

const accessTTL = 60 * time.Second

type cachedAccess struct {
	Role      shared.StaffRole `json:"r"`
	ReportsTo *uuid.UUID       `json:"m,omitempty"`
	Perms     []string         `json:"p"`
	Team      []uuid.UUID      `json:"t,omitempty"`
	All       bool             `json:"a,omitempty"`
}

func accessKey(id uuid.UUID) string { return "staff:access:" + id.String() }

// Access: what this admin may do right now. No active staff record → error (fail closed).
func (s *Service) Access(ctx context.Context, userID uuid.UUID) (*shared.Access, error) {
	if s.rdb != nil {
		if raw, err := s.rdb.Get(ctx, accessKey(userID)).Bytes(); err == nil {
			var c cachedAccess
			if json.Unmarshal(raw, &c) == nil {
				return c.access(userID), nil
			}
		}
	}
	var m struct {
		StaffRole string
		ReportsTo *uuid.UUID
	}
	err := s.db.WithContext(ctx).Table("staff_members s").Select("s.staff_role, s.reports_to").
		Joins("JOIN users u ON u.id = s.user_id").
		Where("s.user_id = ? AND u.role = 'admin' AND u.status = 'active' AND u.deleted_at IS NULL", userID).Take(&m).Error
	if err != nil {
		return nil, shared.ErrNoStaffAccess
	}
	c := cachedAccess{Role: shared.StaffRole(m.StaffRole), ReportsTo: m.ReportsTo}
	switch c.Role {
	case shared.StaffCEO:
		c.Perms, c.All = shared.AllPermissions(), true
	default:
		var perms []string
		if err := s.db.WithContext(ctx).Table("staff_role_permissions").Where("staff_role = ?", m.StaffRole).
			Pluck("permission", &perms).Error; err != nil {
			return nil, err
		}
		for _, p := range perms {
			if shared.KnownPermission(p) {
				c.Perms = append(c.Perms, p)
			}
		}
		c.Team = []uuid.UUID{userID}
		if c.Role == shared.StaffMaster {
			var reports []uuid.UUID
			if err := s.db.WithContext(ctx).Table("staff_members").Where("reports_to = ?", userID).Pluck("user_id", &reports).Error; err != nil {
				return nil, err
			}
			c.Team = append(c.Team, reports...)
		}
	}
	if s.rdb != nil {
		if b, err := json.Marshal(c); err == nil {
			s.rdb.Set(ctx, accessKey(userID), b, accessTTL)
		}
	}
	return c.access(userID), nil
}

func (c cachedAccess) access(id uuid.UUID) *shared.Access {
	a := &shared.Access{UserID: id, Role: c.Role, ReportsTo: c.ReportsTo, Perms: c.Perms, Team: c.Team}
	if c.All {
		a.Team = nil
	}
	return a
}

// forget drops cached access for these staff (and their managers, whose team lists change).
func (s *Service) forget(ctx context.Context, ids ...uuid.UUID) {
	if s.rdb == nil {
		return
	}
	keys := make([]string, 0, len(ids))
	for _, id := range ids {
		if id != uuid.Nil {
			keys = append(keys, accessKey(id))
		}
	}
	if len(keys) > 0 {
		s.rdb.Del(context.WithoutCancel(ctx), keys...)
	}
}

func (s *Service) forgetRole(ctx context.Context, role string) {
	var ids []uuid.UUID
	s.db.WithContext(ctx).Table("staff_members").Where("staff_role = ?", role).Pluck("user_id", &ids)
	s.forget(ctx, ids...)
}

// ================================================================== bootstrap

// EnsureCEO guarantees the platform always has a CEO: if none is active, the bootstrap admin
// (ADMIN_EMAIL) — or, without one, every admin with no staff record — becomes CEO.
func (s *Service) EnsureCEO(ctx context.Context, bootstrapEmail string) error {
	var n int64
	err := s.db.WithContext(ctx).Table("staff_members s").Joins("JOIN users u ON u.id = s.user_id").
		Where("s.staff_role = 'ceo' AND u.status = 'active' AND u.deleted_at IS NULL").Count(&n).Error
	if err != nil || n > 0 {
		return err
	}
	q := `INSERT INTO staff_members (user_id, staff_role, title) SELECT id, 'ceo', 'Founder' FROM users
		WHERE role = 'admin' AND status = 'active' AND deleted_at IS NULL AND %s
		ON CONFLICT (user_id) DO UPDATE SET staff_role = 'ceo', reports_to = NULL, updated_at = now()`
	var res *gorm.DB
	if e := strings.ToLower(strings.TrimSpace(bootstrapEmail)); e != "" {
		res = s.db.WithContext(ctx).Exec(strings.Replace(q, "%s", "lower(email) = ?", 1), e)
	} else {
		res = s.db.WithContext(ctx).Exec(strings.Replace(q, "%s", "NOT EXISTS (SELECT 1 FROM staff_members sm WHERE sm.user_id = users.id)", 1))
	}
	if res.Error == nil && res.RowsAffected > 0 {
		slog.Warn("staff: no active CEO — promoted the bootstrap admin", "rows", res.RowsAffected)
	}
	return res.Error
}

// ================================================================== me / list / org

func (s *Service) Me(ctx context.Context, a *shared.Access) (*MeResponse, error) {
	v, err := s.view(ctx, a.UserID)
	if err != nil {
		return nil, err
	}
	perms := a.Perms
	if perms == nil {
		perms = []string{}
	}
	r := &MeResponse{ID: a.UserID.String(), StaffRole: string(a.Role), RoleLabel: roleInfo[a.Role][0], Title: v.Title,
		Permissions: perms, TeamSize: v.TeamSize}
	if v.ReportsTo != nil {
		if m, err := s.view(ctx, *v.ReportsTo); err == nil {
			r.ReportsTo = ref(m)
		}
	}
	return r, nil
}

func (s *Service) List(ctx context.Context, a *shared.Access, q ListQuery) (response.Page[MemberResponse], error) {
	page, limit := max(q.Page, 1), q.Limit
	if limit < 1 || limit > 100 {
		limit = 25
	}
	db := s.views(ctx)
	if a.Team != nil {
		db = db.Where("s.user_id IN ?", a.Team)
	}
	if q.Role != "" {
		db = db.Where("s.staff_role = ?", q.Role)
	}
	if q.Status != "" {
		db = db.Where("u.status = ?", q.Status)
	}
	if id, err := uuid.Parse(q.ReportsTo); err == nil {
		db = db.Where("s.reports_to = ?", id)
	}
	if t := strings.TrimSpace(q.Q); t != "" {
		like := "%" + strings.ReplaceAll(strings.ReplaceAll(t, "%", `\%`), "_", `\_`) + "%"
		db = db.Where("(p.full_name ILIKE ? OR u.email ILIKE ? OR s.title ILIKE ?)", like, like, like)
	}
	var total int64
	if err := s.db.WithContext(ctx).Table("(?) AS x", db).Count(&total).Error; err != nil {
		return response.Page[MemberResponse]{}, err
	}
	var rows []view
	err := db.Order("CASE s.staff_role WHEN 'ceo' THEN 0 WHEN 'master_admin' THEN 1 ELSE 2 END, p.full_name").
		Offset((page - 1) * limit).Limit(limit).Scan(&rows).Error
	if err != nil {
		return response.Page[MemberResponse]{}, err
	}
	return response.NewPage(s.members(ctx, a, rows), page, limit, total), nil
}

func (s *Service) Get(ctx context.Context, a *shared.Access, id uuid.UUID) (*MemberResponse, error) {
	if !a.Sees(id) {
		return nil, ErrNotYourTeam
	}
	v, err := s.view(ctx, id)
	if err != nil {
		return nil, err
	}
	return &s.members(ctx, a, []view{*v})[0], nil
}

// Org: CEO → master admins → their super admins (scoped to what the caller may see).
func (s *Service) Org(ctx context.Context, a *shared.Access) (*OrgResponse, error) {
	db := s.views(ctx)
	if a.Team != nil {
		db = db.Where("s.user_id IN ?", a.Team)
	}
	var rows []view
	if err := db.Order("p.full_name").Scan(&rows).Error; err != nil {
		return nil, err
	}
	all := s.members(ctx, a, rows)
	res := &OrgResponse{CEOs: []MemberResponse{}, Masters: []OrgMaster{}, Unassigned: []MemberResponse{}}
	idx := map[string]int{}
	for _, m := range all {
		switch shared.StaffRole(m.StaffRole) {
		case shared.StaffCEO:
			res.CEOs = append(res.CEOs, m)
		case shared.StaffMaster:
			idx[m.ID] = len(res.Masters)
			res.Masters = append(res.Masters, OrgMaster{Member: m, Team: []MemberResponse{}})
		}
	}
	for _, m := range all {
		if shared.StaffRole(m.StaffRole) != shared.StaffSuper {
			continue
		}
		if m.ReportsTo != nil {
			if i, ok := idx[m.ReportsTo.ID]; ok {
				res.Masters[i].Team = append(res.Masters[i].Team, m)
				continue
			}
		}
		res.Unassigned = append(res.Unassigned, m)
	}
	return res, nil
}

// ================================================================== create / update

func (s *Service) Create(ctx context.Context, a *shared.Access, req CreateRequest, meta domain.RequestMeta) (*MemberResponse, error) {
	role := shared.StaffRole(req.StaffRole)
	if !role.Valid() || (a.Role != shared.StaffCEO && role.Rank() >= a.Role.Rank()) {
		return nil, ErrRank
	}
	manager, err := s.managerFor(ctx, a, role, req.ReportsTo)
	if err != nil {
		return nil, err
	}
	id, err := s.acc.CreateStaffAccount(ctx, a.UserID, usersvc.StaffAccountInput{Email: req.Email, FullName: req.FullName,
		Phone: req.Phone, Password: req.Password}, meta)
	if err != nil {
		return nil, err
	}
	row := memberRow{UserID: id, StaffRole: string(role), ReportsTo: manager, Title: trimPtr(req.Title), CreatedBy: &a.UserID,
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	if err := s.db.WithContext(ctx).Create(&row).Error; err != nil {
		_ = s.acc.DeleteStaffAccount(ctx, a.UserID, id, meta) // never leave a login without a staff record
		return nil, err
	}
	s.forget(ctx, a.UserID)
	if manager != nil {
		s.forget(ctx, *manager)
		s.notify.Notify(ctx, []uuid.UUID{*manager}, shared.Notification{Type: "staff.team_joined",
			Title: req.FullName + " joined your team", Body: "A new " + roleInfo[role][0] + " now reports to you.", Link: "/admin/staff/org"})
	}
	s.audit(ctx, a.UserID, id, "staff.created", nil, snapshot(&row, req.FullName, req.Email), meta)
	return s.Get(ctx, &shared.Access{UserID: a.UserID, Role: a.Role, Perms: a.Perms}, id)
}

func (s *Service) Update(ctx context.Context, a *shared.Access, id uuid.UUID, req UpdateRequest, meta domain.RequestMeta) (*MemberResponse, error) {
	v, err := s.view(ctx, id)
	if err != nil {
		return nil, err
	}
	self := id == a.UserID
	if !self {
		if err := s.canManage(a, v); err != nil {
			return nil, err
		}
	}
	before := snapshotView(v)
	f := map[string]any{}
	role := shared.StaffRole(v.StaffRole)
	if req.StaffRole != nil && *req.StaffRole != v.StaffRole {
		if self {
			return nil, ErrSelf
		}
		role = shared.StaffRole(*req.StaffRole)
		if a.Role != shared.StaffCEO && role.Rank() >= a.Role.Rank() {
			return nil, ErrRank
		}
		if shared.StaffRole(v.StaffRole) == shared.StaffMaster && v.TeamSize > 0 {
			return nil, ErrHasTeam
		}
		if shared.StaffRole(v.StaffRole) == shared.StaffCEO {
			if err := s.notLastCEO(ctx, id); err != nil {
				return nil, err
			}
		}
		f["staff_role"] = string(role)
	}
	if req.StaffRole != nil || req.ReportsTo != nil {
		want := req.ReportsTo
		if want == nil && v.ReportsTo != nil && role == shared.StaffSuper {
			cur := v.ReportsTo.String()
			want = &cur
		}
		if self && req.ReportsTo != nil {
			return nil, ErrSelf
		}
		if !self {
			manager, err := s.managerFor(ctx, a, role, want)
			if err != nil {
				return nil, err
			}
			f["reports_to"] = manager
		}
	}
	if req.Title != nil {
		f["title"] = trimPtr(*req.Title)
	}
	if len(f) > 0 {
		f["updated_at"] = time.Now().UTC()
		if err := s.db.WithContext(ctx).Model(&memberRow{}).Where("user_id = ?", id).Updates(f).Error; err != nil {
			return nil, err
		}
	}
	if req.FullName != nil {
		if err := s.acc.UpdateStaffName(ctx, id, *req.FullName); err != nil {
			return nil, err
		}
	}
	after, _ := s.view(ctx, id)
	s.forget(ctx, id, a.UserID)
	if v.ReportsTo != nil {
		s.forget(ctx, *v.ReportsTo)
	}
	if after != nil && after.ReportsTo != nil {
		s.forget(ctx, *after.ReportsTo)
	}
	if after != nil {
		s.audit(ctx, a.UserID, id, "staff.updated", before, snapshotView(after), meta)
		if after.StaffRole != v.StaffRole {
			s.notify.Notify(ctx, []uuid.UUID{id}, shared.Notification{Type: "staff.role_changed",
				Title: "Your admin role changed", Body: "You are now " + roleInfo[shared.StaffRole(after.StaffRole)][0] + ".", Link: "/admin"})
		}
	}
	return s.Get(ctx, a, id)
}

// MoveTeam hands every super admin of one master admin to another (before removing / demoting a master).
func (s *Service) MoveTeam(ctx context.Context, a *shared.Access, from uuid.UUID, req MoveTeamRequest, meta domain.RequestMeta) (int64, error) {
	if a.Role != shared.StaffCEO {
		return 0, ErrRank
	}
	to := uuid.MustParse(req.To)
	if to == from {
		return 0, ErrBadManager
	}
	if _, err := s.activeMaster(ctx, to); err != nil {
		return 0, err
	}
	var moved []uuid.UUID
	s.db.WithContext(ctx).Table("staff_members").Where("reports_to = ?", from).Pluck("user_id", &moved)
	res := s.db.WithContext(ctx).Model(&memberRow{}).Where("reports_to = ?", from).
		Updates(map[string]any{"reports_to": to, "updated_at": time.Now().UTC()})
	if res.Error != nil {
		return 0, res.Error
	}
	s.forget(ctx, append(moved, from, to)...)
	s.audit(ctx, a.UserID, from, "staff.team_moved", map[string]any{"reports_to": from.String()},
		map[string]any{"reports_to": to.String(), "count": res.RowsAffected}, meta)
	return res.RowsAffected, nil
}

// ================================================================== ban / delete

func (s *Service) SetStatus(ctx context.Context, a *shared.Access, id uuid.UUID, req StatusRequest, meta domain.RequestMeta) (*MemberResponse, error) {
	if id == a.UserID {
		return nil, ErrSelf
	}
	v, err := s.view(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.canManage(a, v); err != nil {
		return nil, err
	}
	if !req.Active && shared.StaffRole(v.StaffRole) == shared.StaffCEO {
		if err := s.notLastCEO(ctx, id); err != nil {
			return nil, err
		}
	}
	if err := s.acc.SetStaffAccountActive(ctx, a.UserID, id, req.Active, req.Reason, meta); err != nil {
		return nil, err
	}
	s.forget(ctx, id)
	ev := "staff.banned"
	if req.Active {
		ev = "staff.unbanned"
	}
	s.audit(ctx, a.UserID, id, ev, map[string]any{"status": v.Status}, map[string]any{"status": map[bool]string{true: "active", false: "suspended"}[req.Active], "reason": req.Reason}, meta)
	return s.Get(ctx, a, id)
}

func (s *Service) Delete(ctx context.Context, a *shared.Access, id uuid.UUID, meta domain.RequestMeta) error {
	if id == a.UserID {
		return ErrSelf
	}
	v, err := s.view(ctx, id)
	if err != nil {
		return err
	}
	if err := s.canManage(a, v); err != nil {
		return err
	}
	if v.TeamSize > 0 {
		return ErrHasTeam
	}
	if shared.StaffRole(v.StaffRole) == shared.StaffCEO {
		if err := s.notLastCEO(ctx, id); err != nil {
			return err
		}
	}
	if err := s.acc.DeleteStaffAccount(ctx, a.UserID, id, meta); err != nil {
		return err
	}
	s.forget(ctx, id)
	if v.ReportsTo != nil {
		s.forget(ctx, *v.ReportsTo)
	}
	s.audit(ctx, a.UserID, id, "staff.deleted", snapshotView(v), nil, meta)
	return nil
}

// ================================================================== role permissions (CEO only)

func (s *Service) Roles(ctx context.Context) (*RolesResponse, error) {
	var grants []struct {
		StaffRole  string
		Permission string
	}
	if err := s.db.WithContext(ctx).Table("staff_role_permissions").Select("staff_role, permission").Scan(&grants).Error; err != nil {
		return nil, err
	}
	var counts []struct {
		StaffRole string
		N         int64
	}
	s.db.WithContext(ctx).Table("staff_members s").Select("s.staff_role, COUNT(*) AS n").
		Joins("JOIN users u ON u.id = s.user_id AND u.deleted_at IS NULL").Group("s.staff_role").Scan(&counts)
	n := map[string]int64{}
	for _, c := range counts {
		n[c.StaffRole] = c.N
	}
	res := &RolesResponse{Modules: shared.PermissionCatalog}
	for _, r := range []shared.StaffRole{shared.StaffCEO, shared.StaffMaster, shared.StaffSuper} {
		rr := RoleResponse{Role: string(r), Label: roleInfo[r][0], Description: roleInfo[r][1], Rank: r.Rank(),
			Editable: r != shared.StaffCEO, Members: n[string(r)], Permissions: []string{}}
		if r == shared.StaffCEO {
			rr.Permissions = shared.AllPermissions()
		} else {
			for _, g := range grants {
				if g.StaffRole == string(r) && shared.KnownPermission(g.Permission) {
					rr.Permissions = append(rr.Permissions, g.Permission)
				}
			}
		}
		res.Roles = append(res.Roles, rr)
	}
	return res, nil
}

func (s *Service) SetRolePermissions(ctx context.Context, a *shared.Access, role string, req RolePermissionsRequest, meta domain.RequestMeta) (*RolesResponse, error) {
	if a.Role != shared.StaffCEO {
		return nil, ErrCEOOnly
	}
	r := shared.StaffRole(role)
	if r != shared.StaffMaster && r != shared.StaffSuper {
		return nil, ErrBadPermission.WithMessage("only master admin and super admin permissions can be changed")
	}
	want := []string{}
	for _, p := range req.Permissions {
		if !shared.KnownPermission(p) {
			return nil, ErrBadPermission.WithMessage("unknown permission: " + p)
		}
		if !slices.Contains(want, p) {
			want = append(want, p)
		}
	}
	var before []string
	s.db.WithContext(ctx).Table("staff_role_permissions").Where("staff_role = ?", role).Pluck("permission", &before)
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("DELETE FROM staff_role_permissions WHERE staff_role = ?", role).Error; err != nil {
			return err
		}
		for _, p := range want {
			if err := tx.Exec("INSERT INTO staff_role_permissions (staff_role, permission, granted_by) VALUES (?, ?, ?)", role, p, a.UserID).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.forgetRole(ctx, role)
	s.audit(ctx, a.UserID, a.UserID, "staff.role_permissions", map[string]any{"role": role, "permissions": before},
		map[string]any{"role": role, "permissions": want}, meta)
	return s.Roles(ctx)
}

// ================================================================== audit log

func (s *Service) Audit(ctx context.Context, a *shared.Access, q AuditQuery) (response.Page[AuditResponse], error) {
	page, limit := max(q.Page, 1), q.Limit
	if limit < 1 || limit > 100 {
		limit = 30
	}
	db := s.db.WithContext(ctx).Model(&auditRow{})
	if a.Team != nil {
		db = db.Where("target_id IN ? OR actor_id IN ?", a.Team, a.Team)
	}
	if id, err := uuid.Parse(q.TargetID); err == nil {
		db = db.Where("target_id = ?", id)
	}
	var total int64
	if err := db.Count(&total).Error; err != nil {
		return response.Page[AuditResponse]{}, err
	}
	var rows []auditRow
	if err := db.Order("created_at DESC").Offset((page - 1) * limit).Limit(limit).Find(&rows).Error; err != nil {
		return response.Page[AuditResponse]{}, err
	}
	ids := []uuid.UUID{}
	for _, r := range rows {
		for _, p := range []*uuid.UUID{r.ActorID, r.TargetID} {
			if p != nil {
				ids = append(ids, *p)
			}
		}
	}
	people := s.people(ctx, ids)
	out := make([]AuditResponse, 0, len(rows))
	for _, r := range rows {
		ar := AuditResponse{ID: r.ID.String(), Event: r.Event, IPAddress: r.IPAddress, CreatedAt: r.CreatedAt}
		if r.ActorID != nil {
			ar.Actor = people[*r.ActorID]
		}
		if r.TargetID != nil {
			ar.Target = people[*r.TargetID]
		}
		_ = json.Unmarshal(r.Before, &ar.Before)
		_ = json.Unmarshal(r.After, &ar.After)
		out = append(out, ar)
	}
	return response.NewPage(out, page, limit, total), nil
}

// ================================================================== rules & helpers

// canManage: rank strictly above (CEO manages everyone); a master admin only their own super admins.
func (s *Service) canManage(a *shared.Access, v *view) error {
	target := shared.StaffRole(v.StaffRole)
	if a.Role == shared.StaffCEO {
		return nil
	}
	if target.Rank() >= a.Role.Rank() {
		return ErrRank
	}
	if a.Role == shared.StaffMaster && (v.ReportsTo == nil || *v.ReportsTo != a.UserID) {
		return ErrNotYourTeam
	}
	return nil
}

// managerFor resolves who a member of `role` reports to.
func (s *Service) managerFor(ctx context.Context, a *shared.Access, role shared.StaffRole, want *string) (*uuid.UUID, error) {
	switch role {
	case shared.StaffCEO:
		return nil, nil
	case shared.StaffMaster:
		// master admins report to a CEO (the creator when they are one)
		if a.Role == shared.StaffCEO {
			id := a.UserID
			return &id, nil
		}
		return nil, ErrRank
	case shared.StaffSuper:
		if a.Role == shared.StaffMaster { // a master admin's new super admins join their own team
			if want != nil && *want != a.UserID.String() {
				return nil, ErrNotYourTeam
			}
			id := a.UserID
			return &id, nil
		}
		if want == nil {
			return nil, ErrBadManager
		}
		id, err := uuid.Parse(*want)
		if err != nil {
			return nil, ErrBadManager
		}
		if _, err := s.activeMaster(ctx, id); err != nil {
			return nil, err
		}
		return &id, nil
	}
	return nil, ErrRank
}

func (s *Service) activeMaster(ctx context.Context, id uuid.UUID) (*view, error) {
	v, err := s.view(ctx, id)
	if err != nil || shared.StaffRole(v.StaffRole) != shared.StaffMaster || v.Status != "active" {
		return nil, ErrBadManager
	}
	return v, nil
}

func (s *Service) notLastCEO(ctx context.Context, except uuid.UUID) error {
	var n int64
	s.db.WithContext(ctx).Table("staff_members s").Joins("JOIN users u ON u.id = s.user_id").
		Where("s.staff_role = 'ceo' AND u.status = 'active' AND u.deleted_at IS NULL AND s.user_id <> ?", except).Count(&n)
	if n == 0 {
		return ErrLastCEO
	}
	return nil
}

func (s *Service) members(ctx context.Context, a *shared.Access, rows []view) []MemberResponse {
	ids := []uuid.UUID{}
	for _, r := range rows {
		if r.ReportsTo != nil {
			ids = append(ids, *r.ReportsTo)
		}
		if r.CreatedBy != nil {
			ids = append(ids, *r.CreatedBy)
		}
	}
	people := s.people(ctx, ids)
	out := make([]MemberResponse, 0, len(rows))
	for i := range rows {
		v := &rows[i]
		m := MemberResponse{ID: v.UserID.String(), FullName: deref(v.FullName), Email: v.Email, Phone: v.Phone, AvatarURL: v.AvatarURL,
			Username: v.Username, StaffRole: v.StaffRole, Title: v.Title, Status: v.Status, TeamSize: v.TeamSize,
			LastLoginAt: v.LastLoginAt, CreatedAt: v.CreatedAt}
		if v.ReportsTo != nil {
			m.ReportsTo = people[*v.ReportsTo]
		}
		if v.CreatedBy != nil {
			m.CreatedBy = people[*v.CreatedBy]
		}
		manageable := a.Has(shared.PermStaffManage) && v.UserID != a.UserID && s.canManage(a, v) == nil
		m.CanEdit = manageable || v.UserID == a.UserID
		m.CanBan, m.CanDelete = manageable, manageable && v.TeamSize == 0
		out = append(out, m)
	}
	return out
}

func (s *Service) people(ctx context.Context, ids []uuid.UUID) map[uuid.UUID]*PersonRef {
	out := map[uuid.UUID]*PersonRef{}
	if len(ids) == 0 {
		return out
	}
	var rows []struct {
		ID        uuid.UUID
		Email     *string
		FullName  *string
		AvatarURL *string
		StaffRole *string
	}
	s.db.WithContext(ctx).Table("users u").Select("u.id, u.email, p.full_name, p.avatar_url, s.staff_role").
		Joins("LEFT JOIN user_profiles p ON p.user_id = u.id").Joins("LEFT JOIN staff_members s ON s.user_id = u.id").
		Where("u.id IN ?", ids).Scan(&rows)
	for _, r := range rows {
		out[r.ID] = &PersonRef{ID: r.ID.String(), FullName: deref(r.FullName), Email: r.Email, AvatarURL: r.AvatarURL, StaffRole: deref(r.StaffRole)}
	}
	return out
}

func (s *Service) audit(ctx context.Context, actor, target uuid.UUID, event string, before, after map[string]any, meta domain.RequestMeta) {
	row := auditRow{ID: uuid.Must(uuid.NewV7()), ActorID: &actor, Event: event, CreatedAt: time.Now().UTC()}
	if target != uuid.Nil {
		row.TargetID = &target
	}
	if before != nil {
		row.Before, _ = json.Marshal(before)
	}
	if after != nil {
		row.After, _ = json.Marshal(after)
	}
	if meta.IP != "" {
		ip := meta.IP
		row.IPAddress = &ip
	}
	if ua := meta.UserAgent; ua != "" {
		if len(ua) > 255 {
			ua = ua[:255]
		}
		row.UserAgent = &ua
	}
	if err := s.db.WithContext(context.WithoutCancel(ctx)).Create(&row).Error; err != nil {
		slog.Error("staff audit", "event", event, "err", err)
	}
}

func ref(v *view) *PersonRef {
	return &PersonRef{ID: v.UserID.String(), FullName: deref(v.FullName), Email: v.Email, AvatarURL: v.AvatarURL, StaffRole: v.StaffRole}
}

func snapshot(r *memberRow, name, email string) map[string]any {
	m := map[string]any{"staff_role": r.StaffRole, "full_name": name, "email": email, "title": deref(r.Title)}
	if r.ReportsTo != nil {
		m["reports_to"] = r.ReportsTo.String()
	}
	return m
}

func snapshotView(v *view) map[string]any {
	m := map[string]any{"staff_role": v.StaffRole, "full_name": deref(v.FullName), "title": deref(v.Title), "status": v.Status}
	if v.ReportsTo != nil {
		m["reports_to"] = v.ReportsTo.String()
	}
	return m
}

func trimPtr(s string) *string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	return &s
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
