package service

import (
	"context"
	"errors"
	"time"

	"cholobangladesh-server/internal/modules/hotel/domain"
	"cholobangladesh-server/internal/modules/hotel/dto"
	"cholobangladesh-server/internal/modules/hotel/repository"
	"cholobangladesh-server/internal/shared/web"
	"cholobangladesh-server/pkg/listing"
	"cholobangladesh-server/pkg/response"

	"github.com/google/uuid"
)

// ================================================================== public search

func (s *Service) List(ctx context.Context, q dto.HotelQuery) (response.Page[dto.HotelCard], error) {
	f := domain.HotelFilter{Status: domain.HotelApproved, DivisionID: q.Division, DistrictID: q.District,
		PropertyType: q.PropertyType, MinStars: q.Stars, MinPrice: q.MinPrice, MaxPrice: q.MaxPrice,
		GuestType: q.GuestType, Category: q.Category, Amenities: cleanList(q.Amenities, domain.Amenities),
		Guests: q.Guests, Rooms: q.Rooms, Featured: q.Featured, Params: q.Params}
	if q.Spot != "" {
		sp, err := s.repo.SpotByIDOrSlug(ctx, q.Spot)
		if err != nil {
			if errors.Is(err, web.ErrNotFound) {
				return listing.Map(listing.Empty[domain.Hotel](q.Params, repository.HotelSpec), toCard), nil
			}
			return response.Page[dto.HotelCard]{}, err
		}
		f.SpotID = sp.ID
	}
	if q.CheckIn != "" || q.CheckOut != "" {
		in, out, _, err := s.stay(q.CheckIn, q.CheckOut)
		if err != nil {
			return response.Page[dto.HotelCard]{}, err
		}
		f.CheckIn, f.CheckOut = &in, &out
	}
	res, err := s.repo.ListHotels(ctx, f)
	if err != nil {
		return response.Page[dto.HotelCard]{}, err
	}
	return listing.Map(res, toCard), nil
}

func (s *Service) Options(ctx context.Context) (*dto.OptionsResponse, error) {
	lo, hi, err := s.repo.PriceBounds(ctx)
	if err != nil {
		return nil, err
	}
	return &dto.OptionsResponse{PropertyTypes: domain.PropertyTypes, RoomCategories: domain.RoomCategories,
		GuestTypes: domain.GuestTypes, BedTypes: domain.BedTypes, Amenities: domain.Amenities,
		RoomServices: domain.RoomServices, PayoutMethods: domain.PayoutMethods, MinPrice: lo, MaxPrice: hi,
		Sorts: []string{"recommended", "price_low", "price_high", "rating", "stars", "popular", "newest"}}, nil
}

// live loads a LIVE hotel by id or slug (anything else is "not found" to the public).
func (s *Service) live(ctx context.Context, idOrSlug string) (*domain.Hotel, error) {
	var (
		h   *domain.Hotel
		err error
	)
	if id, perr := uuid.Parse(idOrSlug); perr == nil {
		h, err = s.repo.GetHotel(ctx, id)
	} else {
		h, err = s.repo.HotelBySlug(ctx, idOrSlug)
	}
	if err != nil {
		return nil, web.As(err, web.ErrNotFound, domain.ErrHotelNotFound)
	}
	if !h.Live() {
		return nil, domain.ErrHotelNotFound
	}
	return h, nil
}

func (s *Service) Get(ctx context.Context, idOrSlug string) (*dto.HotelResponse, error) {
	h, err := s.live(ctx, idOrSlug)
	if err != nil {
		return nil, err
	}
	r := toDetail(h, true)
	return &r, nil
}

// Availability prices every room type for the stay and says how many rooms are free.
func (s *Service) Availability(ctx context.Context, idOrSlug string, q dto.AvailabilityQuery) (*dto.AvailabilityResponse, error) {
	h, err := s.live(ctx, idOrSlug)
	if err != nil {
		return nil, err
	}
	in, out, n, err := s.stay(q.CheckIn, q.CheckOut)
	if err != nil {
		return nil, err
	}
	want := max(q.Rooms, 1)
	ids := []uuid.UUID{}
	for i := range h.Rooms {
		if h.Rooms[i].IsActive {
			ids = append(ids, h.Rooms[i].ID)
		}
	}
	use, err := s.repo.RoomUsage(ctx, ids, in, out, uuid.Nil)
	if err != nil {
		return nil, err
	}
	peak := peakUse(use)
	res := &dto.AvailabilityResponse{CheckIn: q.CheckIn, CheckOut: q.CheckOut, Nights: n, Rooms: []dto.RoomResponse{}}
	for i := range h.Rooms {
		r := &h.Rooms[i]
		if !r.IsActive {
			continue
		}
		dr := toRoom(r)
		free := max(r.TotalRooms-peak[r.ID], 0)
		_, total := price(r, in, out)
		stay := total * want
		dr.Available, dr.StayTotal, dr.NightCount = &free, &stay, &n
		res.Rooms = append(res.Rooms, dr)
	}
	return res, nil
}

