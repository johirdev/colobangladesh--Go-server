// Package repository implements the group-chat repository with PostgreSQL (GORM).
package repository

import (
	"context"
	"errors"
	"time"

	"cholobangladesh-server/internal/modules/group/domain"
	"cholobangladesh-server/pkg/listing"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type postgres struct{ db *gorm.DB }

func NewPostgres(db *gorm.DB) domain.Repository { return &postgres{db: db} }

func (r *postgres) q(ctx context.Context) *gorm.DB { return r.db.WithContext(ctx) }

// ListSpec: my groups, most recent activity first (30 per page, max 50).
var ListSpec = listing.Spec{
	Sorts: map[string]string{
		"recent": "COALESCE(chat_groups.last_message_at, chat_groups.created_at) DESC",
	},
	DefaultSort:  "recent",
	Tiebreak:     "chat_groups.id",
	Search:       []string{"chat_groups.name"},
	DefaultLimit: 30,
	MaxLimit:     50,
}

// unreadSQL counts messages after my last read (index chat_group_messages_group_idx), capped at 100
// so a very busy group never makes the inbox slow. `m` is the membership alias.
const unreadExpr = `(SELECT COUNT(*) FROM (SELECT 1 FROM chat_group_messages x
	WHERE x.group_id = chat_groups.id AND x.created_at > m.last_read_at
		AND (x.sender_id IS NULL OR x.sender_id <> m.user_id) LIMIT 100) u)`

const unreadSQL = unreadExpr + ` AS unread`

const mineCols = `chat_groups.*, m.role AS my_role, m.last_read_at AS my_last_read_at, m.muted AS my_muted, ` + unreadSQL

func (r *postgres) Create(ctx context.Context, g *domain.Group, owner uuid.UUID, members []uuid.UUID) error {
	return r.q(ctx).Transaction(func(tx *gorm.DB) error {
		g.MemberCount = 1 + len(members)
		if err := tx.Omit("MyRole", "MyLastReadAt", "MyMuted", "Unread").Create(g).Error; err != nil {
			return err
		}
		now := g.CreatedAt
		rows := make([]domain.Member, 0, 1+len(members))
		rows = append(rows, domain.Member{GroupID: g.ID, UserID: owner, Role: domain.RoleOwner, AddedBy: &owner, JoinedAt: now, LastReadAt: now})
		for _, id := range members {
			rows = append(rows, domain.Member{GroupID: g.ID, UserID: id, Role: domain.RoleMember, AddedBy: &owner, JoinedAt: now, LastReadAt: now})
		}
		return tx.Omit("FullName", "Username", "AvatarURL", "LastLoginAt").Create(&rows).Error
	})
}

func (r *postgres) Get(ctx context.Context, id, viewer uuid.UUID) (*domain.Group, error) {
	var g domain.Group
	err := r.q(ctx).Model(&domain.Group{}).
		Select(`chat_groups.*, COALESCE(m.role, '') AS my_role, m.last_read_at AS my_last_read_at, COALESCE(m.muted, false) AS my_muted,
			CASE WHEN m.user_id IS NULL THEN 0 ELSE `+unreadExpr+` END AS unread`).
		Joins("LEFT JOIN chat_group_members m ON m.group_id = chat_groups.id AND m.user_id = ?", viewer).
		Where("chat_groups.id = ? AND chat_groups.deleted_at IS NULL", id).Take(&g).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, domain.ErrGroupNotFound
	}
	return &g, err
}

func (r *postgres) List(ctx context.Context, f domain.Filter) (listing.Result[domain.Group], error) {
	q := listing.Filter(r.q(ctx).Model(&domain.Group{}).
		Joins("JOIN chat_group_members m ON m.group_id = chat_groups.id AND m.user_id = ?", f.Viewer)).
		Always("chat_groups.deleted_at IS NULL")
	return listing.Find[domain.Group](q, f.Params, ListSpec, func(db *gorm.DB) *gorm.DB { return db.Select(mineCols) })
}

