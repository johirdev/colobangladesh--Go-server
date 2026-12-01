package service

import (
	"context"
	"errors"
	"strings"

	"cholobangladesh-server/internal/modules/user/domain"
	"cholobangladesh-server/pkg/phone"
	"cholobangladesh-server/pkg/validation"

	"github.com/google/uuid"
)

// ============================================================================
// Staff ACCOUNTS (login identity) for the staff module. The staff module owns the hierarchy rules
// (who may create / ban whom); this file only touches the users table, passwords and sessions, so every
// staff login keeps the same hardened path (bcrypt, lockout, token versions, session revocation, audit).
// ============================================================================

// StaffAccountInput: a new staff login. The creator sets a strong first password.
type StaffAccountInput struct {
	Email    string
	FullName string
	Phone    string
	Password string
}

// CreateStaffAccount creates a role=admin account (email pre-verified: the creator vouches for it).
func (s *Service) CreateStaffAccount(ctx context.Context, actorID uuid.UUID, in StaffAccountInput, meta domain.RequestMeta) (uuid.UUID, error) {
	email, ok := normalizeEmail(in.Email)
	if !ok {
		return uuid.Nil, domain.ErrInvalidEmail
	}
	if !validation.StrongPassword(in.Password) {
		return uuid.Nil, domain.ErrWeakPassword
	}
	if exists, err := s.Repo.EmailExists(ctx, email); err != nil {
		return uuid.Nil, err
	} else if exists {
		return uuid.Nil, domain.ErrEmailTaken.WithMessage("an account with this email already exists")
	}
	var ph *string
	if p := strings.TrimSpace(in.Phone); p != "" {
		n, ok := phone.NormalizeBD(p)
		if !ok {
			return uuid.Nil, domain.ErrInvalidPhone
		}
		if exists, err := s.Repo.PhoneExists(ctx, n); err != nil {
			return uuid.Nil, err
		} else if exists {
			return uuid.Nil, domain.ErrPhoneTaken
		}
		ph = &n
	}
	hash, err := s.Hasher.Hash(in.Password)
	if err != nil {
		return uuid.Nil, err
	}
	t := now()
	u := &domain.User{ID: newID(), Role: domain.RoleAdmin, Status: domain.StatusActive, Email: &email, EmailVerifiedAt: &t,
		Phone: ph, PasswordHash: &hash, TokenVersion: 1}
	u.Profile = &domain.UserProfile{UserID: u.ID, FullName: strings.TrimSpace(in.FullName), PreferredLanguage: "en"}
	if err := s.Repo.CreateUser(ctx, u); err != nil {
		return uuid.Nil, err
	}
	s.audit(ctx, &u.ID, &actorID, domain.EventStaffCreated, meta, map[string]any{"email": email})
	return u.ID, nil
}

// SetStaffAccountActive bans (suspends + signs out everywhere) or re-activates a staff login.
func (s *Service) SetStaffAccountActive(ctx context.Context, actorID, id uuid.UUID, active bool, reason string, meta domain.RequestMeta) error {
	u, err := s.Repo.FindUserByID(ctx, id)
	if err != nil {
		return notFound(err, domain.ErrUserNotFound)
	}
	if u.Role != domain.RoleAdmin {
		return domain.ErrUserNotFound
	}
	status := domain.StatusActive
	if !active {
		status = domain.StatusSuspended
	}
	if u.Status == status {
		return nil
	}
	if err := s.Repo.UpdateUser(ctx, id, map[string]any{"status": status}); err != nil {
		return err
	}
	if !active {
		if err := s.revokeEverything(ctx, id); err != nil {
			return err
		}
	}
	s.invalidateAuthState(ctx, id)
	s.audit(ctx, &id, &actorID, domain.EventStatusChanged, meta, map[string]any{"from": u.Status, "to": status, "reason": reason, "staff": true})
	return nil
}

// DeleteStaffAccount soft-deletes a staff login and signs it out everywhere (history keeps the id).
func (s *Service) DeleteStaffAccount(ctx context.Context, actorID, id uuid.UUID, meta domain.RequestMeta) error {
	u, err := s.Repo.FindUserByID(ctx, id)
	if err != nil {
		return notFound(err, domain.ErrUserNotFound)
	}
	if u.Role != domain.RoleAdmin {
		return domain.ErrUserNotFound
	}
	if err := s.revokeEverything(ctx, id); err != nil {
		return err
	}
	if err := s.Repo.SoftDeleteUser(ctx, id); err != nil {
		return err
	}
	s.invalidateAuthState(ctx, id)
	s.audit(ctx, &id, &actorID, domain.EventAccountDeleted, meta, map[string]any{"by_staff": actorID.String()})
	return nil
}

// UpdateStaffName changes a staff member's display name.
func (s *Service) UpdateStaffName(ctx context.Context, id uuid.UUID, fullName string) error {
	return s.Repo.UpdateProfile(ctx, id, map[string]any{"full_name": strings.TrimSpace(fullName)})
}

// SignOutStaff revokes every session of a staff login (e.g. after a role change).
func (s *Service) SignOutStaff(ctx context.Context, id uuid.UUID) error {
	if err := s.revokeEverything(ctx, id); err != nil {
		return err
	}
	s.invalidateAuthState(ctx, id)
	return nil
}

// ConfirmPassword re-authenticates a signed-in user before a sensitive action (payout account change,
// withdrawal). Wrong passwords count towards the same lockout as login.
func (s *Service) ConfirmPassword(ctx context.Context, userID uuid.UUID, password string, meta domain.RequestMeta) error {
	u, err := s.Repo.FindUserByID(ctx, userID)
	if err != nil {
		return notFound(err, domain.ErrUserNotFound)
	}
	lockKey := "reauth:" + userID.String()
	if ttl, _ := s.Store.TTL(ctx, "login:block:"+lockKey); ttl > 0 {
		return domain.ErrAccountLocked.WithRetryAfter(ttl)
	}
	if !u.HasPassword() {
		return domain.ErrWrongPassword.WithMessage("set a password in Security first — it protects your payouts")
	}
	if !s.Hasher.Verify(*u.PasswordHash, password) {
		if err := s.loginFailed(ctx, lockKey, u, meta); errors.Is(err, domain.ErrAccountLocked) {
			return err
		}
		return domain.ErrWrongPassword.WithMessage("the password is not correct")
	}
	return nil
}
