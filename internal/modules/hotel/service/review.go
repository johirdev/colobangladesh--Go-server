package service

import (
	"context"
	"errors"
	"math"
	"mime/multipart"
	"strconv"
	"strings"
	"time"

	"cholobangladesh-server/internal/modules/hotel/domain"
	"cholobangladesh-server/internal/modules/hotel/dto"
	"cholobangladesh-server/internal/shared"
	"cholobangladesh-server/internal/shared/web"
	"cholobangladesh-server/pkg/listing"
	"cholobangladesh-server/pkg/response"
	"cholobangladesh-server/pkg/validation"

	"github.com/google/uuid"
)

// ReviewInput comes from a multipart form (photos are optional).
type ReviewInput struct {
	Rating       string
	Title        string
	Comment      string
	Images       []*multipart.FileHeader
	RemoveImages []string // edit only: photo ids to delete
}

func parseRating(v string) (float64, error) {
	r, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil || r < 1 || r > 5 || math.Mod(r*2, 1) != 0 {
		return 0, domain.ErrBadRating
	}
	return r, nil
}

func (s *Service) reviewImages(ctx context.Context, hotelID uuid.UUID, files []*multipart.FileHeader) ([]domain.ReviewImage, []string, error) {
	imgs := []domain.ReviewImage{}
	var uploaded []string
	if len(files) == 0 {
		return imgs, uploaded, nil
	}
	if s.files == nil {
		return nil, nil, domain.ErrUploadsOff
	}
	for i, fh := range files {
		id, url, pid, err := s.uploadPublic(ctx, "hotel-reviews/"+hotelID.String(), fh)
		if err != nil {
			s.deleteFiles(uploaded, false)
			return nil, nil, err
		}
		uploaded = append(uploaded, pid)
		imgs = append(imgs, domain.ReviewImage{ID: id, URL: url, PublicID: &pid, Position: i, CreatedAt: time.Now().UTC()})
	}
	return imgs, uploaded, nil
}

// CreateReview: the guest of a paid stay, after check-in, once. Rating 1–5 in 0.5 steps.
func (s *Service) CreateReview(ctx context.Context, userID, bookingID uuid.UUID, in ReviewInput) (*dto.ReviewResponse, error) {
	rating, err := parseRating(in.Rating)
	if err != nil {
		return nil, err
	}
	comment := strings.TrimSpace(in.Comment)
	if len([]rune(comment)) < 10 || len([]rune(comment)) > 3000 {
		return nil, validation.Field("comment", "len", "tell other travellers about your stay (10–3000 characters)")
	}
	if len(in.Images) > domain.MaxReviewImages {
		return nil, domain.ErrTooManyImages.WithMessage("a review can have at most 5 photos")
	}
	b, err := s.repo.GetBooking(ctx, bookingID)
	if err != nil || b.UserID != userID {
		return nil, domain.ErrBookingNotFound
	}
	// Reviews open after the stay is over (check-out date reached, or the hotel checked the guest out).
	if b.PaymentStatus != domain.PayPaid || b.Status != domain.BookingCompleted {
		return nil, domain.ErrNotStayed
	}
	if b.HasReview {
		return nil, domain.ErrAlreadyReviewed
	}
	imgs, uploaded, err := s.reviewImages(ctx, b.HotelID, in.Images)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	rv := &domain.Review{ID: newID(), BookingID: b.ID, HotelID: b.HotelID, UserID: userID, Rating: rating,
		Title: trim(&in.Title), Comment: comment, IsVisible: true, EditableUntil: now.Add(domain.ReviewEditHours * time.Hour),
		CreatedAt: now, UpdatedAt: now}
	for i := range imgs {
		imgs[i].ReviewID = rv.ID
	}
	rv.Images = imgs
	if err := s.repo.CreateReview(ctx, rv); err != nil {
		s.deleteFiles(uploaded, false)
		if errors.Is(err, web.ErrDuplicate) {
			return nil, domain.ErrAlreadyReviewed
		}
		return nil, err
	}
	s.notify.Notify(ctx, []uuid.UUID{b.OwnerID}, shared.Notification{Type: "hotel_review.new",
		Title: "New review · " + strconv.FormatFloat(rating, 'f', 1, 64) + "★", Body: b.GuestName + ": " + truncate(comment, 120),
		Link: "/hotel-panel/reviews"})
	return s.review(ctx, rv.ID)
}