func (r *postgres) Unread(ctx context.Context, viewer uuid.UUID) ([]domain.UnreadRow, error) {
	var rows []domain.UnreadRow
	err := r.q(ctx).Raw(`SELECT m.group_id, (SELECT COUNT(*) FROM (SELECT 1 FROM chat_group_messages x
			WHERE x.group_id = m.group_id AND x.created_at > m.last_read_at
				AND (x.sender_id IS NULL OR x.sender_id <> m.user_id) LIMIT 100) u) AS count
		FROM chat_group_members m JOIN chat_groups g ON g.id = m.group_id AND g.deleted_at IS NULL
		WHERE m.user_id = ? AND NOT m.muted AND g.last_message_at > m.last_read_at`, viewer).Scan(&rows).Error
	return rows, err
}

func (r *postgres) Update(ctx context.Context, id uuid.UUID, fields map[string]any) error {
	fields["updated_at"] = time.Now().UTC()
	return r.q(ctx).Model(&domain.Group{}).Where("id = ? AND deleted_at IS NULL", id).Updates(fields).Error
}

func (r *postgres) SoftDelete(ctx context.Context, id uuid.UUID) error {
	now := time.Now().UTC()
	return r.q(ctx).Model(&domain.Group{}).Where("id = ?", id).Updates(map[string]any{"deleted_at": now, "updated_at": now}).Error
}

const memberCols = `m.*, COALESCE(p.full_name, '') AS full_name, u.username::text AS username, p.avatar_url, u.last_login_at`

func (r *postgres) Members(ctx context.Context, groupID uuid.UUID) ([]domain.Member, error) {
	var out []domain.Member
	err := r.q(ctx).Table("chat_group_members m").Select(memberCols).
		Joins("JOIN users u ON u.id = m.user_id").Joins("LEFT JOIN user_profiles p ON p.user_id = m.user_id").
		Where("m.group_id = ?", groupID).
		Order("CASE m.role WHEN 'owner' THEN 0 WHEN 'admin' THEN 1 ELSE 2 END, p.full_name").
		Limit(domain.MaxMembers).Scan(&out).Error
	return out, err
}

func (r *postgres) MemberIDs(ctx context.Context, groupID uuid.UUID) ([]uuid.UUID, error) {
	var ids []uuid.UUID
	err := r.q(ctx).Model(&domain.Member{}).Where("group_id = ?", groupID).Limit(domain.MaxMembers).Pluck("user_id", &ids).Error
	return ids, err
}

func (r *postgres) Audience(ctx context.Context, groupID uuid.UUID) ([]domain.Recipient, error) {
	var out []domain.Recipient
	err := r.q(ctx).Model(&domain.Member{}).Select("user_id, muted").Where("group_id = ?", groupID).Limit(domain.MaxMembers).Scan(&out).Error
	return out, err
}

func (r *postgres) Member(ctx context.Context, groupID, userID uuid.UUID) (*domain.Member, error) {
	var m domain.Member
	err := r.q(ctx).Table("chat_group_members m").Select(memberCols).
		Joins("JOIN users u ON u.id = m.user_id").Joins("LEFT JOIN user_profiles p ON p.user_id = m.user_id").
		Where("m.group_id = ? AND m.user_id = ?", groupID, userID).Take(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &m, err
}

// lockGroup takes a row lock on the group so concurrent member changes are serialised (the 200 cap
// and member_count can't race).
func lockGroup(tx *gorm.DB, id uuid.UUID) (*domain.Group, error) {
	var g domain.Group
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Select("id, member_count, deleted_at").Where("id = ? AND deleted_at IS NULL", id).Take(&g).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, domain.ErrGroupNotFound
	}
	return &g, err
}

func (r *postgres) AddMembers(ctx context.Context, groupID, by uuid.UUID, ids []uuid.UUID) ([]uuid.UUID, error) {
	var added []uuid.UUID
	err := r.q(ctx).Transaction(func(tx *gorm.DB) error {
		g, err := lockGroup(tx, groupID)
		if err != nil {
			return err
		}
		var existing []uuid.UUID
		if err := tx.Model(&domain.Member{}).Where("group_id = ? AND user_id IN ?", groupID, ids).Pluck("user_id", &existing).Error; err != nil {
			return err
		}
		have := make(map[uuid.UUID]bool, len(existing))
		for _, id := range existing {
			have[id] = true
		}
		now := time.Now().UTC()
		rows := make([]domain.Member, 0, len(ids))
		for _, id := range ids {
			if !have[id] {
				have[id] = true
				rows = append(rows, domain.Member{GroupID: groupID, UserID: id, Role: domain.RoleMember, AddedBy: &by, JoinedAt: now, LastReadAt: now})
				added = append(added, id)
			}
		}
		if len(rows) == 0 {
			return nil
		}
		if g.MemberCount+len(rows) > domain.MaxMembers {
			added = nil
			return domain.ErrGroupFull
		}
		if err := tx.Omit("FullName", "Username", "AvatarURL", "LastLoginAt").Create(&rows).Error; err != nil {
			return err
		}
		return tx.Model(&domain.Group{}).Where("id = ?", groupID).
			Updates(map[string]any{"member_count": gorm.Expr("member_count + ?", len(rows)), "updated_at": now}).Error
	})
	return added, err
}

