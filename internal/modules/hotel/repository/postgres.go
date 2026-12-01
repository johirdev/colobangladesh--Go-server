// Package repository implements the hotel repository with PostgreSQL (GORM).
// Every query is parameterised; ORDER BY clauses come only from the fixed listing specs.
package repository

import (
	"context"
	"errors"
	"time"

	"cholobangladesh-server/internal/modules/hotel/domain"
	"cholobangladesh-server/internal/shared/web"
	"cholobangladesh-server/pkg/listing"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type postgres struct{ db *gorm.DB }

func NewPostgres(db *gorm.DB) domain.Repository { return &postgres{db: db} }

func (r *postgres) q(ctx context.Context) *gorm.DB { return r.db.WithContext(ctx) }

func (r *postgres) Tx(ctx context.Context, fn func(domain.Repository) error) error {
	return r.q(ctx).Transaction(func(tx *gorm.DB) error { return fn(&postgres{db: tx}) })
}

func take[T any](q *gorm.DB) (*T, error) {
	var v T
	err := q.Take(&v).Error
	if err != nil {
		return nil, web.MapDBErr(err)
	}
	return &v, nil
}

// holding is the SQL condition for a booking that takes rooms out of the inventory.
const holding = `(b.status IN ('confirmed', 'checked_in') OR (b.status IN ('requested', 'pending_payment') AND b.hold_expires_at > now()))`

// ================================================================== hotels

func full(q *gorm.DB) *gorm.DB {
	unscoped := func(db *gorm.DB) *gorm.DB { return db.Unscoped() }
	return q.Preload("Images", func(db *gorm.DB) *gorm.DB { return db.Order("position, created_at") }).
		Preload("Rooms", func(db *gorm.DB) *gorm.DB { return db.Order("position, price_per_night, created_at") }).
		Preload("Rooms.Images", func(db *gorm.DB) *gorm.DB { return db.Order("position, created_at") }).
		Preload("Spots", func(db *gorm.DB) *gorm.DB { return db.Order("position") }).
		Preload("Spots.Spot", unscoped).
		Preload("Division").Preload("District").Preload("Owner").Preload("Owner.Profile")
}

func (r *postgres) CreateHotel(ctx context.Context, h *domain.Hotel) error {
	return web.MapDBErr(r.q(ctx).Omit(clause.Associations).Create(h).Error)
}

func (r *postgres) HotelByOwner(ctx context.Context, ownerID uuid.UUID) (*domain.Hotel, error) {
	return take[domain.Hotel](full(r.q(ctx)).Where("owner_id = ?", ownerID))
}

func (r *postgres) GetHotel(ctx context.Context, id uuid.UUID) (*domain.Hotel, error) {
	return take[domain.Hotel](full(r.q(ctx)).Where("id = ?", id))
}

func (r *postgres) HotelBySlug(ctx context.Context, slug string) (*domain.Hotel, error) {
	return take[domain.Hotel](full(r.q(ctx)).Where("slug = ?", slug))
}

func (r *postgres) LockHotel(ctx context.Context, id uuid.UUID) (*domain.Hotel, error) {
	return take[domain.Hotel](r.q(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id))
}

func (r *postgres) UpdateHotel(ctx context.Context, id uuid.UUID, fields map[string]any) error {
	fields["updated_at"] = time.Now().UTC()
	res := r.q(ctx).Model(&domain.Hotel{}).Where("id = ?", id).Updates(fields)
	if res.Error != nil {
		return web.MapDBErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return web.ErrNotFound
	}
	return nil
}

func (r *postgres) SlugTaken(ctx context.Context, slug string, except uuid.UUID) (bool, error) {
	var n int64
	err := r.q(ctx).Model(&domain.Hotel{}).Where("slug = ? AND id <> ?", slug, except).Count(&n).Error
	return n > 0, err
}

// HotelSpec: ?sort= values and what ?q= searches (name, address, district, nearby spot).
var HotelSpec = listing.Spec{
	Sorts: map[string]string{
		"recommended": "hotels.is_featured DESC, hotels.rating_avg DESC, hotels.booking_count DESC",
		"price_low":   "hotels.min_price ASC NULLS LAST",
		"price_high":  "hotels.min_price DESC NULLS LAST",
		"rating":      "hotels.rating_avg DESC, hotels.rating_count DESC",
		"stars":       "hotels.star_rating DESC, hotels.rating_avg DESC",
		"popular":     "hotels.booking_count DESC",
		"newest":      "hotels.created_at DESC",
		"oldest":      "hotels.created_at ASC",
		"submitted":   "hotels.submitted_at ASC NULLS LAST",
		"name":        "hotels.name ASC",
	},
	DefaultSort: "recommended",
	Tiebreak:    "hotels.id",
	Search: []string{
		"hotels.name", "hotels.address",
		"EXISTS (SELECT 1 FROM districts sd WHERE sd.id = hotels.district_id AND sd.name ILIKE ?)",
		"EXISTS (SELECT 1 FROM hotel_spots shs JOIN tourist_spots sts ON sts.id = shs.spot_id WHERE shs.hotel_id = hotels.id AND sts.title ILIKE ?)",
	},
	MaxLimit: 60,
}

const roomExists = `EXISTS (SELECT 1 FROM hotel_room_types rt WHERE rt.hotel_id = hotels.id AND rt.deleted_at IS NULL AND rt.is_active`

func (r *postgres) ListHotels(ctx context.Context, f domain.HotelFilter) (listing.Result[domain.Hotel], error) {
	q := listing.Filter(r.q(ctx).Model(&domain.Hotel{})).
		Eq("hotels.status", f.Status).
		Eq("hotels.division_id", f.DivisionID).
		Eq("hotels.district_id", f.DistrictID).
		Eq("hotels.property_type", f.PropertyType).
		Eq("hotels.star_rating", f.StarRating).
		Gte("hotels.star_rating", f.MinStars).
		Eq("hotels.is_featured", f.Featured).
		Where("EXISTS (SELECT 1 FROM hotel_spots hs WHERE hs.hotel_id = hotels.id AND hs.spot_id = ?)", f.SpotID).
		Where(roomExists+" AND rt.guest_type IN (?, 'any'))", f.GuestType).
		Where(roomExists+" AND rt.category = ?)", f.Category).
		If(len(f.Amenities) > 0, "hotels.amenities @> ?::text[]", pq.StringArray(f.Amenities)).
		If(f.OwnerQ != "", "EXISTS (SELECT 1 FROM users ou WHERE ou.id = hotels.owner_id AND (ou.email ILIKE ? OR ou.username ILIKE ?))",
			listing.Like(f.OwnerQ), listing.Like(f.OwnerQ))
	if f.MinPrice > 0 || f.MaxPrice > 0 {
		lo, hi := f.MinPrice, f.MaxPrice
		if hi <= 0 {
			hi = 100_000_000
		}
		q = q.Always(roomExists+" AND rt.price_per_night BETWEEN ? AND ?)", lo, hi)
	}
	if f.Guests > 0 {
		q = q.Always(roomExists+" AND (rt.max_adults + rt.max_children) * rt.total_rooms >= ?)", f.Guests)
	}
	if f.CheckIn != nil && f.CheckOut != nil {
		rooms := max(f.Rooms, 1)
		q = q.Always(roomExists+` AND rt.total_rooms - COALESCE((
			SELECT MAX(x.used) FROM (
				SELECT SUM(b.rooms) AS used FROM generate_series(?::date, ?::date - 1, interval '1 day') AS d(day)
				JOIN hotel_bookings b ON b.room_type_id = rt.id AND b.check_in <= d.day AND b.check_out > d.day AND `+holding+`
				GROUP BY d.day) x), 0) >= ?)`, f.CheckIn.Format(time.DateOnly), f.CheckOut.Format(time.DateOnly), rooms)
	}
	return listing.Find[domain.Hotel](q, f.Params, HotelSpec, func(db *gorm.DB) *gorm.DB {
		return db.Preload("Division").Preload("District").
			Preload("Spots", func(db *gorm.DB) *gorm.DB { return db.Order("position") }).
			Preload("Spots.Spot").Preload("Owner").Preload("Owner.Profile").
			Preload("Images", func(db *gorm.DB) *gorm.DB { return db.Order("position, created_at") })
	})
}

func (r *postgres) SetSpots(ctx context.Context, hotelID uuid.UUID, spots []domain.HotelSpot) error {
	return r.q(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("hotel_id = ?", hotelID).Delete(&domain.HotelSpot{}).Error; err != nil {
			return err
		}
		if len(spots) == 0 {
			return nil
		}
		return tx.Omit(clause.Associations).Create(&spots).Error
	})
}

