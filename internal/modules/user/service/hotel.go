package service

import (
	"context"
	"errors"
	"strings"

	"cholobangladesh-server/internal/modules/user/domain"
	"cholobangladesh-server/internal/modules/user/dto"
	"cholobangladesh-server/pkg/validation"
)

// =====================================================================
// Hotel account registration (B2B): email OTP -> verify -> complete.
// The account gets role "hotel"; the hotel module then creates its draft listing.
// =====================================================================

const ticketRegisterHotel = "register_hotel"

func (s *Service) SendHotelRegistrationOTP(ctx context.Context, rawEmail string, meta domain.RequestMeta) (*dto.OTPSentResponse, error) {
	// Same checks, OTP limits and cooldowns as tourist e-mail sign-up.
	return s.SendUserRegistrationOTP(ctx, rawEmail, meta)
}

func (s *Service) VerifyHotelRegistrationOTP(ctx context.Context, rawEmail, code string) (*dto.VerificationTicketResponse, error) {
	email, ok := normalizeEmail(rawEmail)
	if !ok {
		return nil, validation.Field("email", "email", "must be a valid email address")
	}
	if err := s.verifyOTP(ctx, purposeRegister, email, email, code); err != nil {
		return nil, err
	}
	return s.issueTicket(ctx, ticketRegisterHotel, email, s.cfg.RegistrationTTL)
}

// CompleteHotelRegistration creates the hotel account with the chosen username and password.
func (s *Service) CompleteHotelRegistration(ctx context.Context, req dto.CompleteHotelRegistrationRequest, meta domain.RequestMeta) (*dto.AuthResponse, error) {
	email, err := s.peekTicket(ctx, ticketRegisterHotel, req.RegistrationToken)
	if err != nil {
		return nil, err
	}
	username := domain.NormalizeUsername(req.Username)
	if err := domain.ValidateUsername(username); err != nil {
		return nil, err
	}
	if taken, err := s.Repo.UsernameExists(ctx, username); err != nil {
		return nil, err
	} else if taken {
		return nil, domain.ErrUsernameTaken
	}
	h, err := s.Hasher.Hash(req.Password)
	if err != nil {
		return nil, err
	}

	t := now()
	u := &domain.User{
		ID: newID(), Role: domain.RoleHotel, Status: domain.StatusActive, Username: &username,
		Email: &email, EmailVerifiedAt: &t, PasswordHash: &h, TokenVersion: 1,
	}
	u.Profile = &domain.UserProfile{UserID: u.ID, FullName: strings.TrimSpace(req.FullName),
		CountryCode: ptr("BD"), PreferredLanguage: "en", WhatsappNumber: trimPtr(req.Phone)}

	if err := s.Repo.CreateUser(ctx, u); err != nil {
		if errors.Is(err, domain.ErrDuplicate) {
			if taken, _ := s.Repo.UsernameExists(ctx, username); taken {
				return nil, domain.ErrUsernameTaken
			}
			return nil, domain.ErrEmailTaken
		}
		return nil, err
	}
	s.burnTicket(ctx, ticketRegisterHotel, req.RegistrationToken)
	s.audit(ctx, &u.ID, &u.ID, domain.EventRegistered, meta, map[string]any{"role": u.Role, "method": "email_otp"})
	return s.issueAuth(ctx, u, meta, true)
}

// LoginAs is password login for a portal that accepts only one role (the hotel portal).
// A wrong account type is rejected BEFORE a session is created, so no token is ever issued for it.
func (s *Service) LoginAs(ctx context.Context, role domain.Role, req dto.LoginRequest, meta domain.RequestMeta) (*dto.AuthResponse, error) {
	kind, ident, err := parseIdentifier(req.Identifier)
	if err != nil {
		return nil, err
	}
	if err := s.checkLoginLock(ctx, ident, meta.IP); err != nil {
		return nil, err
	}
	u, err := s.findByIdentifier(ctx, kind, ident)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return nil, err
	}
	if u == nil || !u.HasPassword() || !contactVerified(u, kind) {
		s.Hasher.Equalize(req.Password)
		return nil, s.loginFailed(ctx, ident, nil, meta)
	}
	if !s.Hasher.Verify(*u.PasswordHash, req.Password) {
		return nil, s.loginFailed(ctx, ident, u, meta)
	}
	if u.Role != role {
		return nil, domain.ErrWrongPortal
	}
	if err := accountUsable(u); err != nil {
		return nil, err
	}
	_, _ = s.Store.Del(ctx, "login:fail:"+ident)
	s.markLogin(ctx, u, meta, "password")
	return s.issueAuth(ctx, u, meta, false)
}