func (r *postgres) RemoveMember(ctx context.Context, groupID, userID uuid.UUID) (*uuid.UUID, int, error) {
	var newOwner *uuid.UUID
	left := 0
	err := r.q(ctx).Transaction(func(tx *gorm.DB) error {
		g, err := lockGroup(tx, groupID)
		if err != nil {
			return err
		}
		var role string
		res := tx.Raw(`DELETE FROM chat_group_members WHERE group_id = ? AND user_id = ? RETURNING role`, groupID, userID).Scan(&role)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			left = g.MemberCount
			return nil
		}
		left = g.MemberCount - 1
		if err := tx.Model(&domain.Group{}).Where("id = ?", groupID).
			Updates(map[string]any{"member_count": left, "updated_at": time.Now().UTC()}).Error; err != nil {
			return err
		}
		if role != domain.RoleOwner || left == 0 {
			return nil
		}
		// hand the group to the longest-standing admin, else the longest-standing member
		var next domain.Recipient
		if err := tx.Model(&domain.Member{}).Select("user_id").Where("group_id = ?", groupID).
			Order("(role = 'admin') DESC, joined_at").Limit(1).Scan(&next).Error; err != nil {
			return err
		}
		if err := tx.Model(&domain.Member{}).Where("group_id = ? AND user_id = ?", groupID, next.UserID).Update("role", domain.RoleOwner).Error; err != nil {
			return err
		}
		newOwner = &next.UserID
		return nil
	})
	return newOwner, left, err
}

func (r *postgres) SetRole(ctx context.Context, groupID, userID uuid.UUID, role string) error {
	return r.q(ctx).Model(&domain.Member{}).Where("group_id = ? AND user_id = ? AND role <> 'owner'", groupID, userID).
		Update("role", role).Error
}

func (r *postgres) SetMuted(ctx context.Context, groupID, userID uuid.UUID, muted bool) error {
	return r.q(ctx).Model(&domain.Member{}).Where("group_id = ? AND user_id = ?", groupID, userID).Update("muted", muted).Error
}

// MarkRead only moves forward (a late request never "un-reads").
func (r *postgres) MarkRead(ctx context.Context, groupID, userID uuid.UUID, at time.Time) error {
	return r.q(ctx).Model(&domain.Member{}).Where("group_id = ? AND user_id = ? AND last_read_at < ?", groupID, userID, at).
		Update("last_read_at", at).Error
}

func (r *postgres) People(ctx context.Context, ids []uuid.UUID, role string) ([]domain.Person, error) {
	var out []domain.Person
	if len(ids) == 0 {
		return out, nil
	}
	err := r.q(ctx).Raw(`SELECT u.id, u.role, COALESCE(p.full_name, '') AS full_name, u.username::text AS username, p.avatar_url
		FROM users u LEFT JOIN user_profiles p ON p.user_id = u.id
		WHERE u.id IN ? AND u.role = ? AND u.status = 'active' AND u.deleted_at IS NULL
			AND (u.role <> 'guide' OR EXISTS (SELECT 1 FROM guide_profiles gp WHERE gp.user_id = u.id))`, ids, role).Scan(&out).Error
	return out, err
}

func (r *postgres) AddMessage(ctx context.Context, m *domain.Message, preview string) error {
	return r.q(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(m).Error; err != nil {
			return err
		}
		return tx.Model(&domain.Group{}).Where("id = ?", m.GroupID).Updates(map[string]any{
			"last_message_at": m.CreatedAt, "last_message_body": preview, "last_message_kind": m.Kind,
			"last_sender_id": m.SenderID, "updated_at": m.CreatedAt,
		}).Error
	})
}

