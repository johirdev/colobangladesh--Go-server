// Package service holds the group-chat use cases.
//
// Rules:
//   - groups are peer groups: a traveller's group holds only travellers, a guide's group only guides
//     (kind follows the creator's verified role; people of another role are silently skipped);
//   - 1–200 members. The creator is the owner; the owner and admins manage the name, photo, members and
//     pins; only the owner deletes the group or demotes an admin. When the owner leaves, the
//     longest-standing admin (else member) becomes owner; when the last member leaves the group is deleted;
//   - only members read or write; everyone else gets 404 (existence is not revealed);
//   - every body / name is validated (safe_text: no HTML / script) and sanitised (control, bidi and
//     zero-width characters removed); the web app renders plain text only;
//   - sends are idempotent by client_id (retries / offline queue never duplicate);
//   - member changes run in one transaction under a row lock on the group, so the 200 cap holds under
//     concurrency; read state is one timestamp per member (no per-message read rows);
//   - each message is published once to all member rooms (`group:new`); offline, unmuted members get
//     at most one inbox notification per group every 30 minutes.
package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"mime/multipart"
	"strings"
	"time"
	"unicode/utf8"

	chatdomain "cholobangladesh-server/internal/modules/chat/domain"
	chatsvc "cholobangladesh-server/internal/modules/chat/service"
	"cholobangladesh-server/internal/modules/group/domain"
	"cholobangladesh-server/internal/modules/group/dto"
	"cholobangladesh-server/internal/platform/realtime"
	"cholobangladesh-server/internal/platform/storage"
	"cholobangladesh-server/internal/shared"
	"cholobangladesh-server/pkg/imageutil"
	"cholobangladesh-server/pkg/listing"
	"cholobangladesh-server/pkg/response"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

type Service struct {
	repo      domain.Repository
	rdb       *redis.Client
	notify    shared.Notifier
	storage   *storage.Cloudinary // nil = photo upload unavailable
	maxUpload int64
}

func New(repo domain.Repository, rdb *redis.Client, notify shared.Notifier, st *storage.Cloudinary, maxUpload int64) *Service {
	return &Service{repo: repo, rdb: rdb, notify: notify, storage: st, maxUpload: maxUpload}
}

const alertEvery = 30 * time.Minute

func kindFor(role string) (string, bool) {
	switch role {
	case shared.RoleUser:
		return "user", true
	case shared.RoleGuide:
		return "guide", true
	}
	return "", false
}

func roleFor(kind string) string {
	if kind == "guide" {
		return shared.RoleGuide
	}
	return shared.RoleUser
}

// ------------------------------------------------------------------ groups

func (s *Service) Create(ctx context.Context, viewer uuid.UUID, role string, req dto.GroupCreateRequest) (*dto.GroupDetail, error) {
	kind, ok := kindFor(role)
	if !ok {
		return nil, domain.ErrCannotChat
	}
	name, err := cleanName(req.Name)
	if err != nil {
		return nil, err
	}
	ids := parseIDs(req.MemberIDs, viewer)
	if len(ids) > domain.MaxMembers-1 {
		return nil, domain.ErrGroupFull
	}
	people, err := s.repo.People(ctx, ids, role)
	if err != nil {
		return nil, err
	}
	members := make([]uuid.UUID, 0, len(people))
	for _, p := range people {
		members = append(members, p.ID)
	}
	now := time.Now().UTC()
	g := &domain.Group{ID: uuid.Must(uuid.NewV7()), Kind: kind, Name: name, CreatedBy: &viewer, CreatedAt: now, UpdatedAt: now}
	if err := s.repo.Create(ctx, g, viewer, members); err != nil {
		return nil, err
	}
	actor := s.nameOf(ctx, viewer)
	s.system(ctx, g.ID, fmt.Sprintf("%s created the group “%s”", actor, name))
	if len(people) > 0 {
		s.system(ctx, g.ID, fmt.Sprintf("%s added %s", actor, listNames(people)))
	}
	s.pushUpdated(ctx, g.ID, append(members, viewer))
	return s.Detail(ctx, viewer, g.ID)
}

func (s *Service) List(ctx context.Context, viewer uuid.UUID, q dto.GroupListQuery) (response.Page[dto.Group], error) {
	res, err := s.repo.List(ctx, domain.Filter{Viewer: viewer, Params: q.Params})
	if err != nil {
		return response.Page[dto.Group]{}, err
	}
	names := s.lastSenders(ctx, res.Items)
	return listing.Map(res, func(g *domain.Group) dto.Group { return toGroup(g, viewer, names) }), nil
}

