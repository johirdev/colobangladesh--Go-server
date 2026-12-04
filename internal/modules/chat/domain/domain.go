// Package domain holds the direct-message module's entities, errors and repository port.
package domain

import (
	"bytes"
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

	"cholobangladesh-server/pkg/apperror"
	"cholobangladesh-server/pkg/listing"

	"github.com/google/uuid"
)

const (
	KindText = "text"
	KindGig  = "gig" // a gig card the guide shares so the traveller can book it

	MaxBody = 2000
)

// Conversation kinds. Direct messages are peer chats: a traveller writes to travellers, a guide to
// guides. A traveller and a guide talk only in the booking chat (after payment), never here.
const (
	ConvUser   = "user"   // traveller ↔ traveller
	ConvGuide  = "guide"  // guide ↔ guide
	ConvLegacy = "legacy" // old traveller ↔ guide chat: hidden and read-only (kept for audit)
)

// Conversation: one per pair (table conversations).
//
// For peer chats (kind user / guide) UserID and GuideID are simply side A and side B, stored in
// canonical order (A < B) so the unique pair index makes "start a chat" race-free. For legacy rows
// they are the traveller and the guide.
type Conversation struct {
	ID              uuid.UUID `gorm:"type:uuid;primaryKey"`
	Kind            string
	UserID          uuid.UUID `gorm:"type:uuid"` // side A (legacy: traveller)
	GuideID         uuid.UUID `gorm:"type:uuid"` // side B (legacy: guide)
	LastMessageAt   *time.Time
	LastMessageBody *string
	LastMessageKind *string
	LastSenderID    *uuid.UUID `gorm:"type:uuid"`
	BlockedBy       *uuid.UUID `gorm:"type:uuid"` // nobody can write while set
	BlockedAt       *time.Time
	// "Deleted for me": each side's history up to this moment is hidden for that side only.
	UserClearedAt  *time.Time
	GuideClearedAt *time.Time
	CreatedAt      time.Time
	UpdatedAt      time.Time

	// Read-only: unread messages for the viewer (listings).
	Unread int64 `gorm:"->;-:migration"`
}

func (Conversation) TableName() string { return "conversations" }

// Other returns the other participant.
func (c *Conversation) Other(viewer uuid.UUID) uuid.UUID {
	if viewer == c.GuideID {
		return c.UserID
	}
	return c.GuideID
}

// ClearedAt is when the viewer deleted the conversation on their side (nil = never).
func (c *Conversation) ClearedAt(viewer uuid.UUID) *time.Time {
	if viewer == c.GuideID {
		return c.GuideClearedAt
	}
	return c.UserClearedAt
}

// VisibleTo: the viewer sees the conversation in the inbox (it has a message after their delete).
func (c *Conversation) VisibleTo(viewer uuid.UUID) bool {
	at := c.ClearedAt(viewer)
	return c.LastMessageAt != nil && (at == nil || c.LastMessageAt.After(*at))
}

// IsParty reports whether the user takes part in the conversation.
func (c *Conversation) IsParty(uid uuid.UUID) bool { return uid == c.UserID || uid == c.GuideID }

// Live: a peer chat (legacy traveller ↔ guide chats are closed).
func (c *Conversation) Live() bool { return c.Kind == ConvUser || c.Kind == ConvGuide }

// Pair returns the two ids in canonical order (the same order PostgreSQL's uuid "<" uses).
func Pair(a, b uuid.UUID) (uuid.UUID, uuid.UUID) {
	if bytes.Compare(a[:], b[:]) > 0 {
		return b, a
	}
	return a, b
}

// KindFor is the conversation kind a role may open ("" = that role has no direct messages).
func KindFor(role string) string {
	switch role {
	case "user":
		return ConvUser
	case "guide":
		return ConvGuide
	}
	return ""
}

// Message (table conversation_messages).
type Message struct {
	ID             uuid.UUID  `gorm:"type:uuid;primaryKey"`
	ConversationID uuid.UUID  `gorm:"type:uuid"`
	SenderID       uuid.UUID  `gorm:"type:uuid"`
	Kind           string     // text | gig
	Body           string     // text, or an optional note with a gig card
	GigID          *uuid.UUID `gorm:"type:uuid"`
	ClientID       *uuid.UUID `gorm:"type:uuid"` // idempotency key from the browser
	Masked         bool       // contact details were hidden
	ReadAt         *time.Time
	EditedAt       *time.Time // the sender changed the text
	CreatedAt      time.Time
}

