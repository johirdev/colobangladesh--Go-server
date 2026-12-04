// Package service holds the direct-message use cases.
//
// Rules:
//   - direct messages are PEER chats: a traveller (role user) writes only to active travellers, a guide
//     only to active guides, never to themselves. The role is taken from the verified token, never from
//     the request, so it can't be spoofed;
//   - a traveller and a guide talk ONLY in the booking chat (booking module), which opens once the
//     booking is paid. Old traveller ↔ guide conversations (kind legacy) are hidden and closed;
//   - only the two participants read or write a conversation (others get 404 — existence is not revealed);
//   - every body is validated (safe_text: no HTML / script markup) and sanitised (control / bidi /
//     zero-width characters removed); the web app renders it as plain text only;
//   - whoever starts can send MaxUnanswered messages until the other side first replies (anti-spam);
//   - sends are idempotent by client_id, so the browser's offline queue / retries never duplicate;
//   - either side can block (nobody writes until the blocker unblocks) and report (admins are alerted);
//   - tour (gig) cards are not shared in peer chats;
//   - every message is pushed live to both sides (`dm:new`); reading pushes `dm:read`; typing `dm:typing`;
//   - an offline recipient gets one inbox notification per unread streak, and at most one e-mail per
//     conversation every 30 minutes.
package service