func (s *Service) Detail(ctx context.Context, viewer, id uuid.UUID) (*dto.GroupDetail, error) {
	g, err := s.member(ctx, viewer, id)
	if err != nil {
		return nil, err
	}
	list, err := s.repo.Members(ctx, id)
	if err != nil {
		return nil, err
	}
	ids := make([]uuid.UUID, len(list))
	for i, m := range list {
		ids[i] = m.UserID
	}
	pres := realtime.Presences(ctx, s.rdb, ids)
	out := &dto.GroupDetail{Group: toGroup(g, viewer, s.lastSenders(ctx, []domain.Group{*g})), Members: make([]dto.GroupMember, len(list))}
	for i, m := range list {
		out.Members[i] = dto.GroupMember{
			GroupPerson: person(m.UserID, m.FullName, m.Username, m.AvatarURL, pres[m.UserID], m.LastLoginAt),
			Role:        m.Role,
			JoinedAt:    m.JoinedAt, LastReadAt: m.LastReadAt,
		}
	}
	return out, nil
}

func (s *Service) Unread(ctx context.Context, viewer uuid.UUID) (*dto.GroupUnread, error) {
	rows, err := s.repo.Unread(ctx, viewer)
	if err != nil {
		return nil, err
	}
	out := &dto.GroupUnread{Groups: make(map[string]int64, len(rows))}
	for _, r := range rows {
		if r.Count > 0 {
			out.Groups[r.GroupID.String()] = r.Count
			out.Total += r.Count
		}
	}
	return out, nil
}

func (s *Service) Rename(ctx context.Context, viewer, id uuid.UUID, req dto.GroupUpdateRequest) (*dto.GroupDetail, error) {
	g, err := s.admin(ctx, viewer, id)
	if err != nil {
		return nil, err
	}
	name, err := cleanName(req.Name)
	if err != nil {
		return nil, err
	}
	if name != g.Name {
		if err := s.repo.Update(ctx, id, map[string]any{"name": name}); err != nil {
			return nil, err
		}
		s.system(ctx, id, fmt.Sprintf("%s renamed the group to “%s”", s.nameOf(ctx, viewer), name))
		s.pushUpdated(ctx, id, nil)
	}
	return s.Detail(ctx, viewer, id)
}

func (s *Service) UploadPhoto(ctx context.Context, viewer, id uuid.UUID, fh *multipart.FileHeader) (*dto.GroupDetail, error) {
	if _, err := s.admin(ctx, viewer, id); err != nil {
		return nil, err
	}
	if s.storage == nil {
		return nil, domain.ErrStorage
	}
	img, err := imageutil.Read(fh, s.maxUpload, 100)
	if err != nil {
		return nil, err
	}
	up, err := s.storage.UploadPublic(ctx, img.Data, "groups", id.String())
	if err != nil {
		slog.Error("group photo upload failed", "err", err)
		return nil, domain.ErrStorage
	}
	if err := s.repo.Update(ctx, id, map[string]any{"photo_url": up.URL, "photo_public_id": up.PublicID}); err != nil {
		return nil, err
	}
	s.system(ctx, id, s.nameOf(ctx, viewer)+" changed the group photo")
	s.pushUpdated(ctx, id, nil)
	return s.Detail(ctx, viewer, id)
}

func (s *Service) DeletePhoto(ctx context.Context, viewer, id uuid.UUID) (*dto.GroupDetail, error) {
	g, err := s.admin(ctx, viewer, id)
	if err != nil {
		return nil, err
	}
	if g.PhotoURL == nil {
		return s.Detail(ctx, viewer, id)
	}
	s.dropPhoto(ctx, g)
	if err := s.repo.Update(ctx, id, map[string]any{"photo_url": nil, "photo_public_id": nil}); err != nil {
		return nil, err
	}
	s.system(ctx, id, s.nameOf(ctx, viewer)+" removed the group photo")
	s.pushUpdated(ctx, id, nil)
	return s.Detail(ctx, viewer, id)
}