func (r *postgres) SpotsByIDs(ctx context.Context, ids []uuid.UUID) ([]domain.SpotRef, error) {
	var out []domain.SpotRef
	if len(ids) == 0 {
		return out, nil
	}
	err := r.q(ctx).Where("id IN ? AND status = 'published'", ids).Find(&out).Error
	return out, err
}

func (r *postgres) SpotByIDOrSlug(ctx context.Context, v string) (*domain.SpotRef, error) {
	q := r.q(ctx).Where("status = 'published'")
	if id, err := uuid.Parse(v); err == nil {
		q = q.Where("id = ?", id)
	} else {
		q = q.Where("slug = ?", v)
	}
	return take[domain.SpotRef](q)
}

func (r *postgres) RefreshPriceRange(ctx context.Context, hotelID uuid.UUID) error {
	return r.q(ctx).Exec(`UPDATE hotels SET
			min_price = (SELECT MIN(LEAST(price_per_night, COALESCE(weekend_price, price_per_night))) FROM hotel_room_types
				WHERE hotel_id = hotels.id AND deleted_at IS NULL AND is_active),
			max_price = (SELECT MAX(GREATEST(price_per_night, COALESCE(weekend_price, price_per_night))) FROM hotel_room_types
				WHERE hotel_id = hotels.id AND deleted_at IS NULL AND is_active),
			updated_at = now()
		WHERE id = ?`, hotelID).Error
}