func (r *postgres) Message(ctx context.Context, groupID, msgID uuid.UUID) (*domain.Message, error) {
	var m domain.Message
	err := r.q(ctx).Where("id = ? AND group_id = ?", msgID, groupID).Take(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, domain.ErrMessageNotFound
	}
	return &m, err
}

func (r *postgres) MessageByClientID(ctx context.Context, groupID, sender, clientID uuid.UUID) (*domain.Message, error) {
	var m domain.Message
	err := r.q(ctx).Where("group_id = ? AND sender_id = ? AND client_id = ?", groupID, sender, clientID).Take(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &m, err
}

func (r *postgres) Messages(ctx context.Context, groupID uuid.UUID, before *time.Time, limit int) ([]domain.Message, error) {
	q := r.q(ctx).Where("group_id = ?", groupID)
	if before != nil {
		q = q.Where("created_at < ?", *before)
	}
	var out []domain.Message
	err := q.Order("created_at DESC, id DESC").Limit(limit).Find(&out).Error
	return out, err
}

// UpdateMessage applies fields; when preview is set and this is still the newest message, the
// group's inbox preview follows.
func (r *postgres) UpdateMessage(ctx context.Context, m *domain.Message, fields map[string]any, preview *string) error {
	return r.q(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&domain.Message{}).Where("id = ?", m.ID).Updates(fields).Error; err != nil {
			return err
		}
		if preview == nil {
			return nil
		}
		return tx.Model(&domain.Group{}).
			Where(`id = ? AND NOT EXISTS (SELECT 1 FROM chat_group_messages n WHERE n.group_id = ? AND (n.created_at, n.id) > (?, ?))`,
				m.GroupID, m.GroupID, m.CreatedAt, m.ID).
			Update("last_message_body", *preview).Error
	})
}

func (r *postgres) Pins(ctx context.Context, groupID uuid.UUID) ([]domain.Message, error) {
	var out []domain.Message
	err := r.q(ctx).Where("group_id = ? AND pinned_at IS NOT NULL AND deleted_at IS NULL", groupID).
		Order("pinned_at DESC").Limit(domain.MaxPins).Find(&out).Error
	return out, err
}

func (r *postgres) CountPins(ctx context.Context, groupID uuid.UUID) (int64, error) {
	var n int64
	err := r.q(ctx).Model(&domain.Message{}).Where("group_id = ? AND pinned_at IS NOT NULL AND deleted_at IS NULL", groupID).Count(&n).Error
	return n, err
}

func (r *postgres) SetReaction(ctx context.Context, msgID, userID uuid.UUID, emoji string) error {
	if emoji == "" {
		return r.q(ctx).Where("message_id = ? AND user_id = ?", msgID, userID).Delete(&domain.Reaction{}).Error
	}
	return r.q(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "message_id"}, {Name: "user_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"emoji", "created_at"}),
	}).Create(&domain.Reaction{MessageID: msgID, UserID: userID, Emoji: emoji, CreatedAt: time.Now().UTC()}).Error
}

func (r *postgres) Reactions(ctx context.Context, msgIDs []uuid.UUID) (map[uuid.UUID][]domain.Reaction, error) {
	out := map[uuid.UUID][]domain.Reaction{}
	if len(msgIDs) == 0 {
		return out, nil
	}
	var rows []domain.Reaction
	err := r.q(ctx).Where("message_id IN ?", msgIDs).Order("created_at").Find(&rows).Error
	for _, x := range rows {
		out[x.MessageID] = append(out[x.MessageID], x)
	}
	return out, err
}

func (r *postgres) Senders(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]domain.Person, error) {
	out := map[uuid.UUID]domain.Person{}
	if len(ids) == 0 {
		return out, nil
	}
	var rows []domain.Person
	err := r.q(ctx).Raw(`SELECT u.id, u.role, COALESCE(p.full_name, '') AS full_name, u.username::text AS username, p.avatar_url
		FROM users u LEFT JOIN user_profiles p ON p.user_id = u.id WHERE u.id IN ?`, ids).Scan(&rows).Error
	for _, p := range rows {
		out[p.ID] = p
	}
	return out, err
}