// Delete: owner only. Members get `group:removed`; the history goes with the group.
func (s *Service) Delete(ctx context.Context, viewer, id uuid.UUID) error {
	g, err := s.member(ctx, viewer, id)
	if err != nil {
		return err
	}
	if g.MyRole != domain.RoleOwner {
		return domain.ErrNotOwner
	}
	ids, err := s.repo.MemberIDs(ctx, id)
	if err != nil {
		return err
	}
	if err := s.repo.SoftDelete(ctx, id); err != nil {
		return err
	}
	s.dropPhoto(ctx, g)
	s.notify.Push(ctx, rooms(ids), realtime.EvGroupRemoved, map[string]any{"group_id": id.String(), "reason": "deleted"})
	return nil
}

func (s *Service) Mute(ctx context.Context, viewer, id uuid.UUID, muted bool) error {
	if _, err := s.member(ctx, viewer, id); err != nil {
		return err
	}
	return s.repo.SetMuted(ctx, id, viewer, muted)
}

// ------------------------------------------------------------------ members

func (s *Service) AddMembers(ctx context.Context, viewer, id uuid.UUID, req dto.GroupAddMembersRequest) (*dto.GroupDetail, error) {
	g, err := s.admin(ctx, viewer, id)
	if err != nil {
		return nil, err
	}
	people, err := s.repo.People(ctx, parseIDs(req.UserIDs, viewer), roleFor(g.Kind))
	if err != nil {
		return nil, err
	}
	if len(people) == 0 {
		return nil, domain.ErrNoValidPeople
	}
	ids := make([]uuid.UUID, len(people))
	byID := make(map[uuid.UUID]domain.Person, len(people))
	for i, p := range people {
		ids[i], byID[p.ID] = p.ID, p
	}
	added, err := s.repo.AddMembers(ctx, id, viewer, ids)
	if err != nil {
		return nil, err
	}
	if len(added) > 0 {
		list := make([]domain.Person, len(added))
		for i, a := range added {
			list[i] = byID[a]
		}
		s.system(ctx, id, fmt.Sprintf("%s added %s", s.nameOf(ctx, viewer), listNames(list)))
		s.pushUpdated(ctx, id, nil)
	}
	return s.Detail(ctx, viewer, id)
}

// RemoveMember: admins remove members; only the owner removes an admin; nobody removes the owner.
func (s *Service) RemoveMember(ctx context.Context, viewer, id, target uuid.UUID) (*dto.GroupDetail, error) {
	if target == viewer {
		return nil, domain.ErrUseLeave
	}
	g, err := s.admin(ctx, viewer, id)
	if err != nil {
		return nil, err
	}
	m, err := s.repo.Member(ctx, id, target)
	if err != nil {
		return nil, err
	}
	if m == nil {
		return s.Detail(ctx, viewer, id)
	}
	if m.Role == domain.RoleOwner {
		return nil, domain.ErrOwnerProtected
	}
	if m.Role == domain.RoleAdmin && g.MyRole != domain.RoleOwner {
		return nil, domain.ErrAdminProtected
	}
	if _, _, err := s.repo.RemoveMember(ctx, id, target); err != nil {
		return nil, err
	}
	s.system(ctx, id, fmt.Sprintf("%s removed %s", s.nameOf(ctx, viewer), orSomeone(m.FullName)))
	s.notify.Push(ctx, []string{realtime.UserRoom(target)}, realtime.EvGroupRemoved, map[string]any{"group_id": id.String(), "reason": "removed"})
	s.pushUpdated(ctx, id, nil)
	return s.Detail(ctx, viewer, id)
}

// Leave the group. The owner's role passes on; the last one out deletes the group.
func (s *Service) Leave(ctx context.Context, viewer, id uuid.UUID) error {
	g, err := s.member(ctx, viewer, id)
	if err != nil {
		return err
	}
	name := s.nameOf(ctx, viewer)
	newOwner, left, err := s.repo.RemoveMember(ctx, id, viewer)
	if err != nil {
		return err
	}
	s.notify.Push(ctx, []string{realtime.UserRoom(viewer)}, realtime.EvGroupRemoved, map[string]any{"group_id": id.String(), "reason": "left"})
	if left == 0 {
		s.dropPhoto(ctx, g)
		return s.repo.SoftDelete(ctx, id)
	}
	s.system(ctx, id, name+" left the group")
	if newOwner != nil {
		s.system(ctx, id, s.nameOf(ctx, *newOwner)+" is now the group owner")
	}
	s.pushUpdated(ctx, id, nil)
	return nil
}