func (r *postgres) CountHotels(ctx context.Context) (map[string]int64, error) {
	var rows []struct {
		Status string
		N      int64
	}
	err := r.q(ctx).Model(&domain.Hotel{}).Select("status, count(*) AS n").Group("status").Scan(&rows).Error
	out := map[string]int64{}
	for _, x := range rows {
		out[x.Status] = x.N
	}
	return out, err
}

func (r *postgres) PriceBounds(ctx context.Context) (int, int, error) {
	var row struct{ Lo, Hi int }
	err := r.q(ctx).Raw(`SELECT COALESCE(MIN(min_price), 0) AS lo, COALESCE(MAX(max_price), 0) AS hi
		FROM hotels WHERE status = 'approved' AND deleted_at IS NULL`).Scan(&row).Error
	return row.Lo, row.Hi, err
}

func (r *postgres) DistrictInfo(ctx context.Context, id int) (int, bool, error) {
	var row struct{ DivisionID int }
	err := r.q(ctx).Raw(`SELECT division_id FROM districts WHERE id = ?`, id).Scan(&row).Error
	return row.DivisionID, row.DivisionID > 0, err
}

func (r *postgres) OwnerContact(ctx context.Context, ownerID uuid.UUID) (*domain.LoginRef, *domain.PersonRef, error) {
	return r.PayerContact(ctx, ownerID)
}

// ================================================================== images

func (r *postgres) AddImages(ctx context.Context, hotelID uuid.UUID, imgs []domain.Image) error {
	return r.q(ctx).Transaction(func(tx *gorm.DB) error {
		var next int
		if err := tx.Raw(`SELECT COALESCE(MAX(position) + 1, 0) FROM hotel_images WHERE hotel_id = ?`, hotelID).Scan(&next).Error; err != nil {
			return err
		}
		for i := range imgs {
			imgs[i].HotelID, imgs[i].Position, imgs[i].CreatedAt = hotelID, next+i, time.Now().UTC()
		}
		if err := tx.Create(&imgs).Error; err != nil {
			return err
		}
		return syncCover(tx, hotelID)
	})
}

func (r *postgres) DeleteImage(ctx context.Context, hotelID, imageID uuid.UUID) (*domain.Image, error) {
	var img domain.Image
	err := r.q(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("id = ? AND hotel_id = ?", imageID, hotelID).Take(&img).Error; err != nil {
			return web.MapDBErr(err)
		}
		if err := tx.Delete(&img).Error; err != nil {
			return err
		}
		return syncCover(tx, hotelID)
	})
	return &img, err
}

func (r *postgres) MakeCover(ctx context.Context, hotelID, imageID uuid.UUID) error {
	return r.q(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Exec(`UPDATE hotel_images SET position = -1 WHERE id = ? AND hotel_id = ?`, imageID, hotelID)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return web.ErrNotFound
		}
		if err := tx.Exec(`UPDATE hotel_images i SET position = o.rn - 1 FROM (
				SELECT id, ROW_NUMBER() OVER (ORDER BY position, created_at) AS rn FROM hotel_images WHERE hotel_id = ?
			) o WHERE i.id = o.id`, hotelID).Error; err != nil {
			return err
		}
		return syncCover(tx, hotelID)
	})
}

func (r *postgres) SyncCover(ctx context.Context, hotelID uuid.UUID) error {
	return syncCover(r.q(ctx), hotelID)
}

func syncCover(tx *gorm.DB, hotelID uuid.UUID) error {
	return tx.Exec(`UPDATE hotels SET cover_image_url = (SELECT url FROM hotel_images WHERE hotel_id = hotels.id
		ORDER BY position, created_at LIMIT 1), updated_at = now() WHERE id = ?`, hotelID).Error
}

// ================================================================== rooms

func (r *postgres) CreateRoom(ctx context.Context, rt *domain.RoomType) error {
	return web.MapDBErr(r.q(ctx).Omit(clause.Associations).Create(rt).Error)
}

func (r *postgres) GetRoom(ctx context.Context, hotelID, roomID uuid.UUID) (*domain.RoomType, error) {
	return take[domain.RoomType](r.q(ctx).Preload("Images", func(db *gorm.DB) *gorm.DB { return db.Order("position, created_at") }).
		Where("id = ? AND hotel_id = ?", roomID, hotelID))
}

