package service

import (
	"context"
	"errors"
	"log/slog"
	"mime/multipart"
	"strings"
	"time"

	"cholobangladesh-server/internal/modules/hotel/domain"
	"cholobangladesh-server/internal/modules/hotel/dto"
	"cholobangladesh-server/internal/platform/realtime"
	"cholobangladesh-server/internal/shared"
	"cholobangladesh-server/internal/shared/web"
	"cholobangladesh-server/pkg/imageutil"
	"cholobangladesh-server/pkg/jsonb"
	"cholobangladesh-server/pkg/listing"
	"cholobangladesh-server/pkg/response"
	"cholobangladesh-server/pkg/validation"

	"github.com/google/uuid"
	"github.com/lib/pq"
)

const minImageSide = 400

// ================================================================== my hotel

// EnsureHotel creates the draft listing of a new hotel account (idempotent).
func (s *Service) EnsureHotel(ctx context.Context, ownerID uuid.UUID, name string) (*domain.Hotel, error) {
	if h, err := s.repo.HotelByOwner(ctx, ownerID); err == nil {
		return h, nil
	} else if !errors.Is(err, web.ErrNotFound) {
		return nil, err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = "My hotel"
	}
	slug, err := s.uniqueSlug(ctx, name, uuid.Nil)
	if err != nil {
		return nil, err
	}
	h := &domain.Hotel{ID: newID(), OwnerID: ownerID, Slug: slug, Name: truncate(name, 150), PropertyType: "hotel",
		CheckInTime: "14:00", CheckOutTime: "12:00", Amenities: pq.StringArray{}, SupportContacts: jsonb.JSON("[]"),
		Status: domain.HotelDraft, CommissionPercent: shared.DefaultHotelCommission}
	if rate, ok := s.platformRate(ctx); ok {
		h.CommissionPercent = rate.Percent
	}
	if err := s.repo.CreateHotel(ctx, h); err != nil {
		if errors.Is(err, web.ErrDuplicate) { // created concurrently
			return s.repo.HotelByOwner(ctx, ownerID)
		}
		return nil, err
	}
	return s.repo.GetHotel(ctx, h.ID)
}

func (s *Service) uniqueSlug(ctx context.Context, name string, except uuid.UUID) (string, error) {
	base := web.Slugify(name)
	if base == "" {
		base = "hotel"
	}
	base = strings.Trim(truncate(base, 56), "-")
	slug := base
	for i := 0; i < 20; i++ {
		taken, err := s.repo.SlugTaken(ctx, slug, except)
		if err != nil {
			return "", err
		}
		if !taken {
			return slug, nil
		}
		slug = base + "-" + strings.ToLower(randCode("", 4))
	}
	return "", domain.ErrSlugTaken
}

// mine loads the caller's hotel (creating the draft if the account somehow has none).
func (s *Service) mine(ctx context.Context, ownerID uuid.UUID) (*domain.Hotel, error) {
	h, err := s.repo.HotelByOwner(ctx, ownerID)
	if errors.Is(err, web.ErrNotFound) {
		return s.EnsureHotel(ctx, ownerID, "")
	}
	return h, err
}