func (s *Service) Reviews(ctx context.Context, idOrSlug string, q dto.ReviewQuery) (*dto.ReviewList, error) {
	h, err := s.live(ctx, idOrSlug)
	if err != nil {
		return nil, err
	}
	return s.reviews(ctx, h.ID, q, false)
}

func (s *Service) reviews(ctx context.Context, hotelID uuid.UUID, q dto.ReviewQuery, includeHidden bool) (*dto.ReviewList, error) {
	avg, count, stars, err := s.repo.ReviewSummary(ctx, hotelID)
	if err != nil {
		return nil, err
	}
	res, err := s.repo.ListReviews(ctx, domain.ReviewFilter{HotelID: hotelID, WithPhotos: q.WithPhotos,
		IncludeHide: includeHidden, Params: q.Params})
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	return &dto.ReviewList{Summary: dto.ReviewSummary{Average: avg, Count: count, Stars: stars},
		Reviews: listing.Map(res, func(r *domain.Review) dto.ReviewResponse { return toReview(r, now) })}, nil
}

// ================================================================== pricing & availability

// stay validates a check-in / check-out pair: today or later, 1–30 nights, at most a year ahead.
func (s *Service) stay(ci, co string) (time.Time, time.Time, int, error) {
	in, ok1 := parseDate(ci)
	out, ok2 := parseDate(co)
	if !ok1 || !ok2 {
		return in, out, 0, domain.ErrBadDates
	}
	today := s.today()
	if in.Before(today) {
		return in, out, 0, domain.ErrPastDate
	}
	n := int(out.Sub(in).Hours() / 24)
	if n < 1 || n > domain.MaxNights || in.After(today.AddDate(0, 0, domain.MaxBookAhead)) {
		return in, out, 0, domain.ErrBadDates
	}
	return in, out, n, nil
}

// price returns the per-night breakdown and the total for ONE room.
func price(r *domain.RoomType, in, out time.Time) ([]domain.Night, int) {
	list := []domain.Night{}
	total := 0
	for d := in; d.Before(out); d = d.AddDate(0, 0, 1) {
		p := r.NightPrice(d)
		list = append(list, domain.Night{Date: d.Format(time.DateOnly), Price: p})
		total += p
	}
	return list, total
}

// peakUse is the busiest night per room type.
func peakUse(use []domain.RoomUse) map[uuid.UUID]int {
	peak := map[uuid.UUID]int{}
	for _, u := range use {
		if u.Rooms > peak[u.RoomTypeID] {
			peak[u.RoomTypeID] = u.Rooms
		}
	}
	return peak
}

// Calendar returns per-night availability and prices for the date-range picker.
// Each room type: rooms still free that night and the price of that night (weekend rate on Thu/Fri).
func (s *Service) Calendar(ctx context.Context, idOrSlug string, q dto.CalendarQuery) (*dto.CalendarResponse, error) {
	h, err := s.live(ctx, idOrSlug)
	if err != nil {
		return nil, err
	}
	today := s.today()
	from := today
	if t, ok := parseDate(q.From); ok && t.After(today) {
		from = t
	}
	days := q.Days
	if days <= 0 {
		days = 62
	}
	days = min(days, domain.CalendarMaxDays)
	to := from.AddDate(0, 0, days)

	var only uuid.UUID
	if id, err := uuid.Parse(q.RoomID); err == nil {
		only = id
	}
	rooms := []*domain.RoomType{}
	ids := []uuid.UUID{}
	for i := range h.Rooms {
		r := &h.Rooms[i]
		if r.IsActive && (only == uuid.Nil || r.ID == only) {
			rooms = append(rooms, r)
			ids = append(ids, r.ID)
		}
	}
	use, err := s.repo.RoomUsage(ctx, ids, from, to, uuid.Nil)
	if err != nil {
		return nil, err
	}
	used := map[string]int{} // room|date → rooms taken
	for _, u := range use {
		used[u.RoomTypeID.String()+"|"+u.Date.Format(time.DateOnly)] = u.Rooms
	}
	res := &dto.CalendarResponse{From: from.Format(time.DateOnly), Days: make([]dto.CalendarDay, 0, days)}
	for d := from; d.Before(to); d = d.AddDate(0, 0, 1) {
		day := dto.CalendarDay{Date: d.Format(time.DateOnly), Rooms: make([]dto.CalendarRoom, 0, len(rooms))}
		for _, r := range rooms {
			free := max(r.TotalRooms-used[r.ID.String()+"|"+day.Date], 0)
			p := r.NightPrice(d)
			day.Rooms = append(day.Rooms, dto.CalendarRoom{RoomTypeID: r.ID.String(), Free: free, Price: p})
			if free > 0 {
				day.Available = true
				if day.MinPrice == nil || p < *day.MinPrice {
					v := p
					day.MinPrice = &v
				}
			}
		}
		res.Days = append(res.Days, day)
	}
	return res, nil
}