func (Message) TableName() string { return "conversation_messages" }

// Reaction is one person's emoji on a message (table conversation_message_reactions).
type Reaction struct {
	MessageID uuid.UUID `gorm:"type:uuid;primaryKey"`
	UserID    uuid.UUID `gorm:"type:uuid;primaryKey"`
	Emoji     string
	CreatedAt time.Time
}

func (Reaction) TableName() string { return "conversation_message_reactions" }

// Reactions people can pick (anything else is refused).
var Reactions = []string{"👍", "❤️", "😂", "😮", "😢", "🙏"}

// NormalizeReaction maps the emoji to its canonical form in Reactions ("" when it is not offered).
// The variation selector (U+FE0F) is ignored, so "❤" and "❤️" are the same reaction.
func NormalizeReaction(e string) string {
	bare := strings.ReplaceAll(strings.TrimSpace(e), "️", "")
	i := slices.IndexFunc(Reactions, func(r string) bool { return strings.ReplaceAll(r, "️", "") == bare })
	if bare == "" || i < 0 {
		return ""
	}
	return Reactions[i]
}

// EditWindow: how long after sending a text message can still be edited.
const EditWindow = 15 * time.Minute

// Report is an abuse / scam report on a conversation (table conversation_reports).
type Report struct {
	ID             uuid.UUID `gorm:"type:uuid;primaryKey"`
	ConversationID uuid.UUID `gorm:"type:uuid"`
	ReporterID     uuid.UUID `gorm:"type:uuid"`
	Reason         string
	Note           *string
	Status         string
	CreatedAt      time.Time
}

func (Report) TableName() string { return "conversation_reports" }

// Counts of messages per side in one conversation.
type Counts struct {
	FromUser  int64 `gorm:"column:from_user"`
	FromGuide int64 `gorm:"column:from_guide"`
}

// Contact is where an offline notification e-mail can go.
type Contact struct {
	Email    *string `gorm:"column:email"`
	Verified bool    `gorm:"column:verified"`
	FullName string  `gorm:"column:full_name"`
}

// Person is the public face of a participant.
type Person struct {
	ID        uuid.UUID `gorm:"column:id"`
	Role      string    `gorm:"column:role"`
	FullName  string    `gorm:"column:full_name"`
	AvatarURL *string   `gorm:"column:avatar_url"`
	Username  *string   `gorm:"column:username"`
	// Fallback for "active … ago" when live presence has no record (e.g. Redis was reset).
	LastLoginAt *time.Time `gorm:"column:last_login_at"`
}

// Profile is the safe, public part of a participant's profile, shown from the chat header.
// Never contains phone, e-mail, WhatsApp, date of birth or gender.
type Profile struct {
	ID              uuid.UUID `gorm:"column:id"`
	Role            string    `gorm:"column:role"`
	Username        *string   `gorm:"column:username"`
	FullName        string    `gorm:"column:full_name"`
	AvatarURL       *string   `gorm:"column:avatar_url"`
	Bio             *string   `gorm:"column:bio"`
	CountryCode     *string   `gorm:"column:country_code"`
	City            *string   `gorm:"column:city"`
	Language        *string   `gorm:"column:preferred_language"`
	EmailVerified   bool      `gorm:"column:email_verified"`
	PhoneVerified   bool      `gorm:"column:phone_verified"`
	MemberSince     time.Time `gorm:"column:created_at"`
	TripsCompleted  int64     `gorm:"column:trips_completed"`   // as a traveller
	ReviewsWritten  int64     `gorm:"column:reviews_written"`   // as a traveller
	ToursWithViewer int64     `gorm:"column:tours_with_viewer"` // completed bookings between the two
}

// PersonHit is one result of the people search (with our conversation, if we already have one).
type PersonHit struct {
	Person
	GuideCity      *string    `gorm:"column:city"`
	ConversationID *uuid.UUID `gorm:"column:conversation_id"`
}

// MinPeopleQuery: characters needed before the people search runs.
const MinPeopleQuery = 2

