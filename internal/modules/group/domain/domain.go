// Package domain holds the group-chat entities, rules, errors and repository port.
//
// Groups are peer groups like direct messages: travellers with travellers (kind "user"), guides with
// guides (kind "guide") — the kind follows the creator's role and every member must have it.
package domain

import (
	"context"
	"net/http"
	"time"

	"cholobangladesh-server/pkg/apperror"
	"cholobangladesh-server/pkg/listing"

	"github.com/google/uuid"
)

const (
	MaxMembers  = 200 // including the owner
	MaxNameLen  = 80
	MaxBody     = 2000
	MaxPins     = 20 // pinned messages per group
	MaxAddBatch = 50 // people added in one request
	EditWindow  = 15 * time.Minute

	RoleOwner  = "owner"
	RoleAdmin  = "admin"
	RoleMember = "member"

	KindText   = "text"
	KindSystem = "system"
)

// Group (table chat_groups).
type Group struct {
	ID              uuid.UUID `gorm:"type:uuid;primaryKey"`
	Kind            string
	Name            string
	PhotoURL        *string
	PhotoPublicID   *string
	CreatedBy       *uuid.UUID `gorm:"type:uuid"`
	MemberCount     int
	LastMessageAt   *time.Time
	LastMessageBody *string
	LastMessageKind *string
	LastSenderID    *uuid.UUID `gorm:"type:uuid"`
	CreatedAt       time.Time
	UpdatedAt       time.Time
	DeletedAt       *time.Time

	// Read-only, for the viewer (listings / detail).
	MyRole       string     `gorm:"->;-:migration;column:my_role"`
	MyLastReadAt *time.Time `gorm:"->;-:migration;column:my_last_read_at"`
	MyMuted      bool       `gorm:"->;-:migration;column:my_muted"`
	Unread       int64      `gorm:"->;-:migration;column:unread"`
}

func (Group) TableName() string { return "chat_groups" }

// Member (table chat_group_members) + the person's public face (read-only columns).
type Member struct {
	GroupID    uuid.UUID `gorm:"type:uuid;primaryKey"`
	UserID     uuid.UUID `gorm:"type:uuid;primaryKey"`
	Role       string
	AddedBy    *uuid.UUID `gorm:"type:uuid"`
	JoinedAt   time.Time
	LastReadAt time.Time
	Muted      bool

	FullName    string     `gorm:"->;-:migration;column:full_name"`
	Username    *string    `gorm:"->;-:migration;column:username"`
	AvatarURL   *string    `gorm:"->;-:migration;column:avatar_url"`
	LastLoginAt *time.Time `gorm:"->;-:migration;column:last_login_at"`
}

func (Member) TableName() string { return "chat_group_members" }

// CanManage: admins and the owner manage name, photo, members and pins.
func CanManage(role string) bool { return role == RoleOwner || role == RoleAdmin }

// Message (table chat_group_messages).
type Message struct {
	ID        uuid.UUID  `gorm:"type:uuid;primaryKey"`
	GroupID   uuid.UUID  `gorm:"type:uuid"`
	SenderID  *uuid.UUID `gorm:"type:uuid"` // nil = system line ("Rahim added Karim")
	Kind      string
	Body      string
	ClientID  *uuid.UUID `gorm:"type:uuid"`
	EditedAt  *time.Time
	DeletedAt *time.Time
	PinnedAt  *time.Time
	PinnedBy  *uuid.UUID `gorm:"type:uuid"`
	CreatedAt time.Time
}

func (Message) TableName() string { return "chat_group_messages" }

// Reaction is one member's emoji on a message (table chat_group_message_reactions).
type Reaction struct {
	MessageID uuid.UUID `gorm:"type:uuid;primaryKey"`
	UserID    uuid.UUID `gorm:"type:uuid;primaryKey"`
	Emoji     string
	CreatedAt time.Time
}

func (Reaction) TableName() string { return "chat_group_message_reactions" }

// Person: someone who can be added (active, with the group's role).
type Person struct {
	ID        uuid.UUID `gorm:"column:id"`
	Role      string    `gorm:"column:role"`
	FullName  string    `gorm:"column:full_name"`
	Username  *string   `gorm:"column:username"`
	AvatarURL *string   `gorm:"column:avatar_url"`
}

// Recipient of a group message.
type Recipient struct {
	UserID uuid.UUID `gorm:"column:user_id"`
	Muted  bool      `gorm:"column:muted"`
}

// UnreadRow: unread messages of one group for the viewer.
type UnreadRow struct {
	GroupID uuid.UUID `gorm:"column:group_id"`
	Count   int64     `gorm:"column:count"`
}

type Filter struct {
	Viewer uuid.UUID
	listing.Params
}

