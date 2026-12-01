// Package ops is the admin-operations module: the staff activity log (who completed, cancelled or
// confirmed what), monthly team stats and per-admin targets.
//
//	booking / hotel modules ──Record()──▶ admin_actions ──▶ GET /admin/ops/actions (handled-by, audit)
//	                                                    └─▶ GET /admin/ops/team?month= (leaderboard vs targets)
package ops

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"cholobangladesh-server/internal/shared"
	"cholobangladesh-server/pkg/jsonb"
	"cholobangladesh-server/pkg/response"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ------------------------------------------------------------------ rows

type actionRow struct {
	ID         uuid.UUID `gorm:"type:uuid;primaryKey"`
	AdminID    uuid.UUID `gorm:"type:uuid"`
	Action     string
	TargetType string
	TargetID   uuid.UUID `gorm:"type:uuid"`
	TargetCode *string
	RelatedID  *uuid.UUID `gorm:"type:uuid"`
	Note       *string
	Meta       jsonb.JSON `gorm:"type:jsonb"`
	CreatedAt  time.Time
}

func (actionRow) TableName() string { return "admin_actions" }

type targetRow struct {
	AdminID            uuid.UUID `gorm:"type:uuid;primaryKey"`
	MonthlyTours       int
	MonthlyHotelChecks int
	UpdatedBy          *uuid.UUID `gorm:"type:uuid"`
	UpdatedAt          time.Time
}

func (targetRow) TableName() string { return "admin_targets" }

type staffRow struct {
	ID          uuid.UUID
	Email       *string
	Status      string
	LastLoginAt *time.Time
	FullName    *string
	AvatarURL   *string
	StaffRole   string
	ReportsTo   *uuid.UUID
}

// ------------------------------------------------------------------ service

type Service struct{ db *gorm.DB }

func NewService(db *gorm.DB) *Service { return &Service{db: db} }

var _ shared.OpsLog = (*Service)(nil)

// Record stores one staff action (best-effort: never fails the business flow).
func (s *Service) Record(ctx context.Context, a shared.AdminAction) {
	if a.AdminID == uuid.Nil || a.TargetID == uuid.Nil || a.Action == "" {
		return
	}
	meta := a.Meta
	if meta == nil {
		meta = map[string]any{}
	}
	row := actionRow{ID: uuid.Must(uuid.NewV7()), AdminID: a.AdminID, Action: a.Action, TargetType: a.TargetType,
		TargetID: a.TargetID, RelatedID: a.RelatedID, Meta: jsonb.From(meta), CreatedAt: time.Now().UTC()}
	if c := strings.TrimSpace(a.TargetCode); c != "" {
		row.TargetCode = &c
	}
	if n := strings.TrimSpace(a.Note); n != "" {
		if len(n) > 1000 {
			n = n[:1000]
		}
		row.Note = &n
	}
	if err := s.db.WithContext(context.WithoutCancel(ctx)).Create(&row).Error; err != nil {
		slog.Error("ops: record admin action", "action", a.Action, "target", a.TargetID, "err", err)
	}
}

