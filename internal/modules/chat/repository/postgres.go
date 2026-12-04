// Package repository implements the direct-message repository with PostgreSQL (GORM).
package repository

import (
	"context"
	"errors"
	"strings"
	"time"

	"cholobangladesh-server/internal/modules/chat/domain"
	"cholobangladesh-server/pkg/listing"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type postgres struct{ db *gorm.DB }

func NewPostgres(db *gorm.DB) domain.Repository { return &postgres{db: db} }

func (r *postgres) q(ctx context.Context) *gorm.DB { return r.db.WithContext(ctx) }

// ListSpec: inbox, most recent conversation first (20 per page, max 50).
var ListSpec = listing.Spec{
	Sorts: map[string]string{
		"recent": "conversations.last_message_at DESC NULLS LAST",
		"oldest": "conversations.last_message_at ASC NULLS LAST",
	},
	DefaultSort: "recent",
	Tiebreak:    "conversations.id",
	MaxLimit:    50,
}

func (r *postgres) GuideActive(ctx context.Context, guideID uuid.UUID) (bool, error) {
	var n int64
	err := r.q(ctx).Table("users u").
		Joins("JOIN guide_profiles gp ON gp.user_id = u.id").
		Where("u.id = ? AND u.role = 'guide' AND u.status = 'active' AND u.deleted_at IS NULL", guideID).
		Count(&n).Error
	return n > 0, err
}

// GetOrCreate is race-safe: the pair is stored in canonical order and (user_id, guide_id) is unique,
// so two concurrent "start chat" calls for the same pair both end up with the single row.
func (r *postgres) GetOrCreate(ctx context.Context, kind string, a, b uuid.UUID) (*domain.Conversation, error) {
	a, b = domain.Pair(a, b)
	now := time.Now().UTC()
	c := domain.Conversation{ID: uuid.Must(uuid.NewV7()), Kind: kind, UserID: a, GuideID: b, CreatedAt: now, UpdatedAt: now}
	if err := r.q(ctx).Clauses(clause.OnConflict{DoNothing: true}).Omit("Unread").Create(&c).Error; err != nil {
		return nil, err
	}
	return r.Find(ctx, a, b)
}

func (r *postgres) Find(ctx context.Context, a, b uuid.UUID) (*domain.Conversation, error) {
	a, b = domain.Pair(a, b)
	var c domain.Conversation
	err := r.q(ctx).Where("user_id = ? AND guide_id = ? AND kind <> 'legacy'", a, b).Take(&c).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// clearedSQL: when the viewer (one `?`) deleted the conversation on their side; -infinity = never.
// `t` is the conversations table alias.
func clearedSQL(t string) string {
	return "COALESCE(CASE WHEN " + t + ".user_id = ? THEN " + t + ".user_cleared_at ELSE " + t + ".guide_cleared_at END, '-infinity')"
}

func unreadCol(viewer uuid.UUID) clause.Expr {
	return gorm.Expr(`(SELECT COUNT(*) FROM conversation_messages m WHERE m.conversation_id = conversations.id
		AND m.sender_id <> ? AND m.read_at IS NULL AND m.created_at > `+clearedSQL("conversations")+`) AS unread`, viewer, viewer)
}

func (r *postgres) Get(ctx context.Context, id, viewer uuid.UUID) (*domain.Conversation, error) {
	var c domain.Conversation
	err := r.q(ctx).Model(&domain.Conversation{}).Select("conversations.*, ?", unreadCol(viewer)).
		Where("conversations.id = ?", id).Take(&c).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, domain.ErrConversationNotFound
	}
	return &c, err
}

func (r *postgres) List(ctx context.Context, f domain.Filter) (listing.Result[domain.Conversation], error) {
	q := listing.Filter(r.q(ctx).Model(&domain.Conversation{})).
		Always("(conversations.user_id = ? OR conversations.guide_id = ?)", f.Viewer, f.Viewer).
		Always("conversations.kind <> 'legacy'"). // traveller ↔ guide talk lives in the booking chat
		// hidden once deleted on my side, back when a newer message arrives
		Always("conversations.last_message_at > "+clearedSQL("conversations"), f.Viewer).
		If(f.Unread, `EXISTS (SELECT 1 FROM conversation_messages m WHERE m.conversation_id = conversations.id
			AND m.sender_id <> ? AND m.read_at IS NULL AND m.created_at > `+clearedSQL("conversations")+`)`, f.Viewer, f.Viewer).
		// ?q= matches the other participant's name or @username
		If(f.Q != "", `EXISTS (SELECT 1 FROM users u LEFT JOIN user_profiles p ON p.user_id = u.id
			WHERE u.id IN (conversations.user_id, conversations.guide_id) AND u.id <> ?
			AND (p.full_name ILIKE ? OR u.username::text ILIKE ?))`,
			f.Viewer, listing.Like(f.Q), strings.TrimPrefix(strings.ToLower(strings.TrimSpace(f.Q)), "@")+"%")
	p := f.Params
	p.Q = "" // handled above
	return listing.Find[domain.Conversation](q, p, ListSpec, func(db *gorm.DB) *gorm.DB {
		return db.Select("conversations.*, ?", unreadCol(f.Viewer))
	})
}

func (r *postgres) Messages(ctx context.Context, convID uuid.UUID, before, after *time.Time, limit int) ([]domain.Message, error) {
	q := r.q(ctx).Where("conversation_id = ?", convID)
	if before != nil {
		q = q.Where("created_at < ?", *before)
	}
	if after != nil {
		q = q.Where("created_at > ?", *after)
	}
	var out []domain.Message
	err := q.Order("created_at DESC, id DESC").Limit(limit).Find(&out).Error
	return out, err
}

func (r *postgres) AddMessage(ctx context.Context, m *domain.Message, preview string) error {
	return r.q(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(m).Error; err != nil {
			return err
		}
		return tx.Model(&domain.Conversation{}).Where("id = ?", m.ConversationID).Updates(map[string]any{
			"last_message_at":   m.CreatedAt,
			"last_message_body": preview,
			"last_message_kind": m.Kind,
			"last_sender_id":    m.SenderID,
			"updated_at":        m.CreatedAt,
		}).Error
	})
}