// Gig is what a gig card shows (read fresh every time, so price / status stay current).
type Gig struct {
	ID            uuid.UUID  `gorm:"column:id"`
	GuideID       uuid.UUID  `gorm:"column:guide_id"`
	Title         string     `gorm:"column:title"`
	CoverImageURL *string    `gorm:"column:cover_image_url"`
	Price         int        `gorm:"column:price"`
	Currency      string     `gorm:"column:currency"`
	PricingType   string     `gorm:"column:pricing_type"`
	DurationHours float64    `gorm:"column:duration_hours"`
	MaxGroupSize  int        `gorm:"column:max_group_size"`
	RatingAvg     float64    `gorm:"column:rating_avg"`
	RatingCount   int        `gorm:"column:rating_count"`
	Status        string     `gorm:"column:status"`
	DeletedAt     *time.Time `gorm:"column:deleted_at"`
	SpotTitle     *string    `gorm:"column:spot_title"`
}

// Bookable: active and not deleted.
func (g *Gig) Bookable() bool { return g.Status == "active" && g.DeletedAt == nil }

// GuideStats feeds "avg. response time" on the guide profile (last 90 days).
type GuideStats struct {
	Asked      int64      `gorm:"column:asked"`       // conversations a traveller started
	Replied    int64      `gorm:"column:replied"`     // ...that the guide answered
	AvgMinutes *float64   `gorm:"column:avg_minutes"` // average time to the first answer
	LastTourAt *time.Time `gorm:"column:last_tour_at"`
}

// UnreadRow is the unread count of one conversation.
type UnreadRow struct {
	ConversationID uuid.UUID `gorm:"column:conversation_id"`
	Count          int64     `gorm:"column:count"`
}

// Filter lists one user's conversations.
type Filter struct {
	Viewer uuid.UUID
	Unread bool
	listing.Params
}

type Repository interface {
	GuideActive(ctx context.Context, guideID uuid.UUID) (bool, error)
	// GetOrCreate returns the pair's peer conversation, creating it the first time (race-safe).
	GetOrCreate(ctx context.Context, kind string, a, b uuid.UUID) (*Conversation, error)
	// Find returns the pair's peer conversation (nil when they never wrote).
	Find(ctx context.Context, a, b uuid.UUID) (*Conversation, error)
	Get(ctx context.Context, id, viewer uuid.UUID) (*Conversation, error)
	List(ctx context.Context, f Filter) (listing.Result[Conversation], error)
	// Messages: newest first, older than `before`, newer than `after` (the viewer's delete), at most limit.
	Messages(ctx context.Context, convID uuid.UUID, before, after *time.Time, limit int) ([]Message, error)
	// FindPeople runs one classified people search (phone / e-mail exact, username exact + prefix,
	// guide name) for active accounts of `role`; never the viewer. At most `limit` hits.
	FindPeople(ctx context.Context, viewer uuid.UUID, role string, q PeopleQuery, limit int) ([]PersonHit, error)
	// TravellerActive: an active traveller (role user) — a guide may start a chat with them.
	TravellerActive(ctx context.Context, userID uuid.UUID) (bool, error)
	// Related: the two have a conversation or a booking together.
	Related(ctx context.Context, a, b uuid.UUID) (bool, error)
	// Profile: the public profile of `uid`, with travel stats and tours together with `viewer`.
	Profile(ctx context.Context, uid, viewer uuid.UUID) (*Profile, error)
	// ClearFor hides the conversations (where the viewer takes part) on the viewer's side; returns how many.
	ClearFor(ctx context.Context, viewer uuid.UUID, ids []uuid.UUID) (int64, error)
	// AddMessage stores the message and updates the conversation's "last message" fields.
	AddMessage(ctx context.Context, m *Message, preview string) error
	// MarkRead marks the other side's messages newer than `after` (the reader's delete) as read.
	MarkRead(ctx context.Context, convID, reader uuid.UUID, after *time.Time) (int64, error)
	UnreadFrom(ctx context.Context, convID, sender uuid.UUID) (int64, error)
	Unread(ctx context.Context, viewer uuid.UUID) ([]UnreadRow, error)
	// Contacts: everyone the user has a conversation with (most recent first).
	Contacts(ctx context.Context, uid uuid.UUID, limit int) ([]uuid.UUID, error)
	People(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]Person, error)
	Gigs(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]Gig, error)
	GuideStats(ctx context.Context, guideID uuid.UUID) (*GuideStats, error)

	// MessageByClientID finds an already stored send (idempotent retries); nil when none.
	MessageByClientID(ctx context.Context, convID, sender, clientID uuid.UUID) (*Message, error)
	Counts(ctx context.Context, c *Conversation) (*Counts, error)
	// HasBooking: the pair has an accepted / completed booking (contact details may be shared).
	HasBooking(ctx context.Context, userID, guideID uuid.UUID) (bool, error)
	// BookedPairs: which "userID:guideID" keys have an accepted / completed booking.
	BookedPairs(ctx context.Context, keys []string) (map[string]bool, error)
	SetBlocked(ctx context.Context, convID uuid.UUID, by *uuid.UUID) error
	AddReport(ctx context.Context, r *Report) (bool, error) // false = already reported
	Contact(ctx context.Context, userID uuid.UUID) (*Contact, error)

	// Message returns one message of the conversation (ErrMessageNotFound when missing).
	Message(ctx context.Context, convID, msgID uuid.UUID) (*Message, error)
	// EditMessage stores the new body; when it is the conversation's last message the preview follows.
	EditMessage(ctx context.Context, m *Message, preview string) error
	// SetReaction adds / replaces the user's emoji; an empty emoji removes it.
	SetReaction(ctx context.Context, msgID, userID uuid.UUID, emoji string) error
	// Reactions of the messages, oldest first.
	Reactions(ctx context.Context, msgIDs []uuid.UUID) (map[uuid.UUID][]Reaction, error)
}