// Actions lists the log, newest first. target_id / related_id together = "everything about this tour".
// a (the caller) limits the log to their team, unless they ask about specific bookings they can open anyway.
func (s *Service) Actions(ctx context.Context, a *shared.Access, q ActionQuery) (response.Page[ActionResponse], error) {
	page, limit := q.Page, q.Limit
	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 100 {
		limit = 30
	}
	db := s.db.WithContext(ctx).Model(&actionRow{})
	if id, err := uuid.Parse(q.AdminID); err == nil {
		db = db.Where("admin_id = ?", id)
	}
	if q.Action != "" {
		db = db.Where("action = ?", q.Action)
	}
	// target_id=a&target_id=b → actions ON these rows, or linked to them (a hotel confirmed for tour a)
	var ids []uuid.UUID
	for _, v := range q.TargetIDs {
		for _, p := range strings.Split(v, ",") {
			if id, err := uuid.Parse(strings.TrimSpace(p)); err == nil {
				ids = append(ids, id)
			}
		}
	}
	if len(ids) > 0 {
		db = db.Where("(target_id IN ? OR related_id IN ?)", ids, ids)
	} else if a != nil && a.Team != nil {
		db = db.Where("admin_id IN ?", a.Team)
	}
	if from, to, ok := monthRange(q.Month); ok {
		db = db.Where("created_at >= ? AND created_at < ?", from, to)
	}
	var total int64
	if err := db.Count(&total).Error; err != nil {
		return response.Page[ActionResponse]{}, err
	}
	var rows []actionRow
	if err := db.Order("created_at DESC, id DESC").Offset((page - 1) * limit).Limit(limit).Find(&rows).Error; err != nil {
		return response.Page[ActionResponse]{}, err
	}
	staff, err := s.staff(ctx, adminIDs(rows))
	if err != nil {
		return response.Page[ActionResponse]{}, err
	}
	out := make([]ActionResponse, 0, len(rows))
	for i := range rows {
		out = append(out, toAction(&rows[i], staff[rows[i].AdminID]))
	}
	return response.NewPage(out, page, limit, total), nil
}

// Team returns every admin with this month's numbers and their targets (leaderboard).
func (s *Service) Team(ctx context.Context, a *shared.Access, month string) (*TeamResponse, error) {
	from, to, ok := monthRange(month)
	if !ok {
		now := time.Now().In(dhaka)
		from = time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, dhaka)
		to = from.AddDate(0, 1, 0)
	}
	var admins []staffRow
	q := s.db.WithContext(ctx).Table("users u").
		Select("u.id, u.email, u.status, u.last_login_at, p.full_name, p.avatar_url, sm.staff_role, sm.reports_to").
		Joins("JOIN staff_members sm ON sm.user_id = u.id").
		Joins("LEFT JOIN user_profiles p ON p.user_id = u.id").
		Where("u.role = ? AND u.deleted_at IS NULL", shared.RoleAdmin)
	if a != nil && a.Team != nil {
		q = q.Where("u.id IN ?", a.Team)
	}
	err := q.Order("CASE sm.staff_role WHEN 'ceo' THEN 0 WHEN 'master_admin' THEN 1 ELSE 2 END, p.full_name").Scan(&admins).Error
	if err != nil {
		return nil, err
	}
	var counts []struct {
		AdminID uuid.UUID
		Action  string
		N       int64
	}
	err = s.db.WithContext(ctx).Model(&actionRow{}).Select("admin_id, action, COUNT(*) AS n").
		Where("created_at >= ? AND created_at < ?", from, to).Group("admin_id, action").Scan(&counts).Error
	if err != nil {
		return nil, err
	}
	var targets []targetRow
	if err := s.db.WithContext(ctx).Find(&targets).Error; err != nil {
		return nil, err
	}
	tg := map[uuid.UUID]targetRow{}
	for _, t := range targets {
		tg[t.AdminID] = t
	}
	byAdmin := map[uuid.UUID]map[string]int64{}
	for _, c := range counts {
		if byAdmin[c.AdminID] == nil {
			byAdmin[c.AdminID] = map[string]int64{}
		}
		byAdmin[c.AdminID][c.Action] = c.N
	}

	res := &TeamResponse{Month: from.Format("2006-01"), From: from.Format(time.DateOnly), To: to.AddDate(0, 0, -1).Format(time.DateOnly),
		Totals: map[string]int64{}}
	for _, a := range admins {
		c := byAdmin[a.ID]
		if c == nil {
			c = map[string]int64{}
		}
		m := TeamMember{Admin: person(a), Status: a.Status, LastLoginAt: a.LastLoginAt, Counts: c, StaffRole: a.StaffRole,
			Target: Target{MonthlyTours: tg[a.ID].MonthlyTours, MonthlyHotelChecks: tg[a.ID].MonthlyHotelChecks}}
		if a.ReportsTo != nil {
			v := a.ReportsTo.String()
			m.ReportsTo = &v
		}
		m.ToursDone = c[shared.ActTourCompleted]
		m.HotelChecksDone = c[shared.ActHotelConfirmed] + c[shared.ActHotelIssue]
		for k, v := range c {
			m.Total += v
			res.Totals[k] += v
		}
		res.Members = append(res.Members, m)
	}
	if res.Members == nil {
		res.Members = []TeamMember{}
	}
	return res, nil
}