func (r *postgres) MarkRead(ctx context.Context, convID, reader uuid.UUID, after *time.Time) (int64, error) {
	q := r.q(ctx).Model(&domain.Message{}).
		Where("conversation_id = ? AND sender_id <> ? AND read_at IS NULL", convID, reader)
	if after != nil {
		q = q.Where("created_at > ?", *after)
	}
	res := q.Update("read_at", time.Now().UTC())
	return res.RowsAffected, res.Error
}

func (r *postgres) UnreadFrom(ctx context.Context, convID, sender uuid.UUID) (int64, error) {
	var n int64
	err := r.q(ctx).Model(&domain.Message{}).
		Where("conversation_id = ? AND sender_id = ? AND read_at IS NULL", convID, sender).Count(&n).Error
	return n, err
}

func (r *postgres) Unread(ctx context.Context, viewer uuid.UUID) ([]domain.UnreadRow, error) {
	var rows []domain.UnreadRow
	err := r.q(ctx).Raw(`SELECT m.conversation_id, COUNT(*) AS count
		FROM conversation_messages m JOIN conversations c ON c.id = m.conversation_id
		WHERE (c.user_id = ? OR c.guide_id = ?) AND c.kind <> 'legacy' AND m.sender_id <> ? AND m.read_at IS NULL
			AND m.created_at > `+clearedSQL("c")+`
		GROUP BY m.conversation_id`, viewer, viewer, viewer, viewer).Scan(&rows).Error
	return rows, err
}

func (r *postgres) Profile(ctx context.Context, uid, viewer uuid.UUID) (*domain.Profile, error) {
	var p domain.Profile
	res := r.q(ctx).Raw(`SELECT u.id, u.role, u.username::text AS username, COALESCE(p.full_name, '') AS full_name, p.avatar_url, p.bio,
			p.country_code, p.city, p.preferred_language,
			u.email_verified_at IS NOT NULL AS email_verified, u.phone_verified_at IS NOT NULL AS phone_verified, u.created_at,
			(SELECT COUNT(*) FROM bookings b WHERE b.user_id = u.id AND b.status = 'completed') AS trips_completed,
			(SELECT COUNT(*) FROM reviews rv WHERE rv.user_id = u.id AND rv.is_visible) AS reviews_written,
			(SELECT COUNT(*) FROM bookings b WHERE b.status = 'completed'
				AND ((b.user_id = u.id AND b.guide_id = ?) OR (b.user_id = ? AND b.guide_id = u.id))) AS tours_with_viewer
		FROM users u LEFT JOIN user_profiles p ON p.user_id = u.id
		WHERE u.id = ? AND u.deleted_at IS NULL`, viewer, viewer, uid).Scan(&p)
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, domain.ErrConversationNotFound
	}
	return &p, nil
}