type Repository interface {
	// Create stores the group, its owner and the first members (one transaction).
	Create(ctx context.Context, g *Group, owner uuid.UUID, members []uuid.UUID) error
	// Get: the group with the viewer's membership (MyRole "" = not a member). ErrGroupNotFound when missing.
	Get(ctx context.Context, id, viewer uuid.UUID) (*Group, error)
	List(ctx context.Context, f Filter) (listing.Result[Group], error)
	Unread(ctx context.Context, viewer uuid.UUID) ([]UnreadRow, error)
	Update(ctx context.Context, id uuid.UUID, fields map[string]any) error
	SoftDelete(ctx context.Context, id uuid.UUID) error

	Members(ctx context.Context, groupID uuid.UUID) ([]Member, error)
	MemberIDs(ctx context.Context, groupID uuid.UUID) ([]uuid.UUID, error)
	// Audience: every member id with its mute flag (fan-out of a new message).
	Audience(ctx context.Context, groupID uuid.UUID) ([]Recipient, error)
	Member(ctx context.Context, groupID, userID uuid.UUID) (*Member, error)
	// AddMembers inserts the new members under a row lock on the group; returns who was really added
	// (already-members are skipped). ErrGroupFull when the result would pass MaxMembers.
	AddMembers(ctx context.Context, groupID, by uuid.UUID, ids []uuid.UUID) ([]uuid.UUID, error)
	// RemoveMember deletes the membership; when the owner leaves, ownership passes to the longest-
	// standing admin (else member). Returns the new owner (nil if unchanged) and the members left.
	RemoveMember(ctx context.Context, groupID, userID uuid.UUID) (newOwner *uuid.UUID, left int, err error)
	SetRole(ctx context.Context, groupID, userID uuid.UUID, role string) error
	SetMuted(ctx context.Context, groupID, userID uuid.UUID, muted bool) error
	MarkRead(ctx context.Context, groupID, userID uuid.UUID, at time.Time) error

	// People: active accounts of `role` among ids (others are dropped).
	People(ctx context.Context, ids []uuid.UUID, role string) ([]Person, error)

	AddMessage(ctx context.Context, m *Message, preview string) error
	Message(ctx context.Context, groupID, msgID uuid.UUID) (*Message, error)
	MessageByClientID(ctx context.Context, groupID, sender, clientID uuid.UUID) (*Message, error)
	// Messages: newest first, older than `before`, at most limit.
	Messages(ctx context.Context, groupID uuid.UUID, before *time.Time, limit int) ([]Message, error)
	UpdateMessage(ctx context.Context, m *Message, fields map[string]any, preview *string) error
	Pins(ctx context.Context, groupID uuid.UUID) ([]Message, error)
	CountPins(ctx context.Context, groupID uuid.UUID) (int64, error)
	// SetReaction adds / replaces the member's emoji; an empty emoji removes it.
	SetReaction(ctx context.Context, msgID, userID uuid.UUID, emoji string) error
	// Reactions of the messages, oldest first.
	Reactions(ctx context.Context, msgIDs []uuid.UUID) (map[uuid.UUID][]Reaction, error)
	// Senders: name / avatar of message authors.
	Senders(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]Person, error)
}

var (
	ErrGroupNotFound   = apperror.New(http.StatusNotFound, "GROUP_NOT_FOUND", "group not found")
	ErrNotAdmin        = apperror.New(http.StatusForbidden, "GROUP_ADMIN_ONLY", "only group admins can do this")
	ErrNotOwner        = apperror.New(http.StatusForbidden, "GROUP_OWNER_ONLY", "only the group owner can do this")
	ErrGroupFull       = apperror.New(http.StatusUnprocessableEntity, "GROUP_FULL", "a group can have at most 200 members")
	ErrNoValidPeople   = apperror.New(http.StatusUnprocessableEntity, "NO_VALID_PEOPLE", "none of these people can join this group")
	ErrBadName         = apperror.New(http.StatusUnprocessableEntity, "INVALID_GROUP_NAME", "give the group a name (1–80 characters)")
	ErrCannotChat      = apperror.New(http.StatusForbidden, "CANNOT_CREATE_GROUP", "only travellers and guides can create groups")
	ErrEmptyMessage    = apperror.New(http.StatusUnprocessableEntity, "EMPTY_MESSAGE", "write a message first")
	ErrMessageNotFound = apperror.New(http.StatusNotFound, "MESSAGE_NOT_FOUND", "message not found")
	ErrNotYourMessage  = apperror.New(http.StatusForbidden, "NOT_YOUR_MESSAGE", "you can only change your own messages")
	ErrEditWindowOver  = apperror.New(http.StatusUnprocessableEntity, "EDIT_WINDOW_OVER", "messages can only be edited for 15 minutes after sending")
	ErrNotEditable     = apperror.New(http.StatusUnprocessableEntity, "MESSAGE_NOT_EDITABLE", "this message can't be changed")
	ErrTooManyPins     = apperror.New(http.StatusUnprocessableEntity, "TOO_MANY_PINS", "a group can pin up to 20 messages — unpin one first")
	ErrOwnerProtected  = apperror.New(http.StatusForbidden, "OWNER_PROTECTED", "the group owner can't be removed or demoted")
	ErrAdminProtected  = apperror.New(http.StatusForbidden, "ADMIN_PROTECTED", "only the owner can remove or demote another admin")
	ErrUseLeave        = apperror.New(http.StatusUnprocessableEntity, "USE_LEAVE", "to remove yourself, leave the group")
	ErrBadReaction     = apperror.New(http.StatusUnprocessableEntity, "INVALID_REACTION", "pick one of the available reactions")
	ErrStorage         = apperror.New(http.StatusServiceUnavailable, "UPLOAD_UNAVAILABLE", "photo upload is not available right now")
)