func (s *Service) MyHotel(ctx context.Context, ownerID uuid.UUID) (*dto.MyHotelResponse, error) {
	h, err := s.mine(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	r := s.toMine(h)
	return &r, nil
}

func (s *Service) UpdateHotel(ctx context.Context, ownerID uuid.UUID, req dto.UpdateHotelRequest) (*dto.MyHotelResponse, error) {
	h, err := s.mine(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	if h.Status == domain.HotelSuspended {
		return nil, domain.ErrHotelSuspended
	}
	f := map[string]any{}
	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		f["name"] = name
		// The public URL stays stable once the hotel has been approved.
		if h.Status == domain.HotelDraft || h.Status == domain.HotelRejected {
			slug, err := s.uniqueSlug(ctx, name, h.ID)
			if err != nil {
				return nil, err
			}
			f["slug"] = slug
		}
	}
	setStr := func(col string, v *string) {
		if v != nil {
			f[col] = trim(v)
		}
	}
	setStr("headline", req.Headline)
	if req.Description != nil {
		f["description"] = strings.TrimSpace(*req.Description)
	}
	if req.PropertyType != nil {
		f["property_type"] = *req.PropertyType
	}
	if req.StarRating != nil {
		f["star_rating"] = *req.StarRating
	}
	if req.DistrictID != nil {
		div, ok, err := s.repo.DistrictInfo(ctx, *req.DistrictID)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, validation.Field("district_id", "exists", "unknown district")
		}
		f["district_id"], f["division_id"] = *req.DistrictID, div
	}
	if req.UpazilaID != nil {
		f["upazila_id"] = *req.UpazilaID
	}
	setStr("address", req.Address)
	if req.Latitude != nil {
		f["latitude"] = *req.Latitude
	}
	if req.Longitude != nil {
		f["longitude"] = *req.Longitude
	}
	if req.GoogleMapURL != nil {
		u := trim(req.GoogleMapURL)
		if u != nil && !strings.HasPrefix(*u, "https://") {
			return nil, validation.Field("google_map_url", "url", "must be an https:// Google Maps link")
		}
		f["google_map_url"] = u
	}
	for col, v := range map[string]*string{"check_in_time": req.CheckInTime, "check_out_time": req.CheckOutTime} {
		if v != nil {
			if _, err := time.Parse("15:04", *v); err != nil {
				return nil, validation.Field(col, "time", "use HH:MM, e.g. 14:00")
			}
			f[col] = *v
		}
	}
	if req.Amenities != nil {
		f["amenities"] = pq.StringArray(cleanList(req.Amenities, domain.Amenities))
	}
	setStr("policies", req.Policies)
	setStr("cancellation_policy", req.CancellationPolicy)
	if req.TradeLicenseNumber != nil {
		if h.Status == domain.HotelApproved && h.TradeLicenseNumber != nil && *h.TradeLicenseNumber != strings.TrimSpace(*req.TradeLicenseNumber) {
			return nil, validation.Field("trade_license_number", "locked", "the verified trade licence can only be changed by CholoBangladesh support")
		}
		setStr("trade_license_number", req.TradeLicenseNumber)
	}
	setStr("support_phone", req.SupportPhone)
	setStr("support_email", req.SupportEmail)
	setStr("support_whatsapp", req.SupportWhatsapp)
	if req.SupportContacts != nil {
		list := make([]domain.SupportContact, 0, len(req.SupportContacts))
		for _, c := range req.SupportContacts {
			list = append(list, domain.SupportContact{Name: strings.TrimSpace(c.Name), Role: strings.TrimSpace(c.Role),
				Phone: strings.TrimSpace(c.Phone), Email: strings.TrimSpace(c.Email), WhatsApp: strings.TrimSpace(c.WhatsApp)})
		}
		f["support_contacts"] = jsonb.From(list)
	}
	if len(f) > 0 {
		if err := s.repo.UpdateHotel(ctx, h.ID, f); err != nil {
			return nil, web.As(err, web.ErrDuplicate, domain.ErrSlugTaken)
		}
	}
	if req.NearbySpots != nil {
		if err := s.setSpots(ctx, h.ID, req.NearbySpots); err != nil {
			return nil, err
		}
	}
	return s.MyHotel(ctx, ownerID)
}

func (s *Service) setSpots(ctx context.Context, hotelID uuid.UUID, in []dto.NearbySpot) error {
	ids := []uuid.UUID{}
	dist := map[uuid.UUID]*float64{}
	for _, n := range in {
		id, err := uuid.Parse(n.SpotID)
		if err != nil {
			continue
		}
		if _, dup := dist[id]; !dup {
			ids = append(ids, id)
		}
		dist[id] = n.DistanceKm
	}
	found, err := s.repo.SpotsByIDs(ctx, ids)
	if err != nil {
		return err
	}
	ok := map[uuid.UUID]bool{}
	for _, sp := range found {
		ok[sp.ID] = true
	}
	rows := []domain.HotelSpot{}
	for _, id := range ids {
		if ok[id] {
			rows = append(rows, domain.HotelSpot{HotelID: hotelID, SpotID: id, DistanceKm: dist[id], Position: len(rows)})
		}
	}
	return s.repo.SetSpots(ctx, hotelID, rows)
}