func (r *postgres) ClearFor(ctx context.Context, viewer uuid.UUID, ids []uuid.UUID) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	var n int64
	err := r.q(ctx).Transaction(func(tx *gorm.DB) error {
		now := time.Now().UTC()
		for _, side := range []struct{ who, col string }{{"user_id", "user_cleared_at"}, {"guide_id", "guide_cleared_at"}} {
			res := tx.Model(&domain.Conversation{}).Where("id IN ? AND "+side.who+" = ?", ids, viewer).
				Updates(map[string]any{side.col: now})
			if res.Error != nil {
				return res.Error
			}
			n += res.RowsAffected
		}
		return nil
	})
	return n, err
}

// Contacts: people the user chats with — direct conversations plus paid bookings (booking chat).
func (r *postgres) Contacts(ctx context.Context, uid uuid.UUID, limit int) ([]uuid.UUID, error) {
	var ids []uuid.UUID
	err := r.q(ctx).Raw(`SELECT id FROM (
			SELECT CASE WHEN user_id = ? THEN guide_id ELSE user_id END AS id, last_message_at AS at
			FROM conversations WHERE (user_id = ? OR guide_id = ?) AND kind <> 'legacy'
			UNION ALL
			SELECT CASE WHEN user_id = ? THEN guide_id ELSE user_id END, updated_at
			FROM bookings WHERE (user_id = ? OR guide_id = ?) AND payment_status = 'paid'
				AND status NOT IN ('completed', 'cancelled')
		) x GROUP BY id ORDER BY MAX(at) DESC NULLS LAST LIMIT ?`, uid, uid, uid, uid, uid, uid, limit).Scan(&ids).Error
	return ids, err
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// FindPeople runs the people search for one classified query (see domain.ClassifyPeopleQuery).
//
// Built for millions of accounts: step 1 picks at most `limit` candidate ids with ONE index-backed
// query per kind (no OR across columns, no leading-wildcard scans, no sort of a large match set);
// step 2 joins profile + "do we already chat" for just those few rows.
//
//	phone / email : unique btree lookups (users_phone_uq / users_email_uq)       → 0–1 rows
//	username      : exact match, then prefix walked in index order
//	                (users_username_search_idx: role + username COLLATE "C")    → stops after `limit`
//	name (guides) : pg_trgm GIN on user_profiles.full_name                       → bitmap index scan
func (r *postgres) FindPeople(ctx context.Context, viewer uuid.UUID, role string, q domain.PeopleQuery, limit int) ([]domain.PersonHit, error) {
	// the same predicate as the partial indexes, so the planner can use them
	const live = `u.status = 'active' AND u.deleted_at IS NULL`
	guideOK := `(u.role <> 'guide' OR EXISTS (SELECT 1 FROM guide_profiles gp WHERE gp.user_id = u.id))`

	var cand string
	var args []any
	switch q.By {
	case domain.MatchPhone:
		cand = `SELECT u.id, 0 AS rank, '' AS sort FROM users u WHERE u.phone = ? AND u.role = ? AND ` + live + ` AND u.id <> ?`
		args = []any{q.Value, role, viewer}
	case domain.MatchEmail:
		cand = `SELECT u.id, 0 AS rank, '' AS sort FROM users u WHERE u.email = ? AND u.role = ? AND ` + live + ` AND u.id <> ?`
		args = []any{q.Value, role, viewer}
	case domain.MatchUsername:
		// exact handle first, then the alphabetical prefix matches (index order, LIMIT stops the walk)
		cand = `(SELECT u.id, 0 AS rank, u.username::text AS sort FROM users u
				WHERE u.username = ? AND u.role = ? AND ` + live + ` AND u.id <> ?)
			UNION ALL
			(SELECT u.id, 1, u.username::text FROM users u
				WHERE u.role = ? AND ` + live + ` AND u.username IS NOT NULL
					AND (u.username::text COLLATE "C") LIKE ? AND u.username::text <> ? AND u.id <> ?
				ORDER BY (u.username::text COLLATE "C") LIMIT ?)`
		args = []any{q.Value, role, viewer, role, likeEscaper.Replace(q.Value) + "%", q.Value, viewer, limit}
	case domain.MatchName:
		cand = `SELECT u.id, 1 AS rank, p.full_name AS sort FROM user_profiles p JOIN users u ON u.id = p.user_id
			WHERE p.full_name ILIKE ? AND u.role = ? AND ` + live + ` AND u.id <> ?
			ORDER BY (p.full_name ILIKE ?) DESC, p.full_name LIMIT ?`
		args = []any{listing.Like(q.Value), role, viewer, likeEscaper.Replace(q.Value) + "%", limit}
	default:
		return nil, nil
	}

	var rows []domain.PersonHit
	err := r.q(ctx).Raw(`WITH cand AS (`+cand+`)
		SELECT u.id, u.role, u.username::text AS username, COALESCE(p.full_name, '') AS full_name, p.avatar_url,
			u.last_login_at, p.city, c.id AS conversation_id
		FROM cand
		JOIN users u ON u.id = cand.id
		LEFT JOIN user_profiles p ON p.user_id = u.id
		LEFT JOIN conversations c ON c.kind <> 'legacy'
			AND c.user_id = LEAST(u.id, ?::uuid) AND c.guide_id = GREATEST(u.id, ?::uuid)
		WHERE `+guideOK+`
		ORDER BY cand.rank, cand.sort
		LIMIT ?`, append(args, viewer, viewer, limit)...).Scan(&rows).Error
	return rows, err
}

func (r *postgres) TravellerActive(ctx context.Context, userID uuid.UUID) (bool, error) {
	var n int64
	err := r.q(ctx).Table("users").
		Where("id = ? AND role = 'user' AND status = 'active' AND deleted_at IS NULL", userID).Count(&n).Error
	return n > 0, err
}

func (r *postgres) Related(ctx context.Context, a, b uuid.UUID) (bool, error) {
	var ok bool
	err := r.q(ctx).Raw(`SELECT EXISTS (SELECT 1 FROM conversations WHERE (user_id = ? AND guide_id = ?) OR (user_id = ? AND guide_id = ?))
		OR EXISTS (SELECT 1 FROM bookings WHERE (user_id = ? AND guide_id = ?) OR (user_id = ? AND guide_id = ?))`,
		a, b, b, a, a, b, b, a).Scan(&ok).Error
	return ok, err
}

func (r *postgres) People(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]domain.Person, error) {
	out := map[uuid.UUID]domain.Person{}
	if len(ids) == 0 {
		return out, nil
	}
	var rows []domain.Person
	err := r.q(ctx).Raw(`SELECT u.id, u.role, u.username::text AS username, COALESCE(p.full_name, '') AS full_name, p.avatar_url, u.last_login_at
		FROM users u LEFT JOIN user_profiles p ON p.user_id = u.id WHERE u.id IN ?`, ids).Scan(&rows).Error
	for _, p := range rows {
		out[p.ID] = p
	}
	return out, err
}

