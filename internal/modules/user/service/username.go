package service

import (
	"context"
	"errors"

	"cholobangladesh-server/internal/modules/user/domain"
	"cholobangladesh-server/internal/modules/user/dto"
	"cholobangladesh-server/pkg/apperror"

	"github.com/google/uuid"
)

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// ChangeUsername sets my handle (@johir123). Case-insensitively unique; a handle that ever belonged to
// someone (even a deleted account) can't be taken.
func (s *Service) ChangeUsername(ctx context.Context, userID uuid.UUID, req dto.UsernameRequest) (*dto.MeResponse, error) {
	u, err := s.Repo.FindUserByID(ctx, userID)
	if err != nil {
		return nil, notFound(err, domain.ErrUserNotFound)
	}
	name := domain.NormalizeUsername(req.Username)
	if err := domain.ValidateUsername(name); err != nil {
		return nil, err
	}
	if deref(u.Username) != name { // unchanged → nothing to do
		if taken, err := s.Repo.UsernameExists(ctx, name); err != nil {
			return nil, err
		} else if taken {
			return nil, domain.ErrUsernameTaken
		}
		if err := s.Repo.SetUsername(ctx, userID, name); err != nil {
			return nil, err
		}
	}
	return s.GetMe(ctx, userID)
}

// UsernameAvailable checks a handle while the user types; when it can't be used it suggests free ones.
func (s *Service) UsernameAvailable(ctx context.Context, userID uuid.UUID, raw string) (*dto.UsernameAvailability, error) {
	name := domain.NormalizeUsername(raw)
	out := &dto.UsernameAvailability{Username: name}
	if u, err := s.Repo.FindUserByID(ctx, userID); err == nil && deref(u.Username) == name {
		out.Available, out.Mine = true, true
		return out, nil
	}
	if err := domain.ValidateUsername(name); err != nil {
		if ae, ok := errors.AsType[*apperror.Error](err); ok {
			out.Reason = ae.Code
		}
	} else if taken, err := s.Repo.UsernameExists(ctx, name); err != nil {
		return nil, err
	} else if taken {
		out.Reason = domain.ErrUsernameTaken.Code
	} else {
		out.Available = true
		return out, nil
	}
	// a few free alternatives built from what they typed
	base := domain.UsernameBase(name)
	for attempt := 0; len(out.Suggestions) < 3 && attempt < 12; attempt++ {
		cand := domain.UsernameCandidate(base, attempt)
		if domain.ValidateUsername(cand) != nil {
			continue
		}
		if taken, err := s.Repo.UsernameExists(ctx, cand); err == nil && !taken {
			out.Suggestions = append(out.Suggestions, cand)
		}
	}
	return out, nil
}