// SubmitForReview sends the listing to CholoBangladesh for verification.
func (s *Service) SubmitForReview(ctx context.Context, ownerID uuid.UUID) (*dto.MyHotelResponse, error) {
	h, err := s.mine(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	if h.Status != domain.HotelDraft && h.Status != domain.HotelRejected {
		return nil, domain.ErrHotelStatus
	}
	if missing := Missing(h); len(missing) > 0 {
		return nil, domain.ErrHotelIncomplete.WithDetails(map[string]any{"missing": missing})
	}
	now := time.Now().UTC()
	if err := s.repo.UpdateHotel(ctx, h.ID, map[string]any{"status": domain.HotelPending, "submitted_at": now,
		"status_reason": nil}); err != nil {
		return nil, err
	}
	s.notify.NotifyRole(ctx, shared.RoleAdmin, shared.Notification{Type: "hotel.submitted", Title: "Hotel waiting for verification",
		Body: h.Name + " submitted its listing and trade licence for review.", Link: "/admin/hotels/" + h.ID.String(),
		Data: map[string]any{"hotel_id": h.ID.String()}})
	return s.MyHotel(ctx, ownerID)
}

// ================================================================== hotel photos

func (s *Service) uploadPublic(ctx context.Context, path string, fh *multipart.FileHeader) (uuid.UUID, string, string, error) {
	img, err := imageutil.Read(fh, s.maxBytes, minImageSide)
	if err != nil {
		return uuid.Nil, "", "", err
	}
	id := newID()
	url, pid, err := s.files.UploadPublic(ctx, img.Data, path, id.String())
	if err != nil {
		slog.Error("hotel image upload failed", "path", path, "err", err)
		return uuid.Nil, "", "", domain.ErrUploadsOff
	}
	return id, url, pid, nil
}

func (s *Service) UploadImages(ctx context.Context, ownerID uuid.UUID, files []*multipart.FileHeader, captions []string) (*dto.MyHotelResponse, error) {
	if s.files == nil {
		return nil, domain.ErrUploadsOff
	}
	if len(files) == 0 {
		return nil, validation.Field("images", "required", "attach at least one photo")
	}
	h, err := s.mine(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	if len(h.Images)+len(files) > domain.MaxHotelImages {
		return nil, domain.ErrTooManyImages.WithMessage("a hotel can have at most 20 photos")
	}
	imgs := make([]domain.Image, 0, len(files))
	var uploaded []string
	for i, fh := range files {
		id, url, pid, err := s.uploadPublic(ctx, "hotels/"+h.ID.String(), fh)
		if err != nil {
			s.deleteFiles(uploaded, false)
			return nil, err
		}
		uploaded = append(uploaded, pid)
		im := domain.Image{ID: id, URL: url, PublicID: &pid}
		if i < len(captions) {
			im.Caption = trim(&captions[i])
		}
		imgs = append(imgs, im)
	}
	if err := s.repo.AddImages(ctx, h.ID, imgs); err != nil {
		s.deleteFiles(uploaded, false)
		return nil, err
	}
	return s.MyHotel(ctx, ownerID)
}

func (s *Service) UpdateImage(ctx context.Context, ownerID, imageID uuid.UUID, req dto.UpdateImageRequest) (*dto.MyHotelResponse, error) {
	h, err := s.mine(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	if req.Caption != nil {
		if err := s.repo.UpdateImage(ctx, h.ID, imageID, map[string]any{"caption": trim(req.Caption)}); err != nil {
			return nil, web.As(err, web.ErrNotFound, domain.ErrImageNotFound)
		}
	}
	if req.Cover {
		if err := s.repo.MakeCover(ctx, h.ID, imageID); err != nil {
			return nil, web.As(err, web.ErrNotFound, domain.ErrImageNotFound)
		}
	}
	return s.MyHotel(ctx, ownerID)
}

func (s *Service) DeleteImage(ctx context.Context, ownerID, imageID uuid.UUID) (*dto.MyHotelResponse, error) {
	h, err := s.mine(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	img, err := s.repo.DeleteImage(ctx, h.ID, imageID)
	if err != nil {
		return nil, web.As(err, web.ErrNotFound, domain.ErrImageNotFound)
	}
	if img.PublicID != nil {
		s.deleteFiles([]string{*img.PublicID}, false)
	}
	return s.MyHotel(ctx, ownerID)
}

// UploadTradeLicense stores the licence photo as a PRIVATE file (only admins get a signed link).
func (s *Service) UploadTradeLicense(ctx context.Context, ownerID uuid.UUID, fh *multipart.FileHeader) (*dto.MyHotelResponse, error) {
	if s.files == nil {
		return nil, domain.ErrUploadsOff
	}
	h, err := s.mine(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	if h.Status == domain.HotelApproved || h.Status == domain.HotelPending {
		return nil, domain.ErrHotelStatus.WithMessage("the trade licence can be replaced while the listing is a draft or was rejected")
	}
	img, err := imageutil.Read(fh, s.maxBytes, 600)
	if err != nil {
		return nil, err
	}
	pid, err := s.files.UploadPrivate(ctx, img.Data, "hotel-licenses/"+h.ID.String(), newID().String())
	if err != nil {
		slog.Error("trade licence upload failed", "hotel", h.ID, "err", err)
		return nil, domain.ErrUploadsOff
	}
	if err := s.repo.UpdateHotel(ctx, h.ID, map[string]any{"trade_license_public_id": pid}); err != nil {
		s.deleteFiles([]string{pid}, true)
		return nil, err
	}
	if h.TradeLicensePublicID != nil {
		s.deleteFiles([]string{*h.TradeLicensePublicID}, true)
	}
	return s.MyHotel(ctx, ownerID)
}

// SetPayoutAccount stores where CholoBangladesh pays the hotel; the number is encrypted at rest.
func (s *Service) SetPayoutAccount(ctx context.Context, ownerID uuid.UUID, req dto.PayoutAccountRequest) (*dto.MyHotelResponse, error) {
	h, err := s.mine(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	num := strings.TrimSpace(req.AccountNumber)
	if req.Method != "bank" && len(num) != 11 {
		return nil, validation.Field("account_number", "len", "mobile banking numbers have 11 digits (01XXXXXXXXX)")
	}
	if req.Method == "bank" && req.BankName == nil {
		return nil, validation.Field("bank_name", "required", "bank name is required for bank transfers")
	}
	enc, err := s.cipher.Encrypt(num)
	if err != nil {
		return nil, err
	}
	f := map[string]any{"payout_method": req.Method, "payout_account_name": strings.TrimSpace(req.AccountName),
		"payout_account_enc": enc, "payout_account_last4": num[len(num)-4:], "payout_bank_name": trim(req.BankName),
		"payout_branch": trim(req.Branch), "payout_routing": trim(req.Routing)}
	if err := s.repo.UpdateHotel(ctx, h.ID, f); err != nil {
		return nil, err
	}
	s.notify.Notify(ctx, []uuid.UUID{ownerID}, shared.Notification{Type: "hotel.payout_account",
		Title: "Payout account changed", Body: "Your payout account was updated. If this was not you, contact CholoBangladesh support immediately.",
		Link: "/hotel-panel/payouts"})
	return s.MyHotel(ctx, ownerID)
}

// ================================================================== rooms

func (s *Service) CreateRoom(ctx context.Context, ownerID uuid.UUID, req dto.RoomRequest) (*dto.RoomResponse, error) {
	h, err := s.mine(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	if req.Name == nil || req.PricePerNight == nil {
		return nil, validation.Field("name", "required", "name and price_per_night are required")
	}
	if n, err := s.repo.CountRooms(ctx, h.ID); err != nil {
		return nil, err
	} else if n >= domain.MaxRoomTypes {
		return nil, domain.ErrTooManyRooms
	}
	r := &domain.RoomType{ID: newID(), HotelID: h.ID, Name: strings.TrimSpace(*req.Name), Category: "standard",
		GuestType: "any", BedType: "double", MaxAdults: 2, TotalRooms: 1, Refundable: true, IsActive: true,
		PricePerNight: *req.PricePerNight, Services: pq.StringArray{}}
	applyRoom(r, req)
	if err := validRoom(r); err != nil {
		return nil, err
	}
	if err := s.repo.CreateRoom(ctx, r); err != nil {
		return nil, err
	}
	_ = s.repo.RefreshPriceRange(ctx, h.ID)
	return s.room(ctx, h.ID, r.ID)
}

func applyRoom(r *domain.RoomType, req dto.RoomRequest) {
	if req.Name != nil {
		r.Name = strings.TrimSpace(*req.Name)
	}
	if req.Category != nil {
		r.Category = *req.Category
	}
	if req.GuestType != nil {
		r.GuestType = *req.GuestType
	}
	if req.BedType != nil {
		r.BedType = *req.BedType
	}
	if req.View != nil {
		r.View = trim(req.View)
	}
	if req.Description != nil {
		r.Description = strings.TrimSpace(*req.Description)
	}
	if req.MaxAdults != nil {
		r.MaxAdults = *req.MaxAdults
	}
	if req.MaxChildren != nil {
		r.MaxChildren = *req.MaxChildren
	}
	if req.SizeSqft != nil {
		r.SizeSqft = req.SizeSqft
	}
	if req.PricePerNight != nil {
		r.PricePerNight = *req.PricePerNight
	}
	if req.WeekendPrice != nil {
		r.WeekendPrice = req.WeekendPrice
	}
	if req.ClearWeekendPrice {
		r.WeekendPrice = nil
	}
	if req.TotalRooms != nil {
		r.TotalRooms = *req.TotalRooms
	}
	if req.BreakfastIncluded != nil {
		r.BreakfastIncluded = *req.BreakfastIncluded
	}
	if req.Refundable != nil {
		r.Refundable = *req.Refundable
	}
	if req.Services != nil {
		r.Services = pq.StringArray(cleanList(req.Services, domain.RoomServices))
	}
	if req.IsActive != nil {
		r.IsActive = *req.IsActive
	}
	if req.Position != nil {
		r.Position = *req.Position
	}
}

func validRoom(r *domain.RoomType) error {
	if len(r.Name) < 2 {
		return validation.Field("name", "required", "room name is required")
	}
	if r.PricePerNight < 100 {
		return validation.Field("price_per_night", "gte", "minimum price is ৳100 per night")
	}
	return nil
}

func (s *Service) room(ctx context.Context, hotelID, roomID uuid.UUID) (*dto.RoomResponse, error) {
	r, err := s.repo.GetRoom(ctx, hotelID, roomID)
	if err != nil {
		return nil, web.As(err, web.ErrNotFound, domain.ErrRoomNotFound)
	}
	out := toRoom(r)
	return &out, nil
}

func (s *Service) MyRoom(ctx context.Context, ownerID, roomID uuid.UUID) (*dto.RoomResponse, error) {
	h, err := s.mine(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	return s.room(ctx, h.ID, roomID)
}

func (s *Service) UpdateRoom(ctx context.Context, ownerID, roomID uuid.UUID, req dto.RoomRequest) (*dto.RoomResponse, error) {
	h, err := s.mine(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	r, err := s.repo.GetRoom(ctx, h.ID, roomID)
	if err != nil {
		return nil, web.As(err, web.ErrNotFound, domain.ErrRoomNotFound)
	}
	applyRoom(r, req)
	if err := validRoom(r); err != nil {
		return nil, err
	}
	f := map[string]any{"name": r.Name, "category": r.Category, "guest_type": r.GuestType, "bed_type": r.BedType,
		"view": r.View, "description": r.Description, "max_adults": r.MaxAdults, "max_children": r.MaxChildren,
		"size_sqft": r.SizeSqft, "price_per_night": r.PricePerNight, "weekend_price": r.WeekendPrice,
		"total_rooms": r.TotalRooms, "breakfast_included": r.BreakfastIncluded, "refundable": r.Refundable,
		"services": r.Services, "is_active": r.IsActive, "position": r.Position}
	if err := s.repo.UpdateRoom(ctx, h.ID, roomID, f); err != nil {
		return nil, web.As(err, web.ErrNotFound, domain.ErrRoomNotFound)
	}
	_ = s.repo.RefreshPriceRange(ctx, h.ID)
	return s.room(ctx, h.ID, roomID)
}

func (s *Service) DeleteRoom(ctx context.Context, ownerID, roomID uuid.UUID) error {
	h, err := s.mine(ctx, ownerID)
	if err != nil {
		return err
	}
	r, err := s.repo.GetRoom(ctx, h.ID, roomID)
	if err != nil {
		return web.As(err, web.ErrNotFound, domain.ErrRoomNotFound)
	}
	if err := s.repo.DeleteRoom(ctx, h.ID, roomID); err != nil {
		if errors.Is(err, web.ErrInUse) {
			return domain.ErrRoomHasBookings
		}
		return web.As(err, web.ErrNotFound, domain.ErrRoomNotFound)
	}
	ids := []string{}
	for _, im := range r.Images {
		if im.PublicID != nil {
			ids = append(ids, *im.PublicID)
		}
	}
	s.deleteFiles(ids, false)
	_ = s.repo.RefreshPriceRange(ctx, h.ID)
	return nil
}

func (s *Service) UploadRoomImages(ctx context.Context, ownerID, roomID uuid.UUID, files []*multipart.FileHeader) (*dto.RoomResponse, error) {
	if s.files == nil {
		return nil, domain.ErrUploadsOff
	}
	if len(files) == 0 {
		return nil, validation.Field("images", "required", "attach at least one photo")
	}
	h, err := s.mine(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	r, err := s.repo.GetRoom(ctx, h.ID, roomID)
	if err != nil {
		return nil, web.As(err, web.ErrNotFound, domain.ErrRoomNotFound)
	}
	if len(r.Images)+len(files) > domain.MaxRoomImages {
		return nil, domain.ErrTooManyImages.WithMessage("a room type can have at most 5 photos")
	}
	imgs := []domain.RoomImage{}
	var uploaded []string
	for _, fh := range files {
		id, url, pid, err := s.uploadPublic(ctx, "hotels/"+h.ID.String()+"/rooms/"+roomID.String(), fh)
		if err != nil {
			s.deleteFiles(uploaded, false)
			return nil, err
		}
		uploaded = append(uploaded, pid)
		imgs = append(imgs, domain.RoomImage{ID: id, URL: url, PublicID: &pid})
	}
	if err := s.repo.AddRoomImages(ctx, roomID, imgs); err != nil {
		s.deleteFiles(uploaded, false)
		return nil, err
	}
	return s.room(ctx, h.ID, roomID)
}

func (s *Service) DeleteRoomImage(ctx context.Context, ownerID, roomID, imageID uuid.UUID) (*dto.RoomResponse, error) {
	h, err := s.mine(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	if _, err := s.repo.GetRoom(ctx, h.ID, roomID); err != nil {
		return nil, web.As(err, web.ErrNotFound, domain.ErrRoomNotFound)
	}
	img, err := s.repo.DeleteRoomImage(ctx, roomID, imageID)
	if err != nil {
		return nil, web.As(err, web.ErrNotFound, domain.ErrImageNotFound)
	}
	if img.PublicID != nil {
		s.deleteFiles([]string{*img.PublicID}, false)
	}
	return s.room(ctx, h.ID, roomID)
}

// ================================================================== dashboard

func (s *Service) Dashboard(ctx context.Context, ownerID uuid.UUID) (*dto.DashboardResponse, error) {
	h, err := s.mine(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	today := s.today()
	st, err := s.repo.HotelStats(ctx, h.ID, today)
	if err != nil {
		return nil, err
	}
	list := func(f domain.BookingFilter) []dto.BookingResponse {
		f.HotelID = h.ID
		res, err := s.repo.ListBookings(ctx, f)
		if err != nil {
			return []dto.BookingResponse{}
		}
		return listing.Map(res, func(b *domain.Booking) dto.BookingResponse { return s.toBooking(b, shared.RoleHotel) }).Items
	}
	requests := list(domain.BookingFilter{Status: domain.BookingRequested, Params: listing.Params{Limit: 10, Sort: "oldest"}})
	arrivals := list(domain.BookingFilter{Statuses: []string{domain.BookingConfirmed}, From: &today, To: &today,
		Params: listing.Params{Limit: 20, Sort: "check_in"}})
	upcoming := list(domain.BookingFilter{Upcoming: true, Params: listing.Params{Limit: 8, Sort: "check_in"}})
	recent := list(domain.BookingFilter{Params: listing.Params{Limit: 8, Sort: "newest"}})
	revs, _ := s.repo.ListReviews(ctx, domain.ReviewFilter{HotelID: h.ID, Params: listing.Params{Limit: 4}})
	now := time.Now().UTC()
	reviews := listing.Map(revs, func(r *domain.Review) dto.ReviewResponse { return toReview(r, now) }).Items

	return &dto.DashboardResponse{Hotel: toCard(h), Status: h.Status, StatusReason: h.StatusReason,
		Stats: toStats(st, daysIn(today)), TodayArrivals: arrivals, Upcoming: upcoming, Recent: recent,
		Requests: requests, LatestReviews: reviews, Missing: Missing(h), PayoutAccount: h.PayoutMethod != nil}, nil
}

// ================================================================== hotel bookings

func (s *Service) HotelBookings(ctx context.Context, ownerID uuid.UUID, q dto.BookingQuery) (response.Page[dto.BookingResponse], error) {
	h, err := s.mine(ctx, ownerID)
	if err != nil {
		return response.Page[dto.BookingResponse]{}, err
	}
	f := bookingFilter(q)
	f.HotelID = h.ID
	// Unpaid holds that expired are noise for the hotel; they never became bookings.
	if f.Status == "" && len(f.Statuses) == 0 {
		f.Statuses = []string{domain.BookingRequested, domain.BookingRejected, domain.BookingPendingPayment, domain.BookingConfirmed, domain.BookingCheckedIn,
			domain.BookingCompleted, domain.BookingCancelled, domain.BookingNoShow}
	}
	res, err := s.repo.ListBookings(ctx, f)
	if err != nil {
		return response.Page[dto.BookingResponse]{}, err
	}
	return listing.Map(res, func(b *domain.Booking) dto.BookingResponse { return s.toBooking(b, shared.RoleHotel) }), nil
}

func bookingFilter(q dto.BookingQuery) domain.BookingFilter {
	f := domain.BookingFilter{Status: q.Status, PaymentStatus: q.PaymentStatus, Upcoming: q.Upcoming, Params: q.Params}
	if t, ok := parseDate(q.From); ok {
		f.From = &t
	}
	if t, ok := parseDate(q.To); ok {
		f.To = &t
	}
	if id, err := uuid.Parse(q.HotelID); err == nil {
		f.HotelID = id
	}
	return f
}

func (s *Service) HotelBooking(ctx context.Context, ownerID, bookingID uuid.UUID) (*dto.BookingResponse, error) {
	b, err := s.repo.GetBooking(ctx, bookingID)
	if err != nil || b.OwnerID != ownerID {
		return nil, domain.ErrBookingNotFound
	}
	r := s.toBooking(b, shared.RoleHotel)
	return &r, nil
}

// HotelAction: check_in | check_out | no_show (hotel staff at the front desk).
func (s *Service) HotelAction(ctx context.Context, ownerID, bookingID uuid.UUID, action string) (*dto.BookingResponse, error) {
	var to string
	switch action {
	case "check-in":
		to = domain.BookingCheckedIn
	case "check-out":
		to = domain.BookingCompleted
	case "no-show":
		to = domain.BookingNoShow
	default:
		return nil, domain.ErrBookingStatus
	}
	today := s.today()
	var b *domain.Booking
	err := s.repo.Tx(ctx, func(r domain.Repository) error {
		var err error
		b, err = r.LockBooking(ctx, bookingID)
		if err != nil || b.OwnerID != ownerID {
			return domain.ErrBookingNotFound
		}
		if b.PaymentStatus != domain.PayPaid || !domain.CanTransition(b.Status, to) {
			return domain.ErrBookingStatus
		}
		if (to == domain.BookingCheckedIn || to == domain.BookingNoShow) && today.Before(b.CheckIn) {
			return domain.ErrTooEarly
		}
		if to == domain.BookingCompleted && b.Status != domain.BookingCheckedIn {
			return domain.ErrBookingStatus
		}
		now := time.Now().UTC()
		f := map[string]any{"status": to}
		switch to {
		case domain.BookingCheckedIn:
			f["checked_in_at"] = now
		case domain.BookingCompleted:
			f["completed_at"] = now
		case domain.BookingNoShow:
			f["status_reason"] = "guest did not arrive"
		}
		return r.UpdateBooking(ctx, b.ID, f)
	})
	if err != nil {
		return nil, err
	}
	nb, err := s.repo.GetBooking(ctx, bookingID)
	if err != nil {
		return nil, err
	}
	s.bookingEvent(ctx, nb)
	switch to {
	case domain.BookingCheckedIn:
		s.notify.Notify(ctx, []uuid.UUID{nb.UserID}, shared.Notification{Type: "hotel_booking.checked_in",
			Title: "Welcome to " + nb.Hotel.Name, Body: "You are checked in. Enjoy your stay!", Link: touristLink(nb.ID)})
	case domain.BookingCompleted:
		s.notify.Notify(ctx, []uuid.UUID{nb.UserID}, shared.Notification{Type: "hotel_booking.completed",
			Title: "How was your stay?", Body: "Rate " + nb.Hotel.Name + " and help other travellers.", Link: touristLink(nb.ID)})
	}
	r := s.toBooking(nb, shared.RoleHotel)
	return &r, nil
}

// bookingEvent pushes a live update to the tourist, the hotel and admin dashboards.
func (s *Service) bookingEvent(ctx context.Context, b *domain.Booking) {
	s.notify.Push(ctx, []string{realtime.UserRoom(b.UserID), realtime.UserRoom(b.OwnerID), realtime.RoleRoom(shared.RoleAdmin)},
		"hotel_booking:updated", map[string]any{"booking_id": b.ID.String(), "code": b.Code, "status": b.Status,
			"payment_status": b.PaymentStatus})
}

func touristLink(id uuid.UUID) string { return "/account/hotel-bookings/" + id.String() }
func hotelLink(id uuid.UUID) string   { return "/hotel-panel/bookings/" + id.String() }

// ================================================================== payouts & reviews (hotel side)

func (s *Service) MyPayouts(ctx context.Context, ownerID uuid.UUID, q dto.PayoutQuery) (response.Page[dto.PayoutResponse], error) {
	h, err := s.mine(ctx, ownerID)
	if err != nil {
		return response.Page[dto.PayoutResponse]{}, err
	}
	res, err := s.repo.ListPayouts(ctx, domain.PayoutFilter{HotelID: h.ID, Params: q.Params})
	if err != nil {
		return response.Page[dto.PayoutResponse]{}, err
	}
	return listing.Map(res, s.toPayout), nil
}

func (s *Service) MySettlement(ctx context.Context, ownerID uuid.UUID) (*dto.SettlementResponse, error) {
	h, err := s.mine(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	return s.settlement(ctx, h, shared.RoleHotel)
}

func (s *Service) MyReviews(ctx context.Context, ownerID uuid.UUID, q dto.ReviewQuery) (*dto.ReviewList, error) {
	h, err := s.mine(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	return s.reviews(ctx, h.ID, q, true)
}

func (s *Service) ReplyReview(ctx context.Context, ownerID, reviewID uuid.UUID, reply string) (*dto.ReviewResponse, error) {
	h, err := s.mine(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	rv, err := s.repo.GetReview(ctx, reviewID)
	if err != nil || rv.HotelID != h.ID {
		return nil, domain.ErrReviewNotFound
	}
	if rv.HotelReply != nil {
		return nil, domain.ErrAlreadyReplied
	}
	now := time.Now().UTC()
	if err := s.repo.UpdateReview(ctx, rv.ID, map[string]any{"hotel_reply": strings.TrimSpace(reply), "replied_at": now}); err != nil {
		return nil, err
	}
	s.notify.Notify(ctx, []uuid.UUID{rv.UserID}, shared.Notification{Type: "hotel_review.replied",
		Title: h.Name + " replied to your review", Body: truncate(reply, 140), Link: "/hotels/" + h.Slug})
	rv, _ = s.repo.GetReview(ctx, reviewID)
	out := toReview(rv, now)
	return &out, nil
}

// SetCover uploads a new banner / cover photo: it is added to the gallery and moved to the front.
func (s *Service) SetCover(ctx context.Context, ownerID uuid.UUID, fh *multipart.FileHeader) (*dto.MyHotelResponse, error) {
	if s.files == nil {
		return nil, domain.ErrUploadsOff
	}
	h, err := s.mine(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	if h.Status == domain.HotelSuspended {
		return nil, domain.ErrHotelSuspended
	}
	if len(h.Images) >= domain.MaxHotelImages {
		return nil, domain.ErrTooManyImages.WithMessage("a hotel can have at most 20 photos — delete one first")
	}
	id, url, pid, err := s.uploadPublic(ctx, "hotels/"+h.ID.String(), fh)
	if err != nil {
		return nil, err
	}
	caption := "Cover photo"
	if err := s.repo.AddImages(ctx, h.ID, []domain.Image{{ID: id, URL: url, PublicID: &pid, Caption: &caption}}); err != nil {
		s.deleteFiles([]string{pid}, false)
		return nil, err
	}
	if err := s.repo.MakeCover(ctx, h.ID, id); err != nil {
		return nil, err
	}
	return s.MyHotel(ctx, ownerID)
}