func (r *postgres) Message(ctx context.Context, convID, msgID uuid.UUID) (*domain.Message, error) {
	var m domain.Message
	err := r.q(ctx).Where("id = ? AND conversation_id = ?", msgID, convID).Take(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, domain.ErrMessageNotFound
	}
	return &m, err
}

func (r *postgres) EditMessage(ctx context.Context, m *domain.Message, preview string) error {
	return r.q(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&domain.Message{}).Where("id = ?", m.ID).
			Updates(map[string]any{"body": m.Body, "masked": m.Masked, "edited_at": m.EditedAt}).Error; err != nil {
			return err
		}
		// the inbox preview follows when this is still the newest message
		return tx.Model(&domain.Conversation{}).
			Where(`id = ? AND NOT EXISTS (SELECT 1 FROM conversation_messages n WHERE n.conversation_id = ?
				AND (n.created_at, n.id) > (?, ?))`, m.ConversationID, m.ConversationID, m.CreatedAt, m.ID).
			Update("last_message_body", preview).Error
	})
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

func (r *postgres) Gigs(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]domain.Gig, error) {
	out := map[uuid.UUID]domain.Gig{}
	if len(ids) == 0 {
		return out, nil
	}
	var rows []domain.Gig
	err := r.q(ctx).Raw(`SELECT g.id, g.guide_id, g.title, g.cover_image_url, g.price, g.currency, g.pricing_type,
			g.duration_hours, g.max_group_size, g.rating_avg, g.rating_count, g.status, g.deleted_at, s.title AS spot_title
		FROM guide_gigs g LEFT JOIN tourist_spots s ON s.id = g.spot_id WHERE g.id IN ?`, ids).Scan(&rows).Error
	for _, g := range rows {
		out[g.ID] = g
	}
	return out, err
}