// SetRole: admins make a member admin; only the owner turns an admin back into a member.
func (s *Service) SetRole(ctx context.Context, viewer, id, target uuid.UUID, req dto.GroupRoleRequest) (*dto.GroupDetail, error) {
	g, err := s.admin(ctx, viewer, id)
	if err != nil {
		return nil, err
	}
	m, err := s.repo.Member(ctx, id, target)
	if err != nil {
		return nil, err
	}
	if m == nil {
		return nil, domain.ErrGroupNotFound
	}
	if m.Role == domain.RoleOwner {
		return nil, domain.ErrOwnerProtected
	}
	if m.Role == req.Role {
		return s.Detail(ctx, viewer, id)
	}
	if req.Role == domain.RoleMember && g.MyRole != domain.RoleOwner {
		return nil, domain.ErrAdminProtected
	}
	if err := s.repo.SetRole(ctx, id, target, req.Role); err != nil {
		return nil, err
	}
	actor, who := s.nameOf(ctx, viewer), orSomeone(m.FullName)
	if req.Role == domain.RoleAdmin {
		s.system(ctx, id, fmt.Sprintf("%s made %s an admin", actor, who))
	} else {
		s.system(ctx, id, fmt.Sprintf("%s removed %s as admin", actor, who))
	}
	s.pushUpdated(ctx, id, nil)
	return s.Detail(ctx, viewer, id)
}

// ------------------------------------------------------------------ messages

// Messages: the newest page (older with `before`), returned oldest → newest; the latest page marks the group read.
func (s *Service) Messages(ctx context.Context, viewer, id uuid.UUID, q dto.GroupMessagesQuery) ([]dto.GroupMessage, error) {
	if _, err := s.member(ctx, viewer, id); err != nil {
		return nil, err
	}
	var before *time.Time
	if q.Before != "" {
		t, err := time.Parse(time.RFC3339Nano, q.Before)
		if err != nil {
			return nil, domain.ErrMessageNotFound
		}
		before = &t
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 50
	}
	list, err := s.repo.Messages(ctx, id, before, limit)
	if err != nil {
		return nil, err
	}
	if before == nil {
		_ = s.repo.MarkRead(ctx, id, viewer, time.Now().UTC())
	}
	for i, j := 0, len(list)-1; i < j; i, j = i+1, j-1 { // oldest → newest, like the direct chat
		list[i], list[j] = list[j], list[i]
	}
	return s.toMessages(ctx, list), nil
}

func (s *Service) Read(ctx context.Context, viewer, id uuid.UUID) error {
	if _, err := s.member(ctx, viewer, id); err != nil {
		return err
	}
	return s.repo.MarkRead(ctx, id, viewer, time.Now().UTC())
}

func (s *Service) Send(ctx context.Context, viewer, id uuid.UUID, req dto.GroupSendRequest) (*dto.GroupMessage, error) {
	g, err := s.member(ctx, viewer, id)
	if err != nil {
		return nil, err
	}
	var cid *uuid.UUID
	if c, err := uuid.Parse(req.ClientID); err == nil {
		cid = &c
		if prev, err := s.repo.MessageByClientID(ctx, id, viewer, c); err != nil {
			return nil, err
		} else if prev != nil {
			return &s.toMessages(ctx, []domain.Message{*prev})[0], nil
		}
	}
	body := chatsvc.Sanitize(req.Body)
	if body == "" {
		return nil, domain.ErrEmptyMessage
	}
	if utf8.RuneCountInString(body) > domain.MaxBody {
		body = string([]rune(body)[:domain.MaxBody])
	}
	m := &domain.Message{ID: uuid.Must(uuid.NewV7()), GroupID: id, SenderID: &viewer, Kind: domain.KindText, Body: body,
		ClientID: cid, CreatedAt: time.Now().UTC()}
	if err := s.repo.AddMessage(ctx, m, clip(body, 200)); err != nil {
		if cid != nil && errors.Is(err, gorm.ErrDuplicatedKey) {
			if prev, _ := s.repo.MessageByClientID(ctx, id, viewer, *cid); prev != nil {
				return &s.toMessages(ctx, []domain.Message{*prev})[0], nil
			}
		}
		return nil, err
	}
	_ = s.repo.MarkRead(ctx, id, viewer, m.CreatedAt)
	out := s.toMessages(ctx, []domain.Message{*m})[0]

	aud, err := s.repo.Audience(ctx, id)
	if err != nil {
		slog.Warn("group audience", "err", err)
		return &out, nil
	}
	ids := make([]uuid.UUID, len(aud))
	for i, a := range aud {
		ids[i] = a.UserID
	}
	s.notify.Push(ctx, rooms(ids), realtime.EvGroupNew, out) // one publish for the whole group
	s.alertOffline(ctx, g, viewer, out, aud)
	return &out, nil
}