// SetTarget upserts one admin's monthly goals.
func (s *Service) SetTarget(ctx context.Context, a *shared.Access, adminID uuid.UUID, req TargetRequest) (*Target, error) {
	var role string
	if err := s.db.WithContext(ctx).Table("staff_members sm").Joins("JOIN users u ON u.id = sm.user_id AND u.deleted_at IS NULL").
		Select("sm.staff_role").Where("sm.user_id = ?", adminID).Scan(&role).Error; err != nil {
		return nil, err
	}
	if role == "" {
		return nil, ErrNotAdmin
	}
	if a.Role != shared.StaffCEO && (adminID == a.UserID || !a.Sees(adminID) || shared.StaffRole(role).Rank() >= a.Role.Rank()) {
		return nil, ErrTargetScope
	}
	actor := a.UserID
	row := targetRow{AdminID: adminID, MonthlyTours: req.MonthlyTours, MonthlyHotelChecks: req.MonthlyHotelChecks,
		UpdatedBy: &actor, UpdatedAt: time.Now().UTC()}
	err := s.db.WithContext(ctx).Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "admin_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"monthly_tours", "monthly_hotel_checks", "updated_by", "updated_at"})}).
		Create(&row).Error
	if err != nil {
		return nil, err
	}
	return &Target{MonthlyTours: row.MonthlyTours, MonthlyHotelChecks: row.MonthlyHotelChecks}, nil
}

// ------------------------------------------------------------------ helpers

var dhaka = func() *time.Location {
	if l, err := time.LoadLocation("Asia/Dhaka"); err == nil {
		return l
	}
	return time.FixedZone("BST", 6*3600)
}()

// monthRange parses "2026-12" into [1 Dec, 1 Jan) in Dhaka time.
func monthRange(m string) (time.Time, time.Time, bool) {
	t, err := time.ParseInLocation("2006-01", strings.TrimSpace(m), dhaka)
	if err != nil {
		return time.Time{}, time.Time{}, false
	}
	return t, t.AddDate(0, 1, 0), true
}

func (s *Service) staff(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]staffRow, error) {
	out := map[uuid.UUID]staffRow{}
	if len(ids) == 0 {
		return out, nil
	}
	var rows []staffRow
	err := s.db.WithContext(ctx).Table("users u").Select("u.id, u.email, u.status, u.last_login_at, p.full_name, p.avatar_url").
		Joins("LEFT JOIN user_profiles p ON p.user_id = u.id").Where("u.id IN ?", ids).Scan(&rows).Error
	for _, r := range rows {
		out[r.ID] = r
	}
	return out, err
}

func adminIDs(rows []actionRow) []uuid.UUID {
	seen := map[uuid.UUID]bool{}
	var ids []uuid.UUID
	for _, r := range rows {
		if !seen[r.AdminID] {
			seen[r.AdminID] = true
			ids = append(ids, r.AdminID)
		}
	}
	return ids
}

func person(a staffRow) StaffRef {
	r := StaffRef{ID: a.ID.String(), Email: a.Email, AvatarURL: a.AvatarURL}
	if a.FullName != nil {
		r.FullName = *a.FullName
	}
	return r
}

func toAction(r *actionRow, a staffRow) ActionResponse {
	out := ActionResponse{ID: r.ID.String(), Action: r.Action, TargetType: r.TargetType, TargetID: r.TargetID.String(),
		TargetCode: r.TargetCode, Note: r.Note, Meta: map[string]any{}, CreatedAt: r.CreatedAt}
	if r.RelatedID != nil {
		v := r.RelatedID.String()
		out.RelatedID = &v
	}
	if len(r.Meta) > 0 {
		_ = jsonUnmarshal(r.Meta, &out.Meta)
	}
	if a.ID == uuid.Nil {
		a.ID = r.AdminID
	}
	out.Admin = person(a)
	return out
}