func (r *postgres) MessageByClientID(ctx context.Context, convID, sender, clientID uuid.UUID) (*domain.Message, error) {
	var m domain.Message
	err := r.q(ctx).Where("conversation_id = ? AND sender_id = ? AND client_id = ?", convID, sender, clientID).Take(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &m, err
}

func (r *postgres) Counts(ctx context.Context, c *domain.Conversation) (*domain.Counts, error) {
	var out domain.Counts
	err := r.q(ctx).Raw(`SELECT COUNT(*) FILTER (WHERE sender_id = ?) AS from_user, COUNT(*) FILTER (WHERE sender_id = ?) AS from_guide
		FROM conversation_messages WHERE conversation_id = ?`, c.UserID, c.GuideID, c.ID).Scan(&out).Error
	return &out, err
}

func (r *postgres) HasBooking(ctx context.Context, userID, guideID uuid.UUID) (bool, error) {
	var n int64
	err := r.q(ctx).Table("bookings").
		Where("user_id = ? AND guide_id = ? AND status IN ('accepted', 'completed')", userID, guideID).Limit(1).Count(&n).Error
	return n > 0, err
}

func (r *postgres) BookedPairs(ctx context.Context, keys []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(keys) == 0 {
		return out, nil
	}
	var rows []string
	err := r.q(ctx).Raw(`SELECT DISTINCT user_id::text || ':' || guide_id::text FROM bookings
		WHERE status IN ('accepted', 'completed') AND user_id::text || ':' || guide_id::text IN ?`, keys).Scan(&rows).Error
	for _, k := range rows {
		out[k] = true
	}
	return out, err
}

func (r *postgres) SetBlocked(ctx context.Context, convID uuid.UUID, by *uuid.UUID) error {
	var at *time.Time
	if by != nil {
		now := time.Now().UTC()
		at = &now
	}
	return r.q(ctx).Model(&domain.Conversation{}).Where("id = ?", convID).
		Updates(map[string]any{"blocked_by": by, "blocked_at": at}).Error
}

func (r *postgres) AddReport(ctx context.Context, rep *domain.Report) (bool, error) {
	res := r.q(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(rep)
	return res.RowsAffected > 0, res.Error
}

func (r *postgres) Contact(ctx context.Context, userID uuid.UUID) (*domain.Contact, error) {
	var c domain.Contact
	err := r.q(ctx).Raw(`SELECT u.email::text AS email, u.email_verified_at IS NOT NULL AS verified, COALESCE(p.full_name, '') AS full_name
		FROM users u LEFT JOIN user_profiles p ON p.user_id = u.id
		WHERE u.id = ? AND u.status = 'active' AND u.deleted_at IS NULL`, userID).Scan(&c).Error
	return &c, err
}

func (r *postgres) GuideStats(ctx context.Context, guideID uuid.UUID) (*domain.GuideStats, error) {
	var s domain.GuideStats
	err := r.q(ctx).Raw(`WITH asked AS (
			SELECT c.id, MIN(m.created_at) AS at
			FROM conversations c JOIN conversation_messages m ON m.conversation_id = c.id AND m.sender_id = c.user_id
			WHERE c.kind = 'legacy' AND c.guide_id = ? AND m.created_at > now() - interval '90 days'
			GROUP BY c.id
		)
		SELECT COUNT(*) AS asked,
			COUNT(r.at) AS replied,
			AVG(EXTRACT(EPOCH FROM r.at - a.at) / 60) AS avg_minutes,
			(SELECT MAX(b.end_date)::timestamptz FROM bookings b WHERE b.guide_id = ? AND b.status = 'completed') AS last_tour_at
		FROM asked a
		LEFT JOIN LATERAL (
			SELECT MIN(m.created_at) AS at FROM conversation_messages m
			WHERE m.conversation_id = a.id AND m.sender_id = ? AND m.created_at > a.at
		) r ON true`, guideID, guideID, guideID).Scan(&s).Error
	return &s, err
}