func (r *postgres) LockRoom(ctx context.Context, roomID uuid.UUID) (*domain.RoomType, error) {
	return take[domain.RoomType](r.q(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", roomID))
}

func (r *postgres) UpdateRoom(ctx context.Context, hotelID, roomID uuid.UUID, fields map[string]any) error {
	fields["updated_at"] = time.Now().UTC()
	res := r.q(ctx).Model(&domain.RoomType{}).Where("id = ? AND hotel_id = ?", roomID, hotelID).Updates(fields)
	if res.Error != nil {
		return web.MapDBErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return web.ErrNotFound
	}
	return nil
}

func (r *postgres) DeleteRoom(ctx context.Context, hotelID, roomID uuid.UUID) error {
	var n int64
	if err := r.q(ctx).Table("hotel_bookings").Where("room_type_id = ? AND check_out >= CURRENT_DATE AND status IN ('requested', 'pending_payment', 'confirmed', 'checked_in')", roomID).
		Count(&n).Error; err != nil {
		return err
	}
	if n > 0 {
		return web.ErrInUse
	}
	res := r.q(ctx).Where("id = ? AND hotel_id = ?", roomID, hotelID).Delete(&domain.RoomType{})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return web.ErrNotFound
	}
	return nil
}

func (r *postgres) CountRooms(ctx context.Context, hotelID uuid.UUID) (int64, error) {
	var n int64
	err := r.q(ctx).Model(&domain.RoomType{}).Where("hotel_id = ?", hotelID).Count(&n).Error
	return n, err
}

func (r *postgres) AddRoomImages(ctx context.Context, roomID uuid.UUID, imgs []domain.RoomImage) error {
	return r.q(ctx).Transaction(func(tx *gorm.DB) error {
		var next int
		if err := tx.Raw(`SELECT COALESCE(MAX(position) + 1, 0) FROM hotel_room_images WHERE room_type_id = ?`, roomID).Scan(&next).Error; err != nil {
			return err
		}
		for i := range imgs {
			imgs[i].RoomTypeID, imgs[i].Position, imgs[i].CreatedAt = roomID, next+i, time.Now().UTC()
		}
		return tx.Create(&imgs).Error
	})
}

func (r *postgres) DeleteRoomImage(ctx context.Context, roomID, imageID uuid.UUID) (*domain.RoomImage, error) {
	var img domain.RoomImage
	if err := r.q(ctx).Where("id = ? AND room_type_id = ?", imageID, roomID).Take(&img).Error; err != nil {
		return nil, web.MapDBErr(err)
	}
	return &img, r.q(ctx).Delete(&img).Error
}

func (r *postgres) RoomUsage(ctx context.Context, roomIDs []uuid.UUID, from, to time.Time, except uuid.UUID) ([]domain.RoomUse, error) {
	var out []domain.RoomUse
	if len(roomIDs) == 0 {
		return out, nil
	}
	err := r.q(ctx).Raw(`SELECT b.room_type_id, d.day::date AS date, SUM(b.rooms) AS rooms
		FROM generate_series(?::date, ?::date - 1, interval '1 day') AS d(day)
		JOIN hotel_bookings b ON b.check_in <= d.day AND b.check_out > d.day
		WHERE b.room_type_id IN ? AND b.id <> ? AND `+holding+`
		GROUP BY b.room_type_id, d.day`, from.Format(time.DateOnly), to.Format(time.DateOnly), roomIDs, except).
		Scan(&out).Error
	return out, err
}

// ================================================================== bookings

const bookingCols = "hotel_bookings.*, EXISTS (SELECT 1 FROM hotel_reviews rv WHERE rv.booking_id = hotel_bookings.id) AS has_review"

func bookingRefs(q *gorm.DB) *gorm.DB {
	unscoped := func(db *gorm.DB) *gorm.DB { return db.Unscoped() }
	return q.Preload("Hotel", unscoped).Preload("Hotel.District").
		Preload("Room", unscoped).Preload("Room.Images", func(db *gorm.DB) *gorm.DB { return db.Order("position") }).
		Preload("User").Preload("UserLogin").Preload("Verifier")
}

func (r *postgres) CreateBooking(ctx context.Context, b *domain.Booking) error {
	return web.MapDBErr(r.q(ctx).Omit(clause.Associations).Create(b).Error)
}

func (r *postgres) GetBooking(ctx context.Context, id uuid.UUID) (*domain.Booking, error) {
	return take[domain.Booking](bookingRefs(r.q(ctx).Model(&domain.Booking{}).Select(bookingCols)).Where("hotel_bookings.id = ?", id))
}

func (r *postgres) LockBooking(ctx context.Context, id uuid.UUID) (*domain.Booking, error) {
	return take[domain.Booking](r.q(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id))
}

func (r *postgres) UpdateBooking(ctx context.Context, id uuid.UUID, fields map[string]any) error {
	fields["updated_at"] = time.Now().UTC()
	return r.q(ctx).Model(&domain.Booking{}).Where("id = ?", id).Updates(fields).Error
}

var BookingSpec = listing.Spec{
	Sorts: map[string]string{
		"newest":        "hotel_bookings.created_at DESC",
		"oldest":        "hotel_bookings.created_at ASC",
		"check_in":      "hotel_bookings.check_in ASC, hotel_bookings.created_at ASC",
		"check_in_desc": "hotel_bookings.check_in DESC",
		"amount_high":   "hotel_bookings.total_amount DESC",
		"amount_low":    "hotel_bookings.total_amount ASC",
	},
	DefaultSort: "newest",
	Tiebreak:    "hotel_bookings.id",
	Search: []string{
		"hotel_bookings.code", "hotel_bookings.guest_name", "hotel_bookings.guest_phone", "hotel_bookings.room_name",
		"EXISTS (SELECT 1 FROM hotels sh WHERE sh.id = hotel_bookings.hotel_id AND sh.name ILIKE ?)",
	},
}

func (r *postgres) ListBookings(ctx context.Context, f domain.BookingFilter) (listing.Result[domain.Booking], error) {
	q := listing.Filter(r.q(ctx).Model(&domain.Booking{})).
		Eq("hotel_bookings.hotel_id", f.HotelID).
		Eq("hotel_bookings.user_id", f.UserID).
		Eq("hotel_bookings.status", f.Status).
		In("hotel_bookings.status", f.Statuses).
		Eq("hotel_bookings.payment_status", f.PaymentStatus).
		Gte("hotel_bookings.check_out", f.From).
		Lte("hotel_bookings.check_in", f.To).
		If(f.Upcoming, "hotel_bookings.check_out >= CURRENT_DATE AND hotel_bookings.status IN ('confirmed', 'checked_in')")
	return listing.Find[domain.Booking](q, f.Params, BookingSpec, func(db *gorm.DB) *gorm.DB {
		return bookingRefs(db.Select(bookingCols))
	})
}

func (r *postgres) ExpireHolds(ctx context.Context, now time.Time) (int64, error) {
	res := r.q(ctx).Exec(`UPDATE hotel_bookings SET status = 'expired', hold_expires_at = NULL, updated_at = now(),
		status_reason = CASE status WHEN 'requested' THEN 'the hotel did not answer the request in time'
			ELSE 'payment was not completed in time' END
		WHERE status IN ('requested', 'pending_payment') AND payment_status = 'unpaid' AND hold_expires_at < ?`, now)
	return res.RowsAffected, res.Error
}

func (r *postgres) DueCompletions(ctx context.Context, today time.Time) ([]domain.Booking, error) {
	var out []domain.Booking
	err := r.q(ctx).Where("status IN ('confirmed', 'checked_in') AND payment_status = 'paid' AND check_out <= ?", today.Format(time.DateOnly)).
		Limit(500).Find(&out).Error
	return out, err
}

func (r *postgres) EligibleForPayout(ctx context.Context, hotelID uuid.UUID) ([]domain.Booking, error) {
	var out []domain.Booking
	err := bookingRefs(r.q(ctx).Model(&domain.Booking{}).Select(bookingCols)).
		Where("hotel_bookings.hotel_id = ? AND hotel_bookings.payment_status = 'paid' AND hotel_bookings.payout_id IS NULL AND hotel_bookings.status IN ('checked_in', 'completed', 'no_show')", hotelID).
		Order("hotel_bookings.check_in").Find(&out).Error
	return out, err
}

func (r *postgres) IncBookingCount(ctx context.Context, hotelID uuid.UUID) error {
	return r.q(ctx).Exec(`UPDATE hotels SET booking_count = booking_count + 1 WHERE id = ?`, hotelID).Error
}

func (r *postgres) PayerContact(ctx context.Context, userID uuid.UUID) (*domain.LoginRef, *domain.PersonRef, error) {
	login, err := take[domain.LoginRef](r.q(ctx).Where("id = ?", userID))
	if err != nil {
		return nil, nil, err
	}
	person, err := take[domain.PersonRef](r.q(ctx).Where("user_id = ?", userID))
	if errors.Is(err, web.ErrNotFound) {
		person, err = &domain.PersonRef{UserID: userID}, nil
	}
	return login, person, err
}

// HotelStats powers the hotel dashboard. All money is from paid, non-refunded bookings.
func (r *postgres) HotelStats(ctx context.Context, hotelID uuid.UUID, today time.Time) (*domain.HotelStats, error) {
	s := &domain.HotelStats{}
	d := today.Format(time.DateOnly)
	err := r.q(ctx).Raw(`SELECT
			count(*) AS total_bookings,
			count(*) FILTER (WHERE status IN ('confirmed', 'checked_in')) AS active_bookings,
			count(*) FILTER (WHERE status = 'confirmed' AND check_in BETWEEN ?::date AND ?::date + 7) AS upcoming_check_ins,
			count(*) FILTER (WHERE status = 'confirmed' AND check_in = ?::date) AS today_check_ins,
			count(*) FILTER (WHERE status IN ('confirmed', 'checked_in') AND check_out = ?::date) AS today_check_outs,
			count(*) FILTER (WHERE status = 'checked_in') AS in_house,
			count(*) FILTER (WHERE status = 'requested' AND hold_expires_at > now()) AS pending_requests,
			count(*) FILTER (WHERE status = 'pending_payment' AND hold_expires_at > now()) AS pending_payment,
			count(*) FILTER (WHERE status = 'cancelled') AS cancelled,
			COALESCE(SUM(total_amount) FILTER (WHERE payment_status = 'paid'), 0) AS gross_revenue,
			COALESCE(SUM(commission_amount) FILTER (WHERE payment_status = 'paid'), 0) AS commission,
			COALESCE(SUM(hotel_amount) FILTER (WHERE payment_status = 'paid'), 0) AS hotel_earnings,
			COALESCE(SUM(hotel_amount) FILTER (WHERE payment_status = 'paid' AND payout_id IS NOT NULL), 0) AS paid_out,
			COALESCE(SUM(hotel_amount) FILTER (WHERE payment_status = 'paid' AND payout_id IS NULL AND status IN ('checked_in', 'completed', 'no_show')), 0) AS pending_payout,
			COALESCE(SUM(hotel_amount) FILTER (WHERE payment_status = 'paid' AND status = 'confirmed'), 0) AS upcoming_earnings,
			COALESCE(SUM(nights * rooms) FILTER (WHERE payment_status = 'paid'), 0) AS room_nights_booked,
			COALESCE(SUM(nights * rooms) FILTER (WHERE payment_status = 'paid' AND date_trunc('month', check_in) = date_trunc('month', ?::date)), 0) AS room_nights_month
		FROM hotel_bookings WHERE hotel_id = ?`, d, d, d, d, d, hotelID).Scan(s).Error
	if err != nil {
		return nil, err
	}
	if err := r.q(ctx).Raw(`SELECT COALESCE(SUM(total_rooms), 0) FROM hotel_room_types WHERE hotel_id = ? AND deleted_at IS NULL AND is_active`, hotelID).
		Scan(&s.RoomInventory).Error; err != nil {
		return nil, err
	}
	s.Months, err = r.months(ctx, "hotel_id = ?", hotelID, today)
	return s, err
}

func (r *postgres) months(ctx context.Context, where string, arg any, today time.Time) ([]domain.MonthStat, error) {
	var rows []domain.MonthStat
	sql := `SELECT to_char(m.month, 'YYYY-MM') AS month,
			count(b.id) AS bookings,
			COALESCE(SUM(b.total_amount), 0) AS revenue,
			COALESCE(SUM(b.hotel_amount), 0) AS earnings
		FROM generate_series(date_trunc('month', ?::date) - interval '5 months', date_trunc('month', ?::date), interval '1 month') AS m(month)
		LEFT JOIN hotel_bookings b ON date_trunc('month', b.paid_at AT TIME ZONE 'Asia/Dhaka') = m.month AND b.payment_status = 'paid'`
	args := []any{today.Format(time.DateOnly), today.Format(time.DateOnly)}
	if where != "" {
		sql += " AND b." + where
		args = append(args, arg)
	}
	sql += " GROUP BY m.month ORDER BY m.month"
	err := r.q(ctx).Raw(sql, args...).Scan(&rows).Error
	return rows, err
}

func (r *postgres) PlatformStats(ctx context.Context, today time.Time) (*domain.PlatformStats, error) {
	s := &domain.PlatformStats{}
	var err error
	var byStatus []struct {
		Status string
		N      int64
	}
	if err := r.q(ctx).Model(&domain.Booking{}).Select("status, count(*) AS n").Group("status").Scan(&byStatus).Error; err != nil {
		return nil, err
	}
	d := today.Format(time.DateOnly)
	if err := r.q(ctx).Raw(`SELECT
			COALESCE(SUM(total_amount) FILTER (WHERE payment_status = 'paid'), 0) AS gross_revenue,
			COALESCE(SUM(commission_amount) FILTER (WHERE payment_status = 'paid'), 0) AS commission,
			COALESCE(SUM(hotel_amount) FILTER (WHERE payment_status = 'paid'), 0) AS hotel_earnings,
			COALESCE(SUM(hotel_amount) FILTER (WHERE payment_status = 'paid' AND payout_id IS NOT NULL), 0) AS paid_out,
			COALESCE(SUM(hotel_amount) FILTER (WHERE payment_status = 'paid' AND payout_id IS NULL AND status IN ('checked_in', 'completed', 'no_show')), 0) AS pending_payout,
			count(*) FILTER (WHERE payment_status = 'paid' AND (paid_at AT TIME ZONE 'Asia/Dhaka')::date = ?::date) AS payments_today,
			COALESCE(SUM(total_amount) FILTER (WHERE payment_status = 'paid' AND (paid_at AT TIME ZONE 'Asia/Dhaka')::date = ?::date), 0) AS revenue_today
		FROM hotel_bookings`, d, d).Scan(s).Error; err != nil {
		return nil, err
	}
	// maps are filled after the money scan (Scan into a struct resets it)
	if s.Hotels, err = r.CountHotels(ctx); err != nil {
		return nil, err
	}
	s.Bookings = map[string]int64{}
	for _, x := range byStatus {
		s.Bookings[x.Status] = x.N
	}
	if err := r.q(ctx).Raw(`SELECT COALESCE(SUM(amount), 0) FROM hotel_payments WHERE status = 'duplicate'`).Scan(&s.RefundsDue).Error; err != nil {
		return nil, err
	}
	s.Months, err = r.months(ctx, "", nil, today)
	return s, err
}

// ================================================================== payments

func (r *postgres) CreatePayment(ctx context.Context, p *domain.Payment) error {
	return web.MapDBErr(r.q(ctx).Omit(clause.Associations).Create(p).Error)
}

func paymentRefs(q *gorm.DB) *gorm.DB {
	return q.Preload("Booking").Preload("Hotel", func(db *gorm.DB) *gorm.DB { return db.Unscoped() }).Preload("Payer")
}

func (r *postgres) GetPayment(ctx context.Context, tranID string) (*domain.Payment, error) {
	return take[domain.Payment](paymentRefs(r.q(ctx)).Where("tran_id = ?", tranID))
}

func (r *postgres) LockPayment(ctx context.Context, tranID string) (*domain.Payment, error) {
	return take[domain.Payment](r.q(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Where("tran_id = ?", tranID))
}

func (r *postgres) UpdatePayment(ctx context.Context, id uuid.UUID, fields map[string]any) error {
	fields["updated_at"] = time.Now().UTC()
	return web.MapDBErr(r.q(ctx).Model(&domain.Payment{}).Where("id = ?", id).Updates(fields).Error)
}

var PaymentSpec = listing.Spec{
	Sorts:       map[string]string{"newest": "hotel_payments.created_at DESC", "oldest": "hotel_payments.created_at ASC", "amount_high": "hotel_payments.amount DESC"},
	DefaultSort: "newest",
	Tiebreak:    "hotel_payments.id",
	Search: []string{"hotel_payments.tran_id", "hotel_payments.pg_txn_id",
		"EXISTS (SELECT 1 FROM hotel_bookings sb WHERE sb.id = hotel_payments.booking_id AND sb.code ILIKE ?)"},
}

func (r *postgres) ListPayments(ctx context.Context, f domain.PaymentFilter) (listing.Result[domain.Payment], error) {
	q := listing.Filter(r.q(ctx).Model(&domain.Payment{})).
		Eq("hotel_payments.status", f.Status).
		Eq("hotel_payments.hotel_id", f.HotelID).
		Eq("hotel_payments.booking_id", f.BookingID)
	return listing.Find[domain.Payment](q, f.Params, PaymentSpec, paymentRefs)
}

func (r *postgres) AddEvent(ctx context.Context, e *domain.PaymentEvent) error {
	return r.q(ctx).Create(e).Error
}

func (r *postgres) Events(ctx context.Context, paymentID uuid.UUID) ([]domain.PaymentEvent, error) {
	var out []domain.PaymentEvent
	err := r.q(ctx).Where("payment_id = ?", paymentID).Order("id").Find(&out).Error
	return out, err
}

func (r *postgres) SuccessPayment(ctx context.Context, bookingID uuid.UUID) (*domain.Payment, error) {
	return take[domain.Payment](r.q(ctx).Where("booking_id = ? AND status = 'success'", bookingID))
}

// ================================================================== payouts

func (r *postgres) CreatePayout(ctx context.Context, p *domain.Payout, bookingIDs []uuid.UUID) error {
	if err := r.q(ctx).Omit(clause.Associations).Create(p).Error; err != nil {
		return web.MapDBErr(err)
	}
	res := r.q(ctx).Exec(`UPDATE hotel_bookings SET payout_id = ?, updated_at = now()
		WHERE id IN ? AND hotel_id = ? AND payout_id IS NULL AND payment_status = 'paid'`, p.ID, bookingIDs, p.HotelID)
	if res.Error != nil {
		return res.Error
	}
	if int(res.RowsAffected) != len(bookingIDs) {
		return errors.New("payout: some bookings were settled concurrently")
	}
	return nil
}

var PayoutSpec = listing.Spec{
	Sorts:       map[string]string{"newest": "hotel_payouts.created_at DESC", "oldest": "hotel_payouts.created_at ASC", "amount_high": "hotel_payouts.amount DESC"},
	DefaultSort: "newest",
	Tiebreak:    "hotel_payouts.id",
	Search:      []string{"hotel_payouts.code", "hotel_payouts.reference"},
}

func (r *postgres) ListPayouts(ctx context.Context, f domain.PayoutFilter) (listing.Result[domain.Payout], error) {
	q := listing.Filter(r.q(ctx).Model(&domain.Payout{})).Eq("hotel_payouts.hotel_id", f.HotelID)
	return listing.Find[domain.Payout](q, f.Params, PayoutSpec, func(db *gorm.DB) *gorm.DB {
		return db.Preload("Hotel", func(db *gorm.DB) *gorm.DB { return db.Unscoped() })
	})
}

func (r *postgres) GetPayout(ctx context.Context, id uuid.UUID) (*domain.Payout, error) {
	return take[domain.Payout](r.q(ctx).Preload("Hotel", func(db *gorm.DB) *gorm.DB { return db.Unscoped() }).Where("id = ?", id))
}

// ================================================================== reviews

func reviewRefs(q *gorm.DB) *gorm.DB {
	return q.Preload("Images", func(db *gorm.DB) *gorm.DB { return db.Order("position") }).Preload("Author").
		Preload("Hotel", func(db *gorm.DB) *gorm.DB { return db.Unscoped() }).Preload("Booking")
}

func (r *postgres) CreateReview(ctx context.Context, rv *domain.Review) error {
	return r.q(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Omit(clause.Associations).Create(rv).Error; err != nil {
			return web.MapDBErr(err)
		}
		if len(rv.Images) > 0 {
			if err := tx.Create(&rv.Images).Error; err != nil {
				return err
			}
		}
		return refreshRating(tx, rv.HotelID)
	})
}

func (r *postgres) GetReview(ctx context.Context, id uuid.UUID) (*domain.Review, error) {
	return take[domain.Review](reviewRefs(r.q(ctx)).Where("id = ?", id))
}

func (r *postgres) ReviewByBooking(ctx context.Context, bookingID uuid.UUID) (*domain.Review, error) {
	return take[domain.Review](reviewRefs(r.q(ctx)).Where("booking_id = ?", bookingID))
}

func (r *postgres) UpdateReview(ctx context.Context, id uuid.UUID, fields map[string]any) error {
	fields["updated_at"] = time.Now().UTC()
	return r.q(ctx).Model(&domain.Review{}).Where("id = ?", id).Updates(fields).Error
}

func (r *postgres) AddReviewImages(ctx context.Context, reviewID uuid.UUID, imgs []domain.ReviewImage) error {
	var next int
	if err := r.q(ctx).Raw(`SELECT COALESCE(MAX(position) + 1, 0) FROM hotel_review_images WHERE review_id = ?`, reviewID).Scan(&next).Error; err != nil {
		return err
	}
	for i := range imgs {
		imgs[i].ReviewID, imgs[i].Position = reviewID, next+i
	}
	return r.q(ctx).Create(&imgs).Error
}

func (r *postgres) DeleteReviewImages(ctx context.Context, reviewID uuid.UUID, ids []uuid.UUID) ([]domain.ReviewImage, error) {
	var out []domain.ReviewImage
	if len(ids) == 0 {
		return out, nil
	}
	if err := r.q(ctx).Where("review_id = ? AND id IN ?", reviewID, ids).Find(&out).Error; err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return out, nil
	}
	return out, r.q(ctx).Delete(&out).Error
}