var (
	ErrConversationNotFound = apperror.New(http.StatusNotFound, "CONVERSATION_NOT_FOUND", "conversation not found")
	ErrGuideNotFound        = apperror.New(http.StatusNotFound, "GUIDE_NOT_FOUND", "guide not found")
	ErrSelfChat             = apperror.New(http.StatusUnprocessableEntity, "CANNOT_MESSAGE_SELF", "you cannot message yourself")
	ErrEmptyMessage         = apperror.New(http.StatusUnprocessableEntity, "EMPTY_MESSAGE", "write a message first")
	ErrGigNotShareable      = apperror.New(http.StatusUnprocessableEntity, "GIG_NOT_SHAREABLE", "you can only share your own active gigs")
	ErrOnlyGuideSharesGigs  = apperror.New(http.StatusForbidden, "ONLY_GUIDE_SHARES_GIGS", "only the guide can share gigs in this chat")
	ErrBlocked              = apperror.New(http.StatusForbidden, "CONVERSATION_BLOCKED", "this conversation is blocked")
	ErrNotBlocker           = apperror.New(http.StatusForbidden, "NOT_BLOCKER", "only the person who blocked this conversation can unblock it")
	ErrWaitForReply         = apperror.New(http.StatusTooManyRequests, "WAIT_FOR_REPLY", "please wait for a reply before sending more messages")
	ErrUserNotFound         = apperror.New(http.StatusNotFound, "USER_NOT_FOUND", "user not found")
	ErrCannotMessage        = apperror.New(http.StatusForbidden, "CANNOT_MESSAGE", "travellers message travellers and guides message guides — talk to your guide in the booking chat after payment")
	ErrMessageNotFound      = apperror.New(http.StatusNotFound, "MESSAGE_NOT_FOUND", "message not found")
	ErrNotYourMessage       = apperror.New(http.StatusForbidden, "NOT_YOUR_MESSAGE", "you can only edit your own messages")
	ErrNotEditable          = apperror.New(http.StatusUnprocessableEntity, "MESSAGE_NOT_EDITABLE", "only text messages can be edited")
	ErrEditWindowOver       = apperror.New(http.StatusUnprocessableEntity, "EDIT_WINDOW_OVER", "messages can only be edited for 15 minutes after sending")
	ErrBadReaction          = apperror.New(http.StatusUnprocessableEntity, "INVALID_REACTION", "pick one of the available reactions")
	ErrTooManyPhoneLookups  = apperror.New(http.StatusTooManyRequests, "TOO_MANY_PHONE_LOOKUPS", "too many phone / e-mail searches — try again in an hour, or search by @username")
	ErrAlreadyReported      = apperror.New(http.StatusConflict, "ALREADY_REPORTED", "you already reported this conversation — our team is reviewing it")
)

// MaxBulkDelete: conversations one delete request may remove.
const MaxBulkDelete = 100

// MaxUnanswered: messages whoever starts a chat can send before the other side's first reply (anti-spam).
const MaxUnanswered = 5