// alertOffline: offline, unmuted members get one inbox notification per group every 30 minutes.
func (s *Service) alertOffline(ctx context.Context, g *domain.Group, sender uuid.UUID, m dto.GroupMessage, aud []domain.Recipient) {
	ids := make([]uuid.UUID, 0, len(aud))
	for _, a := range aud {
		if a.UserID != sender && !a.Muted {
			ids = append(ids, a.UserID)
		}
	}
	if len(ids) == 0 || s.rdb == nil {
		return
	}
	pres := realtime.Presences(ctx, s.rdb, ids)
	pipe := s.rdb.Pipeline()
	cand := make([]uuid.UUID, 0, len(ids))
	cmds := make([]*redis.BoolCmd, 0, len(ids))
	for _, id := range ids {
		if pres[id].Online {
			continue
		}
		cand = append(cand, id)
		cmds = append(cmds, pipe.SetNX(ctx, "grp:alert:"+g.ID.String()+":"+id.String(), 1, alertEvery))
	}
	if len(cand) == 0 {
		return
	}
	if _, err := pipe.Exec(ctx); err != nil && !errors.Is(err, redis.Nil) {
		slog.Warn("group alert throttle", "err", err)
		return
	}
	to := make([]uuid.UUID, 0, len(cand))
	for i, c := range cmds {
		if c.Val() {
			to = append(to, cand[i])
		}
	}
	if len(to) == 0 {
		return
	}
	who := "Someone"
	if m.Sender != nil && m.Sender.FullName != "" {
		who = firstName(m.Sender.FullName)
	}
	link := "/account/messages?group=" + g.ID.String()
	if g.Kind == "guide" {
		link = "/guide/messages?group=" + g.ID.String()
	}
	s.notify.Notify(ctx, to, shared.Notification{
		Type: "group.message", Title: g.Name, Body: who + ": " + clip(m.Body, 120), Link: link,
		Data: map[string]any{"group_id": g.ID.String(), "message_id": m.ID},
	})
}

// Edit my own text message within 15 minutes.
func (s *Service) Edit(ctx context.Context, viewer, id, msgID uuid.UUID, req dto.GroupEditRequest) (*dto.GroupMessage, error) {
	if _, err := s.member(ctx, viewer, id); err != nil {
		return nil, err
	}
	m, err := s.repo.Message(ctx, id, msgID)
	if err != nil {
		return nil, err
	}
	if m.SenderID == nil || *m.SenderID != viewer {
		return nil, domain.ErrNotYourMessage
	}
	if m.Kind != domain.KindText || m.DeletedAt != nil {
		return nil, domain.ErrNotEditable
	}
	if time.Since(m.CreatedAt) > domain.EditWindow {
		return nil, domain.ErrEditWindowOver
	}
	body := chatsvc.Sanitize(req.Body)
	if body == "" {
		return nil, domain.ErrEmptyMessage
	}
	if body == m.Body {
		return &s.toMessages(ctx, []domain.Message{*m})[0], nil
	}
	now := time.Now().UTC()
	preview := clip(body, 200)
	if err := s.repo.UpdateMessage(ctx, m, map[string]any{"body": body, "edited_at": now}, &preview); err != nil {
		return nil, err
	}
	m.Body, m.EditedAt = body, &now
	return s.changed(ctx, id, "edited", m), nil
}

// Unsend: the author removes their message; admins remove anyone's (moderation). The bubble stays
// as "message removed".
func (s *Service) Unsend(ctx context.Context, viewer, id, msgID uuid.UUID) (*dto.GroupMessage, error) {
	g, err := s.member(ctx, viewer, id)
	if err != nil {
		return nil, err
	}
	m, err := s.repo.Message(ctx, id, msgID)
	if err != nil {
		return nil, err
	}
	mine := m.SenderID != nil && *m.SenderID == viewer
	if !mine && !domain.CanManage(g.MyRole) {
		return nil, domain.ErrNotYourMessage
	}
	if m.Kind != domain.KindText {
		return nil, domain.ErrNotEditable
	}
	if m.DeletedAt != nil {
		return &s.toMessages(ctx, []domain.Message{*m})[0], nil
	}
	now := time.Now().UTC()
	preview := "Message removed"
	if err := s.repo.UpdateMessage(ctx, m, map[string]any{"body": "", "deleted_at": now, "pinned_at": nil, "pinned_by": nil}, &preview); err != nil {
		return nil, err
	}
	m.Body, m.DeletedAt, m.PinnedAt, m.PinnedBy = "", &now, nil, nil
	return s.changed(ctx, id, "deleted", m), nil
}