// EditReview: only the author, only within 48 hours of posting.
func (s *Service) EditReview(ctx context.Context, userID, reviewID uuid.UUID, in ReviewInput) (*dto.ReviewResponse, error) {
	rv, err := s.repo.GetReview(ctx, reviewID)
	if err != nil || rv.UserID != userID {
		return nil, domain.ErrReviewNotFound
	}
	if !time.Now().Before(rv.EditableUntil) {
		return nil, domain.ErrReviewLocked
	}
	f := map[string]any{}
	if strings.TrimSpace(in.Rating) != "" {
		r, err := parseRating(in.Rating)
		if err != nil {
			return nil, err
		}
		f["rating"] = r
	}
	if c := strings.TrimSpace(in.Comment); c != "" {
		if len([]rune(c)) < 10 || len([]rune(c)) > 3000 {
			return nil, validation.Field("comment", "len", "10–3000 characters")
		}
		f["comment"] = c
	}
	if in.Title != "" {
		f["title"] = trim(&in.Title)
	}
	remove := []uuid.UUID{}
	for _, v := range in.RemoveImages {
		if id, err := uuid.Parse(v); err == nil {
			remove = append(remove, id)
		}
	}
	if len(rv.Images)-len(remove)+len(in.Images) > domain.MaxReviewImages {
		return nil, domain.ErrTooManyImages.WithMessage("a review can have at most 5 photos")
	}
	imgs, uploaded, err := s.reviewImages(ctx, rv.HotelID, in.Images)
	if err != nil {
		return nil, err
	}
	err = s.repo.Tx(ctx, func(r domain.Repository) error {
		if len(f) > 0 {
			if err := r.UpdateReview(ctx, rv.ID, f); err != nil {
				return err
			}
		}
		gone, err := r.DeleteReviewImages(ctx, rv.ID, remove)
		if err != nil {
			return err
		}
		ids := []string{}
		for _, g := range gone {
			if g.PublicID != nil {
				ids = append(ids, *g.PublicID)
			}
		}
		defer s.deleteFiles(ids, false)
		if len(imgs) > 0 {
			if err := r.AddReviewImages(ctx, rv.ID, imgs); err != nil {
				return err
			}
		}
		return r.RefreshRating(ctx, rv.HotelID)
	})
	if err != nil {
		s.deleteFiles(uploaded, false)
		return nil, err
	}
	return s.review(ctx, rv.ID)
}

func (s *Service) review(ctx context.Context, id uuid.UUID) (*dto.ReviewResponse, error) {
	rv, err := s.repo.GetReview(ctx, id)
	if err != nil {
		return nil, domain.ErrReviewNotFound
	}
	out := toReview(rv, time.Now().UTC())
	return &out, nil
}

// MyReviewForBooking returns the tourist's review of one stay (404 when there is none yet).
func (s *Service) MyReviewForBooking(ctx context.Context, userID, bookingID uuid.UUID) (*dto.ReviewResponse, error) {
	rv, err := s.repo.ReviewByBooking(ctx, bookingID)
	if err != nil || rv.UserID != userID {
		return nil, domain.ErrReviewNotFound
	}
	out := toReview(rv, time.Now().UTC())
	return &out, nil
}

func (s *Service) MyHotelReviews(ctx context.Context, userID uuid.UUID, p listing.Params) (response.Page[dto.ReviewResponse], error) {
	res, err := s.repo.ListReviews(ctx, domain.ReviewFilter{UserID: userID, IncludeHide: true, Params: p})
	if err != nil {
		return response.Page[dto.ReviewResponse]{}, err
	}
	now := time.Now().UTC()
	return listing.Map(res, func(r *domain.Review) dto.ReviewResponse { return toReview(r, now) }), nil
}