import (
	"context"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"cholobangladesh-server/internal/modules/chat/domain"
	"cholobangladesh-server/internal/modules/chat/dto"
	"cholobangladesh-server/internal/platform/realtime"
	"cholobangladesh-server/internal/shared"
	"cholobangladesh-server/pkg/listing"
	"cholobangladesh-server/pkg/response"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

// Mailer sends the offline e-mail (implemented by platform/mailer).
type Mailer interface {
	Send(ctx context.Context, to, subject, text, html string) error
}

type Service struct {
	repo        domain.Repository
	rdb         *redis.Client
	notify      shared.Notifier
	mail        Mailer
	appName     string
	frontendURL string
}

func New(repo domain.Repository, rdb *redis.Client, notify shared.Notifier, mail Mailer, appName, frontendURL string) *Service {
	if appName == "" {
		appName = "CholoBangladesh"
	}
	return &Service{repo: repo, rdb: rdb, notify: notify, mail: mail, appName: appName, frontendURL: strings.TrimRight(frontendURL, "/")}
}

const emailEvery = 30 * time.Minute

// ------------------------------------------------------------------ conversations

// Start sends the first message to someone, creating the conversation the first time:
// a traveller writes to an active traveller, a guide to an active guide (e.g. found by @username).
func (s *Service) Start(ctx context.Context, viewer uuid.UUID, role string, req dto.StartRequest) (*dto.StartResponse, error) {
	kind := domain.KindFor(role)
	if kind == "" {
		return nil, domain.ErrCannotMessage
	}
	raw := req.To
	if raw == "" {
		raw = req.GuideID
	}
	to, err := uuid.Parse(raw)
	if err != nil {
		return nil, domain.ErrUserNotFound
	}
	if to == viewer {
		return nil, domain.ErrSelfChat
	}
	if Sanitize(req.Body) == "" {
		return nil, domain.ErrEmptyMessage
	}
	ok, err := s.peerActive(ctx, kind, to)
	if err != nil {
		return nil, err
	}
	if !ok {
		// a traveller trying a guide (or the other way round) is told where that talk happens;
		// anything else (unknown / inactive account) is a plain 404 that reveals nothing
		if other, _ := s.peerActive(ctx, otherKind(kind), to); other {
			return nil, domain.ErrCannotMessage
		}
		return nil, domain.ErrUserNotFound
	}
	c, err := s.repo.GetOrCreate(ctx, kind, viewer, to)
	if err != nil {
		return nil, err
	}
	msg, err := s.send(ctx, c, viewer, req.Body, nil, req.ClientID)
	if err != nil {
		return nil, err
	}
	conv, err := s.Get(ctx, viewer, c.ID)
	if err != nil {
		return nil, err
	}
	return &dto.StartResponse{Conversation: *conv, Message: *msg}, nil
}

// With returns the viewer's peer conversation with someone, or nil when they never wrote.
func (s *Service) With(ctx context.Context, viewer uuid.UUID, role string, other uuid.UUID) (*dto.Conversation, error) {
	c, err := s.repo.Find(ctx, viewer, other)
	if err != nil || c == nil || c.Kind != domain.KindFor(role) {
		return nil, err
	}
	return s.Get(ctx, viewer, c.ID)
}

// peerActive: `id` is an active account a `kind` chat may be opened with.
func (s *Service) peerActive(ctx context.Context, kind string, id uuid.UUID) (bool, error) {
	if kind == domain.ConvGuide {
		return s.repo.GuideActive(ctx, id)
	}
	return s.repo.TravellerActive(ctx, id)
}

func otherKind(kind string) string {
	if kind == domain.ConvGuide {
		return domain.ConvUser
	}
	return domain.ConvGuide
}

func (s *Service) Get(ctx context.Context, viewer, id uuid.UUID) (*dto.Conversation, error) {
	c, err := s.load(ctx, viewer, id)
	if err != nil {
		return nil, err
	}
	out, err := s.toConversations(ctx, viewer, []domain.Conversation{*c})
	if err != nil {
		return nil, err
	}
	return &out[0], nil
}

func (s *Service) List(ctx context.Context, viewer uuid.UUID, q dto.ConversationQuery) (response.Page[dto.Conversation], error) {
	res, err := s.repo.List(ctx, domain.Filter{Viewer: viewer, Unread: q.Unread, Params: q.Params})
	if err != nil {
		return response.Page[dto.Conversation]{}, err
	}
	items, err := s.toConversations(ctx, viewer, res.Items)
	if err != nil {
		return response.Page[dto.Conversation]{}, err
	}
	i := 0
	return listing.Map(res, func(*domain.Conversation) dto.Conversation { i++; return items[i-1] }), nil
}

func (s *Service) Unread(ctx context.Context, viewer uuid.UUID) (*dto.DMUnread, error) {
	rows, err := s.repo.Unread(ctx, viewer)
	if err != nil {
		return nil, err
	}
	out := &dto.DMUnread{Conversations: map[string]int64{}}
	for _, r := range rows {
		out.Conversations[r.ConversationID.String()] = r.Count
		out.Total += r.Count
	}
	out.People = len(rows)
	return out, nil
}

// maxPresenceFanout caps how many contacts hear one user's online / offline change.
const maxPresenceFanout = 500

// PresenceChanged tells the user's chat contacts (live, `presence`) that they came online / went offline.
func (s *Service) PresenceChanged(ctx context.Context, uid uuid.UUID, online bool) {
	ids, err := s.repo.Contacts(ctx, uid, maxPresenceFanout)
	if err != nil {
		slog.Warn("chat: presence contacts", "user", uid, "err", err)
		return
	}
	if len(ids) == 0 {
		return
	}
	rooms := make([]string, len(ids))
	for i, id := range ids {
		rooms[i] = realtime.UserRoom(id)
	}
	ev := dto.Presence{UserID: uid.String(), Online: online}
	if !online {
		now := time.Now().UTC()
		ev.LastSeenAt = &now
	}
	s.notify.Push(ctx, rooms, realtime.EvPresence, ev)
}

// ------------------------------------------------------------------ messages

// Messages returns a page (oldest → newest) and, for the newest page, marks it read.
func (s *Service) Messages(ctx context.Context, viewer, id uuid.UUID, q dto.DMQuery) ([]dto.DMMessage, error) {
	c, err := s.load(ctx, viewer, id)
	if err != nil {
		return nil, err
	}
	var before *time.Time
	if t, err := time.Parse(time.RFC3339Nano, q.Before); err == nil {
		before = &t
	}
	limit := q.Limit
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	list, err := s.repo.Messages(ctx, id, before, c.ClearedAt(viewer), limit) // nothing from before my delete
	if err != nil {
		return nil, err
	}
	for i, j := 0, len(list)-1; i < j; i, j = i+1, j-1 { // oldest → newest
		list[i], list[j] = list[j], list[i]
	}
	out, err := s.toMessages(ctx, viewer, list)
	if err != nil {
		return nil, err
	}
	if before == nil {
		s.markRead(ctx, c, viewer)
	}
	return out, nil
}

// Send posts a text message. Tour (gig) cards are a traveller ↔ guide thing, so peer chats refuse them.
func (s *Service) Send(ctx context.Context, viewer, id uuid.UUID, req dto.SendRequest) (*dto.DMMessage, error) {
	c, err := s.load(ctx, viewer, id)
	if err != nil {
		return nil, err
	}
	if req.GigID != "" {
		return nil, domain.ErrGigNotShareable
	}
	return s.send(ctx, c, viewer, req.Body, nil, req.ClientID)
}

// Edit changes the text of the viewer's own text message (within EditWindow). Both sides get `dm:edited`.
func (s *Service) Edit(ctx context.Context, viewer, id, msgID uuid.UUID, req dto.EditRequest) (*dto.DMMessage, error) {
	c, err := s.load(ctx, viewer, id)
	if err != nil {
		return nil, err
	}
	m, err := s.repo.Message(ctx, c.ID, msgID)
	if err != nil {
		return nil, err
	}
	switch {
	case m.SenderID != viewer:
		return nil, domain.ErrNotYourMessage
	case m.Kind != domain.KindText:
		return nil, domain.ErrNotEditable
	case time.Since(m.CreatedAt) > domain.EditWindow:
		return nil, domain.ErrEditWindowOver
	case c.BlockedBy != nil:
		return nil, domain.ErrBlocked
	}
	body := Sanitize(req.Body)
	if body == "" {
		return nil, domain.ErrEmptyMessage
	}
	masked := false // peer chats are not masked (see send)
	reacts, err := s.repo.Reactions(ctx, []uuid.UUID{m.ID})
	if err != nil {
		return nil, err
	}
	if body != m.Body { // nothing changed → no "edited" label
		now := time.Now().UTC()
		m.Body, m.Masked, m.EditedAt = body, masked, &now
		if err := s.repo.EditMessage(ctx, m, clip(body, 200)); err != nil {
			return nil, err
		}
		for _, uid := range []uuid.UUID{c.UserID, c.GuideID} {
			s.notify.Push(ctx, []string{realtime.UserRoom(uid)}, realtime.EvDMEdited, toMessage(m, uid, nil, reacts[m.ID]))
		}
	}
	out := toMessage(m, viewer, nil, reacts[m.ID])
	return &out, nil
}

// React sets (or, with an empty emoji, removes) the viewer's reaction. Both sides get `dm:reaction`.
func (s *Service) React(ctx context.Context, viewer, id, msgID uuid.UUID, emoji string) (*dto.ReactionUpdate, error) {
	c, err := s.load(ctx, viewer, id)
	if err != nil {
		return nil, err
	}
	if c.BlockedBy != nil {
		return nil, domain.ErrBlocked
	}
	if emoji != "" {
		if emoji = domain.NormalizeReaction(emoji); emoji == "" {
			return nil, domain.ErrBadReaction
		}
	}
	if _, err := s.repo.Message(ctx, c.ID, msgID); err != nil {
		return nil, err
	}
	if err := s.repo.SetReaction(ctx, msgID, viewer, emoji); err != nil {
		return nil, err
	}
	reacts, err := s.repo.Reactions(ctx, []uuid.UUID{msgID})
	if err != nil {
		return nil, err
	}
	update := func(uid uuid.UUID) dto.ReactionUpdate {
		return dto.ReactionUpdate{ConversationID: c.ID.String(), MessageID: msgID.String(), Reactions: toReactions(reacts[msgID], uid)}
	}
	for _, uid := range []uuid.UUID{c.UserID, c.GuideID} {
		s.notify.Push(ctx, []string{realtime.UserRoom(uid)}, realtime.EvDMReaction, update(uid))
	}
	out := update(viewer)
	return &out, nil
}

func (s *Service) MarkRead(ctx context.Context, viewer, id uuid.UUID) error {
	c, err := s.load(ctx, viewer, id)
	if err != nil {
		return err
	}
	s.markRead(ctx, c, viewer)
	return nil
}

// Typing tells the other side "is typing…" (live only, nothing stored).
func (s *Service) Typing(ctx context.Context, viewer, id uuid.UUID) error {
	c, err := s.load(ctx, viewer, id)
	if err != nil {
		return err
	}
	if c.BlockedBy != nil {
		return nil
	}
	s.notify.Push(ctx, []string{realtime.UserRoom(c.Other(viewer))}, realtime.EvDMTyping,
		map[string]any{"conversation_id": c.ID.String(), "user_id": viewer.String()})
	return nil
}

func (s *Service) send(ctx context.Context, c *domain.Conversation, sender uuid.UUID, rawBody string, gig *domain.Gig, clientID string) (*dto.DMMessage, error) {
	// idempotent retry: the same client_id returns the stored message
	var cid *uuid.UUID
	if id, err := uuid.Parse(clientID); err == nil {
		cid = &id
		if prev, err := s.repo.MessageByClientID(ctx, c.ID, sender, id); err != nil {
			return nil, err
		} else if prev != nil {
			out, err := s.toMessages(ctx, sender, []domain.Message{*prev})
			if err != nil {
				return nil, err
			}
			return &out[0], nil
		}
	}

	if c.BlockedBy != nil {
		return nil, domain.ErrBlocked
	}
	body := Sanitize(rawBody)
	if gig == nil && body == "" {
		return nil, domain.ErrEmptyMessage
	}

	// anti-spam: whoever started waits for the other side's first reply after MaxUnanswered messages
	// (Counts: FromUser = side A, FromGuide = side B)
	n, err := s.repo.Counts(ctx, c)
	if err != nil {
		return nil, err
	}
	if (sender == c.UserID && n.FromGuide == 0 && n.FromUser >= domain.MaxUnanswered) ||
		(sender == c.GuideID && n.FromUser == 0 && n.FromGuide >= domain.MaxUnanswered) {
		return nil, domain.ErrWaitForReply
	}

	// Contact masking existed to stop a guide moving a traveller off-platform before paying. Peer
	// chats have no booking to protect (and the traveller ↔ guide talk now happens only after payment),
	// so peer messages are not masked; they are still sanitised and markup-free.
	masked := false

	other := c.Other(sender)
	pending, _ := s.repo.UnreadFrom(ctx, c.ID, sender) // recipient already alerted for this streak?

	kind := domain.KindText
	m := &domain.Message{ID: uuid.Must(uuid.NewV7()), ConversationID: c.ID, SenderID: sender, Kind: kind, Body: body,
		ClientID: cid, Masked: masked, CreatedAt: time.Now().UTC()}
	preview := body
	if gig != nil {
		m.Kind, m.GigID = domain.KindGig, &gig.ID
		preview = "Shared a tour: " + gig.Title
	}
	if err := s.repo.AddMessage(ctx, m, clip(preview, 200)); err != nil {
		// two retries raced with the same client_id: return the winner
		if cid != nil && errors.Is(err, gorm.ErrDuplicatedKey) {
			if prev, _ := s.repo.MessageByClientID(ctx, c.ID, sender, *cid); prev != nil {
				out, err := s.toMessages(ctx, sender, []domain.Message{*prev})
				if err == nil {
					return &out[0], nil
				}
			}
		}
		return nil, err
	}

	var card *dto.GigCard
	if gig != nil {
		card = toGig(gig)
	}
	for _, uid := range []uuid.UUID{c.UserID, c.GuideID} {
		s.notify.Push(ctx, []string{realtime.UserRoom(uid)}, realtime.EvDMNew, toMessage(m, uid, card, nil))
	}
	if !realtime.Presences(ctx, s.rdb, []uuid.UUID{other})[other].Online {
		s.alertOffline(ctx, c, sender, other, preview, pending == 0)
	}

	out := toMessage(m, sender, card, nil)
	return &out, nil
}

// alertOffline: inbox notification once per unread streak + an e-mail at most every 30 min per conversation.
func (s *Service) alertOffline(ctx context.Context, c *domain.Conversation, sender, to uuid.UUID, preview string, firstOfStreak bool) {
	people, _ := s.repo.People(ctx, []uuid.UUID{sender})
	name := people[sender].FullName
	if name == "" {
		name = "Someone"
	}
	link := inboxLink(c, to)
	title := "New message from " + name
	if firstOfStreak {
		s.notify.Notify(ctx, []uuid.UUID{to}, shared.Notification{
			Type: "message.new", Title: title, Body: clip(preview, 140), Link: link,
			Data: map[string]any{"conversation_id": c.ID.String()},
		})
	}
	if s.mail == nil || s.rdb == nil {
		return
	}
	key := fmt.Sprintf("dm:mail:%s:%s", c.ID, to)
	if ok, err := s.rdb.SetNX(ctx, key, 1, emailEvery).Result(); err != nil || !ok {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
		defer cancel()
		ct, err := s.repo.Contact(ctx, to)
		if err != nil || ct.Email == nil || !ct.Verified {
			return
		}
		url := s.frontendURL + link
		subject := fmt.Sprintf("%s sent you a message on %s", name, s.appName)
		text := fmt.Sprintf("Hi %s,\n\n%s sent you a message:\n\n\"%s\"\n\nReply here: %s\n\n— %s",
			firstName(ct.FullName), name, clip(preview, 300), url, s.appName)
		body := fmt.Sprintf(`<div style="font-family:system-ui,sans-serif;max-width:480px;margin:auto;padding:24px;color:#252b27">
<p>Hi %s,</p><p><b>%s</b> sent you a message:</p>
<blockquote style="margin:16px 0;padding:12px 16px;background:#f1f1ea;border-left:4px solid #176b45;border-radius:4px">%s</blockquote>
<p><a href="%s" style="display:inline-block;background:#176b45;color:#fff;padding:10px 18px;border-radius:6px;text-decoration:none">Reply</a></p>
<p style="font-size:12px;color:#68736c">For your safety, keep payments and contact on %s until a booking is accepted.</p></div>`,
			html.EscapeString(firstName(ct.FullName)), html.EscapeString(name), html.EscapeString(clip(preview, 300)),
			html.EscapeString(url), html.EscapeString(s.appName))
		if err := s.mail.Send(ctx, *ct.Email, subject, text, body); err != nil {
			slog.Warn("dm offline e-mail failed", "conversation", c.ID, "err", err)
		}
	}()
}

func (s *Service) markRead(ctx context.Context, c *domain.Conversation, reader uuid.UUID) {
	// messages hidden by my delete stay unread: I never saw them, so they never show "seen"
	if n, err := s.repo.MarkRead(ctx, c.ID, reader, c.ClearedAt(reader)); err == nil && n > 0 {
		s.notify.Push(ctx, []string{realtime.UserRoom(c.UserID), realtime.UserRoom(c.GuideID)}, realtime.EvDMRead,
			map[string]any{"conversation_id": c.ID.String(), "reader_id": reader.String()})
	}
}

// ------------------------------------------------------------------ block / report

func (s *Service) Block(ctx context.Context, viewer, id uuid.UUID) (*dto.Conversation, error) {
	c, err := s.load(ctx, viewer, id)
	if err != nil {
		return nil, err
	}
	if c.BlockedBy == nil {
		if err := s.repo.SetBlocked(ctx, c.ID, &viewer); err != nil {
			return nil, err
		}
		s.pushUpdated(ctx, c)
	}
	return s.Get(ctx, viewer, id)
}

func (s *Service) Unblock(ctx context.Context, viewer, id uuid.UUID) (*dto.Conversation, error) {
	c, err := s.load(ctx, viewer, id)
	if err != nil {
		return nil, err
	}
	if c.BlockedBy != nil {
		if *c.BlockedBy != viewer {
			return nil, domain.ErrNotBlocker
		}
		if err := s.repo.SetBlocked(ctx, c.ID, nil); err != nil {
			return nil, err
		}
		s.pushUpdated(ctx, c)
	}
	return s.Get(ctx, viewer, id)
}

// People finds someone to message (travellers find travellers, guides find guides).
//
// The query is classified first (domain.ClassifyPeopleQuery): phone | email | username | name, or
// forced with ?by=. Each kind runs its own index-backed query (fast with millions of accounts).
//   - phone / e-mail: exact match only, at most phoneLookupsPerHour per user (anti-enumeration);
//     the contact itself is never returned;
//   - username: exact handle first, then prefix matches;
//   - name: guides only (guides are public; travellers are private and never browsable by name).
//     For guides an "auto" username search that finds little also tries the name.
func (s *Service) People(ctx context.Context, viewer uuid.UUID, role string, q dto.PeopleQuery) ([]dto.PersonHit, error) {
	if role != shared.RoleUser && role != shared.RoleGuide {
		return []dto.PersonHit{}, nil
	}
	const limit = 10
	allowName := role == shared.RoleGuide
	pq := domain.ClassifyPeopleQuery(q.Q, q.By, allowName)
	if pq.By == "" {
		return []dto.PersonHit{}, nil
	}
	if (pq.By == domain.MatchPhone || pq.By == domain.MatchEmail) && !s.allowPhoneLookup(ctx, viewer) {
		return nil, domain.ErrTooManyPhoneLookups
	}
	rows, err := s.repo.FindPeople(ctx, viewer, role, pq, limit)
	if err != nil {
		return nil, err
	}
	hits := s.toHits(ctx, rows, pq.By)
	// guides typing a plain word ("rahim") also get guides whose NAME matches
	auto := q.By == "" || q.By == "auto"
	if auto && allowName && pq.By == domain.MatchUsername && len(hits) < limit && !strings.HasPrefix(strings.TrimSpace(q.Q), "@") {
		more, err := s.repo.FindPeople(ctx, viewer, role, domain.PeopleQuery{By: domain.MatchName, Value: strings.TrimSpace(q.Q)}, limit)
		if err != nil {
			return nil, err
		}
		seen := make(map[string]bool, len(hits))
		for _, h := range hits {
			seen[h.ID] = true
		}
		for _, h := range s.toHits(ctx, more, domain.MatchName) {
			if !seen[h.ID] && len(hits) < limit {
				hits = append(hits, h)
			}
		}
	}
	return hits, nil
}

// phoneLookupsPerHour caps exact phone / e-mail lookups per user (anti-enumeration).
const phoneLookupsPerHour = 30

// allowPhoneLookup counts the viewer's phone lookups in a fixed one-hour Redis window.
// Without Redis (tests / degraded mode) it allows the lookup; the route's rate limit still applies.
func (s *Service) allowPhoneLookup(ctx context.Context, viewer uuid.UUID) bool {
	if s.rdb == nil {
		return true
	}
	key := "dm:phone-lookup:" + viewer.String()
	n, err := s.rdb.Incr(ctx, key).Result()
	if err != nil {
		return true
	}
	if n == 1 {
		s.rdb.Expire(ctx, key, time.Hour)
	}
	return n <= phoneLookupsPerHour
}

func (s *Service) toHits(ctx context.Context, rows []domain.PersonHit, matchedBy string) []dto.PersonHit {
	ids := make([]uuid.UUID, len(rows))
	for i := range rows {
		ids[i] = rows[i].ID
	}
	presence := realtime.Presences(ctx, s.rdb, ids)
	out := make([]dto.PersonHit, 0, len(rows))
	for i := range rows {
		h := &rows[i]
		hit := dto.PersonHit{DMPerson: toPerson(&h.Person, presence[h.ID]), City: h.GuideCity, MatchedBy: matchedBy}
		if h.ConversationID != nil {
			v := h.ConversationID.String()
			hit.ConversationID = &v
		}
		out = append(out, hit)
	}
	return out
}

// PersonProfile: someone's public profile (chat headers, booking chat, search results). Guides are public;
// a traveller's full profile is visible only to people they chat or have a booking with. Another traveller
// starting a new chat (found by @username) sees just the basic card the people search already shows.
func (s *Service) PersonProfile(ctx context.Context, viewer uuid.UUID, role string, personID uuid.UUID) (*dto.Profile, error) {
	if personID != viewer {
		guide, err := s.repo.GuideActive(ctx, personID)
		if err != nil {
			return nil, err
		}
		if !guide {
			ok, err := s.repo.Related(ctx, viewer, personID)
			if err != nil {
				return nil, err
			}
			if !ok {
				if role == shared.RoleUser {
					if peer, err := s.repo.TravellerActive(ctx, personID); err != nil {
						return nil, err
					} else if peer {
						return s.basicProfileOf(ctx, viewer, personID)
					}
				}
				return nil, domain.ErrUserNotFound // don't reveal the account exists
			}
		}
	}
	return s.profileOf(ctx, viewer, personID)
}

// basicProfileOf keeps only what the people search shows (name, photo, @username, presence, member since).
func (s *Service) basicProfileOf(ctx context.Context, viewer, oid uuid.UUID) (*dto.Profile, error) {
	p, err := s.profileOf(ctx, viewer, oid)
	if err != nil {
		return nil, err
	}
	return &dto.Profile{ID: p.ID, Role: p.Role, Username: p.Username, FullName: p.FullName, AvatarURL: p.AvatarURL,
		Online: p.Online, LastSeenAt: p.LastSeenAt, MemberSince: p.MemberSince}, nil
}

// Profile returns the other participant's public profile — only for someone you have a chat with.
func (s *Service) Profile(ctx context.Context, viewer, id uuid.UUID) (*dto.Profile, error) {
	c, err := s.load(ctx, viewer, id)
	if err != nil {
		return nil, err
	}
	return s.profileOf(ctx, viewer, c.Other(viewer))
}

func (s *Service) profileOf(ctx context.Context, viewer, oid uuid.UUID) (*dto.Profile, error) {
	p, err := s.repo.Profile(ctx, oid, viewer)
	if err != nil {
		return nil, err
	}
	pr := realtime.Presences(ctx, s.rdb, []uuid.UUID{oid})[oid]
	lastSeen := pr.LastSeen
	if people, err := s.repo.People(ctx, []uuid.UUID{oid}); err == nil {
		if ll := people[oid].LastLoginAt; ll != nil && (lastSeen == nil || ll.After(*lastSeen)) {
			lastSeen = ll
		}
	}
	return &dto.Profile{ID: p.ID.String(), Role: p.Role, Username: deref(p.Username), FullName: p.FullName, AvatarURL: p.AvatarURL, Bio: p.Bio,
		CountryCode: p.CountryCode, City: p.City, Language: p.Language, Online: pr.Online, LastSeenAt: lastSeen,
		EmailVerified: p.EmailVerified, PhoneVerified: p.PhoneVerified, MemberSince: p.MemberSince,
		TripsCompleted: p.TripsCompleted, ReviewsWritten: p.ReviewsWritten, ToursWithMe: p.ToursWithViewer}, nil
}

// Delete removes conversations from the viewer's inbox — for the viewer only ("delete for me").
// Ids the viewer does not take part in are ignored. The other person keeps the whole history;
// a new message brings the conversation back with only what came after.
func (s *Service) Delete(ctx context.Context, viewer uuid.UUID, req dto.DeleteRequest) (*dto.DeleteResponse, error) {
	seen := map[uuid.UUID]bool{}
	ids := make([]uuid.UUID, 0, len(req.IDs))
	for _, raw := range req.IDs {
		if id, err := uuid.Parse(raw); err == nil && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	n, err := s.repo.ClearFor(ctx, viewer, ids)
	if err != nil {
		return nil, err
	}
	if n > 0 { // my other tabs / devices refresh their inbox
		s.notify.Push(ctx, []string{realtime.UserRoom(viewer)}, realtime.EvDMUpdated, map[string]any{"deleted": req.IDs})
	}
	return &dto.DeleteResponse{Deleted: n}, nil
}

func (s *Service) Report(ctx context.Context, viewer, id uuid.UUID, req dto.ReportRequest) error {
	c, err := s.load(ctx, viewer, id)
	if err != nil {
		return err
	}
	var note *string
	if n := Sanitize(req.Note); n != "" {
		note = &n
	}
	ok, err := s.repo.AddReport(ctx, &domain.Report{ID: uuid.Must(uuid.NewV7()), ConversationID: c.ID, ReporterID: viewer,
		Reason: req.Reason, Note: note, Status: "open", CreatedAt: time.Now().UTC()})
	if err != nil {
		return err
	}
	if !ok {
		return domain.ErrAlreadyReported
	}
	people, _ := s.repo.People(ctx, []uuid.UUID{viewer, c.Other(viewer)})
	body := fmt.Sprintf("%s reported their chat with %s (%s).", people[viewer].FullName, people[c.Other(viewer)].FullName,
		strings.ReplaceAll(req.Reason, "_", " "))
	if note != nil {
		body += " Note: " + clip(*note, 200)
	}
	s.notify.NotifyRole(ctx, shared.RoleAdmin, shared.Notification{
		Type: "message.reported", Title: "Chat reported", Body: body,
		Data: map[string]any{"conversation_id": c.ID.String(), "reason": req.Reason},
	})
	return nil
}

func (s *Service) pushUpdated(ctx context.Context, c *domain.Conversation) {
	s.notify.Push(ctx, []string{realtime.UserRoom(c.UserID), realtime.UserRoom(c.GuideID)}, realtime.EvDMUpdated,
		map[string]any{"conversation_id": c.ID.String()})
}

// ------------------------------------------------------------------ guide status

// GuideStatus: online / last seen, average response time and response rate (public).
func (s *Service) GuideStatus(ctx context.Context, guideID uuid.UUID) (*dto.GuideStatus, error) {
	ok, err := s.repo.GuideActive(ctx, guideID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, domain.ErrGuideNotFound
	}
	st, err := s.repo.GuideStats(ctx, guideID)
	if err != nil {
		return nil, err
	}
	p := realtime.Presences(ctx, s.rdb, []uuid.UUID{guideID})[guideID]
	out := &dto.GuideStatus{GuideID: guideID.String(), Online: p.Online, LastSeenAt: p.LastSeen, LastTourAt: st.LastTourAt}
	if people, err := s.repo.People(ctx, []uuid.UUID{guideID}); err == nil {
		if ll := people[guideID].LastLoginAt; ll != nil && (out.LastSeenAt == nil || ll.After(*out.LastSeenAt)) {
			out.LastSeenAt = ll
		}
	}
	if st.Asked > 0 {
		rate := int(math.Round(float64(st.Replied) * 100 / float64(st.Asked)))
		out.ResponseRate = &rate
	}
	if st.AvgMinutes != nil {
		m := int(math.Max(1, math.Round(*st.AvgMinutes)))
		out.AvgResponseMinutes = &m
	}
	return out, nil
}

// ------------------------------------------------------------------ helpers

func (s *Service) load(ctx context.Context, viewer, id uuid.UUID) (*domain.Conversation, error) {
	c, err := s.repo.Get(ctx, id, viewer)
	if err != nil {
		return nil, err
	}
	// not mine, or a closed legacy traveller ↔ guide chat: 404 (don't reveal it exists)
	if !c.IsParty(viewer) || !c.Live() {
		return nil, domain.ErrConversationNotFound
	}
	return c, nil
}

func (s *Service) toConversations(ctx context.Context, viewer uuid.UUID, list []domain.Conversation) ([]dto.Conversation, error) {
	ids := make([]uuid.UUID, 0, len(list))
	for i := range list {
		ids = append(ids, list[i].Other(viewer))
	}
	people, err := s.repo.People(ctx, ids)
	if err != nil {
		return nil, err
	}
	presence := realtime.Presences(ctx, s.rdb, ids)
	out := make([]dto.Conversation, 0, len(list))
	for i := range list {
		c := &list[i]
		oid := c.Other(viewer)
		p := people[oid]
		p.ID = oid
		r := dto.Conversation{ID: c.ID.String(), Kind: c.Kind, As: "traveller", Unread: c.Unread, CreatedAt: c.CreatedAt,
			Blocked: c.BlockedBy != nil, BlockedByMe: c.BlockedBy != nil && *c.BlockedBy == viewer,
			ContactsShared: true, Other: toPerson(&p, presence[oid])}
		if c.Kind == domain.ConvGuide {
			r.As = "guide"
		}
		if c.VisibleTo(viewer) { // no preview of what I deleted
			r.LastMessage = &dto.LastMessage{Body: deref(c.LastMessageBody), Kind: deref(c.LastMessageKind),
				Mine: c.LastSenderID != nil && *c.LastSenderID == viewer, CreatedAt: *c.LastMessageAt}
		}
		out = append(out, r)
	}
	return out, nil
}

func (s *Service) toMessages(ctx context.Context, viewer uuid.UUID, list []domain.Message) ([]dto.DMMessage, error) {
	var gigIDs []uuid.UUID
	msgIDs := make([]uuid.UUID, 0, len(list))
	for _, m := range list {
		msgIDs = append(msgIDs, m.ID)
		if m.GigID != nil {
			gigIDs = append(gigIDs, *m.GigID)
		}
	}
	gigs, err := s.repo.Gigs(ctx, gigIDs)
	if err != nil {
		return nil, err
	}
	reacts, err := s.repo.Reactions(ctx, msgIDs)
	if err != nil {
		return nil, err
	}
	out := make([]dto.DMMessage, 0, len(list))
	for i := range list {
		m := &list[i]
		var card *dto.GigCard
		if m.GigID != nil {
			if g, ok := gigs[*m.GigID]; ok {
				card = toGig(&g)
			}
		}
		if m.Kind == domain.KindGig && card == nil {
			card = &dto.GigCard{Title: "This tour is no longer available", Available: false}
		}
		out = append(out, toMessage(m, viewer, card, reacts[m.ID]))
	}
	return out, nil
}

// toPerson: a participant with live presence ("active … ago" falls back to the last sign-in when
// the live record is gone).
func toPerson(p *domain.Person, pr realtime.Presence) dto.DMPerson {
	lastSeen := pr.LastSeen
	if lastSeen == nil || (p.LastLoginAt != nil && p.LastLoginAt.After(*lastSeen)) {
		lastSeen = p.LastLoginAt
	}
	return dto.DMPerson{ID: p.ID.String(), Username: deref(p.Username), FullName: p.FullName, AvatarURL: p.AvatarURL,
		Role: p.Role, Online: pr.Online, LastSeenAt: lastSeen}
}

func toReactions(list []domain.Reaction, viewer uuid.UUID) []dto.Reaction {
	out := make([]dto.Reaction, 0, len(list))
	for _, x := range list {
		out = append(out, dto.Reaction{Emoji: x.Emoji, UserID: x.UserID.String(), Mine: x.UserID == viewer})
	}
	return out
}

func toMessage(m *domain.Message, viewer uuid.UUID, card *dto.GigCard, reacts []domain.Reaction) dto.DMMessage {
	r := dto.DMMessage{ID: m.ID.String(), ConversationID: m.ConversationID.String(), Kind: m.Kind, Body: m.Body, Gig: card,
		SenderID: m.SenderID.String(), Mine: m.SenderID == viewer, Masked: m.Masked, ReadAt: m.ReadAt, EditedAt: m.EditedAt,
		Reactions: toReactions(reacts, viewer), CreatedAt: m.CreatedAt}
	// the client id is only echoed to its sender (it matches the optimistic bubble)
	if m.ClientID != nil && m.SenderID == viewer {
		v := m.ClientID.String()
		r.ClientID = &v
	}
	return r
}

func toGig(g *domain.Gig) *dto.GigCard {
	return &dto.GigCard{ID: g.ID.String(), Title: g.Title, SpotTitle: g.SpotTitle, CoverImageURL: g.CoverImageURL,
		Price: g.Price, Currency: g.Currency, PricingType: g.PricingType, DurationHours: g.DurationHours,
		MaxGroupSize: g.MaxGroupSize, RatingAvg: g.RatingAvg, RatingCount: g.RatingCount, Available: g.Bookable()}
}

// inboxLink is the in-app page where the recipient reads the conversation (guides and travellers
// each chat with their own kind, so the conversation kind says whose dashboard it is).
func inboxLink(c *domain.Conversation, _ uuid.UUID) string {
	if c.Kind == domain.ConvGuide {
		return fmt.Sprintf("/guide/messages?c=%s", c.ID)
	}
	return fmt.Sprintf("/account/messages?c=%s", c.ID)
}

func firstName(full string) string {
	if f := strings.Fields(full); len(f) > 0 {
		return f[0]
	}
	return "there"
}

func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