// Pin / unpin a message (admins). Up to 20 pins per group.
func (s *Service) Pin(ctx context.Context, viewer, id, msgID uuid.UUID, pin bool) (*dto.GroupMessage, error) {
	if _, err := s.admin(ctx, viewer, id); err != nil {
		return nil, err
	}
	m, err := s.repo.Message(ctx, id, msgID)
	if err != nil {
		return nil, err
	}
	if m.Kind != domain.KindText || m.DeletedAt != nil {
		return nil, domain.ErrNotEditable
	}
	if pin == (m.PinnedAt != nil) {
		return &s.toMessages(ctx, []domain.Message{*m})[0], nil
	}
	fields := map[string]any{"pinned_at": nil, "pinned_by": nil}
	if pin {
		n, err := s.repo.CountPins(ctx, id)
		if err != nil {
			return nil, err
		}
		if n >= domain.MaxPins {
			return nil, domain.ErrTooManyPins
		}
		now := time.Now().UTC()
		fields = map[string]any{"pinned_at": now, "pinned_by": viewer}
		m.PinnedAt, m.PinnedBy = &now, &viewer
	} else {
		m.PinnedAt, m.PinnedBy = nil, nil
	}
	if err := s.repo.UpdateMessage(ctx, m, fields, nil); err != nil {
		return nil, err
	}
	action := "unpinned"
	if pin {
		action = "pinned"
		s.system(ctx, id, fmt.Sprintf("%s pinned a message: “%s”", s.nameOf(ctx, viewer), clip(m.Body, 60)))
	}
	return s.changed(ctx, id, action, m), nil
}

func (s *Service) Pins(ctx context.Context, viewer, id uuid.UUID) ([]dto.GroupMessage, error) {
	if _, err := s.member(ctx, viewer, id); err != nil {
		return nil, err
	}
	list, err := s.repo.Pins(ctx, id)
	if err != nil {
		return nil, err
	}
	return s.toMessages(ctx, list), nil
}

// React: one emoji per member per message (👍 ❤️ 😂 😮 😢 🙏); "" removes mine. Every member
// receives the message's full reaction list once (`group:reaction`).
func (s *Service) React(ctx context.Context, viewer, id, msgID uuid.UUID, emoji string) (*dto.GroupReactionUpdate, error) {
	if _, err := s.member(ctx, viewer, id); err != nil {
		return nil, err
	}
	if emoji != "" {
		if emoji = chatdomain.NormalizeReaction(emoji); emoji == "" {
			return nil, domain.ErrBadReaction
		}
	}
	m, err := s.repo.Message(ctx, id, msgID)
	if err != nil {
		return nil, err
	}
	if m.Kind != domain.KindText || m.DeletedAt != nil {
		return nil, domain.ErrNotEditable
	}
	if err := s.repo.SetReaction(ctx, msgID, viewer, emoji); err != nil {
		return nil, err
	}
	reacts, err := s.repo.Reactions(ctx, []uuid.UUID{msgID})
	if err != nil {
		return nil, err
	}
	ids := make([]uuid.UUID, 0, len(reacts[msgID]))
	for _, r := range reacts[msgID] {
		ids = append(ids, r.UserID)
	}
	people, _ := s.repo.Senders(ctx, ids)
	out := &dto.GroupReactionUpdate{GroupID: id.String(), MessageID: msgID.String(), Reactions: toReactions(reacts[msgID], people)}
	if members, err := s.repo.MemberIDs(ctx, id); err == nil {
		s.notify.Push(ctx, rooms(members), realtime.EvGroupReaction, out)
	}
	return out, nil
}

func toReactions(list []domain.Reaction, people map[uuid.UUID]domain.Person) []dto.GroupReaction {
	out := make([]dto.GroupReaction, len(list))
	for i, r := range list {
		out[i] = dto.GroupReaction{Emoji: r.Emoji, UserID: r.UserID.String(), FullName: orSomeone(people[r.UserID].FullName)}
	}
	return out
}