var ReviewSpec = listing.Spec{
	Sorts: map[string]string{
		"newest":  "hotel_reviews.created_at DESC",
		"oldest":  "hotel_reviews.created_at ASC",
		"highest": "hotel_reviews.rating DESC, hotel_reviews.created_at DESC",
		"lowest":  "hotel_reviews.rating ASC, hotel_reviews.created_at DESC",
	},
	DefaultSort: "newest",
	Tiebreak:    "hotel_reviews.id",
	Search:      []string{"hotel_reviews.comment", "hotel_reviews.title"},
}

func (r *postgres) ListReviews(ctx context.Context, f domain.ReviewFilter) (listing.Result[domain.Review], error) {
	q := listing.Filter(r.q(ctx).Model(&domain.Review{})).
		Eq("hotel_reviews.hotel_id", f.HotelID).
		Eq("hotel_reviews.user_id", f.UserID).
		Gte("hotel_reviews.rating", f.MinRating).
		If(!f.IncludeHide, "hotel_reviews.is_visible").
		If(f.WithPhotos, "EXISTS (SELECT 1 FROM hotel_review_images ri WHERE ri.review_id = hotel_reviews.id)")
	return listing.Find[domain.Review](q, f.Params, ReviewSpec, reviewRefs)
}

func (r *postgres) ReviewSummary(ctx context.Context, hotelID uuid.UUID) (float64, int64, map[string]int64, error) {
	var rows []struct {
		Bucket int
		N      int64
		Sum    float64
	}
	err := r.q(ctx).Raw(`SELECT LEAST(GREATEST(ROUND(rating)::int, 1), 5) AS bucket, count(*) AS n, SUM(rating) AS sum
		FROM hotel_reviews WHERE hotel_id = ? AND is_visible GROUP BY bucket`, hotelID).Scan(&rows).Error
	stars := map[string]int64{"1": 0, "2": 0, "3": 0, "4": 0, "5": 0}
	var total int64
	var sum float64
	for _, x := range rows {
		stars[string(rune('0'+x.Bucket))] = x.N
		total += x.N
		sum += x.Sum
	}
	avg := 0.0
	if total > 0 {
		avg = float64(int(sum/float64(total)*100+0.5)) / 100
	}
	return avg, total, stars, err
}

func (r *postgres) RefreshRating(ctx context.Context, hotelID uuid.UUID) error {
	return refreshRating(r.q(ctx), hotelID)
}

func refreshRating(tx *gorm.DB, hotelID uuid.UUID) error {
	return tx.Exec(`UPDATE hotels SET (rating_avg, rating_count) = (
			SELECT COALESCE(ROUND(AVG(rating)::numeric, 2), 0), count(*) FROM hotel_reviews WHERE is_visible AND hotel_id = ?
		) WHERE id = ?`, hotelID, hotelID).Error
}

func (r *postgres) UpdateImage(ctx context.Context, hotelID, imageID uuid.UUID, fields map[string]any) error {
	res := r.q(ctx).Model(&domain.Image{}).Where("id = ? AND hotel_id = ?", imageID, hotelID).Updates(fields)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return web.ErrNotFound
	}
	return nil
}

func (r *postgres) ActiveHolds(ctx context.Context, userID uuid.UUID) (int64, error) {
	var n int64
	err := r.q(ctx).Model(&domain.Booking{}).
		Where("user_id = ? AND status IN ('requested', 'pending_payment') AND payment_status = 'unpaid' AND hold_expires_at > now()", userID).Count(&n).Error
	return n, err
}