// Typing: live only, to the other members.
func (s *Service) Typing(ctx context.Context, viewer, id uuid.UUID) error {
	if _, err := s.member(ctx, viewer, id); err != nil {
		return err
	}
	ids, err := s.repo.MemberIDs(ctx, id)
	if err != nil {
		return err
	}
	others := ids[:0]
	for _, u := range ids {
		if u != viewer {
			others = append(others, u)
		}
	}
	s.notify.Push(ctx, rooms(others), realtime.EvGroupTyping,
		map[string]any{"group_id": id.String(), "user_id": viewer.String(), "name": firstName(s.nameOf(ctx, viewer))})
	return nil
}

// ------------------------------------------------------------------ helpers

// member loads the group for a member; non-members get 404 (existence not revealed).
func (s *Service) member(ctx context.Context, viewer, id uuid.UUID) (*domain.Group, error) {
	g, err := s.repo.Get(ctx, id, viewer)
	if err != nil {
		return nil, err
	}
	if g.MyRole == "" {
		return nil, domain.ErrGroupNotFound
	}
	return g, nil
}

func (s *Service) admin(ctx context.Context, viewer, id uuid.UUID) (*domain.Group, error) {
	g, err := s.member(ctx, viewer, id)
	if err != nil {
		return nil, err
	}
	if !domain.CanManage(g.MyRole) {
		return nil, domain.ErrNotAdmin
	}
	return g, nil
}

// system stores a system line ("Rahim added Karim") and pushes it like a message.
func (s *Service) system(ctx context.Context, id uuid.UUID, body string) {
	body = clip(body, domain.MaxBody)
	m := &domain.Message{ID: uuid.Must(uuid.NewV7()), GroupID: id, Kind: domain.KindSystem, Body: body, CreatedAt: time.Now().UTC()}
	if err := s.repo.AddMessage(ctx, m, clip(body, 200)); err != nil {
		slog.Warn("group system message", "err", err)
		return
	}
	if ids, err := s.repo.MemberIDs(ctx, id); err == nil {
		s.notify.Push(ctx, rooms(ids), realtime.EvGroupNew, s.toMessages(ctx, []domain.Message{*m})[0])
	}
}

// changed pushes `group:message` (edited / deleted / pinned / unpinned) to every member.
func (s *Service) changed(ctx context.Context, id uuid.UUID, action string, m *domain.Message) *dto.GroupMessage {
	out := s.toMessages(ctx, []domain.Message{*m})[0]
	if ids, err := s.repo.MemberIDs(ctx, id); err == nil {
		s.notify.Push(ctx, rooms(ids), realtime.EvGroupMessage, dto.GroupMessageEvent{Action: action, Message: out})
	}
	return &out
}

// pushUpdated tells members (plus `extra`) to refetch the group (name, photo, members, roles).
func (s *Service) pushUpdated(ctx context.Context, id uuid.UUID, extra []uuid.UUID) {
	ids, err := s.repo.MemberIDs(ctx, id)
	if err != nil {
		return
	}
	s.notify.Push(ctx, rooms(append(ids, extra...)), realtime.EvGroupUpdated, map[string]any{"group_id": id.String()})
}

func (s *Service) dropPhoto(ctx context.Context, g *domain.Group) {
	if g.PhotoPublicID != nil && s.storage != nil {
		if err := s.storage.Delete(ctx, *g.PhotoPublicID, false); err != nil {
			slog.Warn("group photo delete failed", "err", err)
		}
	}
}

func (s *Service) nameOf(ctx context.Context, id uuid.UUID) string {
	m, _ := s.repo.Senders(ctx, []uuid.UUID{id})
	return orSomeone(m[id].FullName)
}

func (s *Service) lastSenders(ctx context.Context, list []domain.Group) map[uuid.UUID]domain.Person {
	ids := make([]uuid.UUID, 0, len(list))
	for _, g := range list {
		if g.LastSenderID != nil {
			ids = append(ids, *g.LastSenderID)
		}
	}
	m, _ := s.repo.Senders(ctx, ids)
	return m
}

func (s *Service) toMessages(ctx context.Context, list []domain.Message) []dto.GroupMessage {
	ids := make([]uuid.UUID, 0, len(list))
	seen := map[uuid.UUID]bool{}
	add := func(id uuid.UUID) {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	msgIDs := make([]uuid.UUID, 0, len(list))
	for _, m := range list {
		if m.SenderID != nil {
			add(*m.SenderID)
		}
		if m.Kind == domain.KindText && m.DeletedAt == nil {
			msgIDs = append(msgIDs, m.ID)
		}
	}
	reacts, _ := s.repo.Reactions(ctx, msgIDs) // one query for the whole page
	for _, rs := range reacts {
		for _, r := range rs {
			add(r.UserID)
		}
	}
	people, _ := s.repo.Senders(ctx, ids)
	out := make([]dto.GroupMessage, len(list))
	for i, m := range list {
		d := dto.GroupMessage{ID: m.ID.String(), GroupID: m.GroupID.String(), Kind: m.Kind, Body: m.Body,
			EditedAt: m.EditedAt, Deleted: m.DeletedAt != nil, PinnedAt: m.PinnedAt, CreatedAt: m.CreatedAt}
		if m.SenderID != nil {
			d.SenderID = m.SenderID.String()
			p := people[*m.SenderID]
			d.Sender = &dto.GroupPerson{ID: d.SenderID, FullName: orSomeone(p.FullName), Username: deref(p.Username), AvatarURL: p.AvatarURL}
		}
		if m.ClientID != nil {
			c := m.ClientID.String()
			d.ClientID = &c
		}
		if m.PinnedBy != nil {
			pb := m.PinnedBy.String()
			d.PinnedBy = &pb
		}
		d.Reactions = toReactions(reacts[m.ID], people)
		out[i] = d
	}
	return out
}

func toGroup(g *domain.Group, viewer uuid.UUID, names map[uuid.UUID]domain.Person) dto.Group {
	out := dto.Group{ID: g.ID.String(), Kind: g.Kind, Name: g.Name, PhotoURL: g.PhotoURL, MemberCount: g.MemberCount,
		MyRole: g.MyRole, Muted: g.MyMuted, Unread: g.Unread, CreatedAt: g.CreatedAt}
	if g.LastMessageAt != nil {
		lm := &dto.GroupLastMessage{Body: deref(g.LastMessageBody), Kind: deref(g.LastMessageKind), CreatedAt: *g.LastMessageAt}
		if g.LastSenderID != nil {
			lm.Mine = *g.LastSenderID == viewer
			lm.SenderName = firstName(names[*g.LastSenderID].FullName)
		}
		out.LastMessage = lm
	}
	return out
}

func person(id uuid.UUID, name string, username, avatar *string, p realtime.Presence, lastLogin *time.Time) dto.GroupPerson {
	seen := p.LastSeen
	if seen == nil {
		seen = lastLogin
	}
	return dto.GroupPerson{ID: id.String(), FullName: orSomeone(name), Username: deref(username), AvatarURL: avatar, Online: p.Online, LastSeenAt: seen}
}

func rooms(ids []uuid.UUID) []string {
	out := make([]string, 0, len(ids))
	seen := make(map[uuid.UUID]bool, len(ids))
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			out = append(out, realtime.UserRoom(id))
		}
	}
	return out
}

// parseIDs: valid, distinct ids other than me.
func parseIDs(raw []string, me uuid.UUID) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(raw))
	seen := map[uuid.UUID]bool{me: true}
	for _, r := range raw {
		if id, err := uuid.Parse(r); err == nil && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

func cleanName(raw string) (string, error) {
	name := strings.Join(strings.Fields(chatsvc.Sanitize(raw)), " ")
	if name == "" || utf8.RuneCountInString(name) > domain.MaxNameLen {
		return "", domain.ErrBadName
	}
	return name, nil
}

// listNames: "Karim", "Karim and Rasel", "Karim, Rasel and 3 others".
func listNames(list []domain.Person) string {
	names := make([]string, 0, 2)
	for i, p := range list {
		if i == 2 {
			break
		}
		names = append(names, orSomeone(p.FullName))
	}
	switch n := len(list); {
	case n == 1:
		return names[0]
	case n == 2:
		return names[0] + " and " + names[1]
	default:
		other := "others"
		if n-2 == 1 {
			other = "other"
		}
		return fmt.Sprintf("%s, %s and %d %s", names[0], names[1], n-2, other)
	}
}

func firstName(full string) string {
	if f := strings.Fields(full); len(f) > 0 {
		return f[0]
	}
	return full
}

func orSomeone(s string) string {
	if strings.TrimSpace(s) == "" {
		return "Someone"
	}
	return s
}

func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:n-1])) + "…"
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
