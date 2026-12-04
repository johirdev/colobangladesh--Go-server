package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"cholobangladesh-server/internal/modules/hotel/domain"
	"cholobangladesh-server/internal/modules/hotel/dto"
	"cholobangladesh-server/internal/shared"
	"cholobangladesh-server/internal/shared/web"
	"cholobangladesh-server/pkg/jsonb"
	"cholobangladesh-server/pkg/listing"
	"cholobangladesh-server/pkg/phone"
	"cholobangladesh-server/pkg/response"

	"github.com/google/uuid"
)

// e164 stores contact numbers in one canonical form (+8801712345678); the "intl_phone"
// rule on the request has already rejected anything that is not a phone number.
func e164(p *string) *string {
	v := trim(p)
	if v == nil {
		return nil
	}
	if n, ok := phone.NormalizeE164(*v); ok {
		return &n
	}
	return v
}

// Create books rooms for a tourist. Everything that decides the price is read from the
// database inside a transaction that locks the room type row, so two people can never get
// the last room and a client can never choose its own price.
func (s *Service) Create(ctx context.Context, userID uuid.UUID, req dto.CreateBookingRequest) (*dto.BookingResponse, error) {
	hotelID, err1 := uuid.Parse(req.HotelID)
	roomID, err2 := uuid.Parse(req.RoomTypeID)
	if err1 != nil || err2 != nil {
		return nil, domain.ErrRoomNotFound
	}
	in, out, n, err := s.stay(req.CheckIn, req.CheckOut)
	if err != nil {
		return nil, err
	}
	h, err := s.repo.GetHotel(ctx, hotelID)
	if err != nil || !h.Live() {
		return nil, domain.ErrHotelNotLive
	}
	if h.OwnerID == userID {
		return nil, domain.ErrOwnHotel
	}
	if n, err := s.repo.ActiveHolds(ctx, userID); err != nil {
		return nil, err
	} else if n >= domain.MaxActiveHolds {
		return nil, domain.ErrTooManyHolds
	}

	b := &domain.Booking{ID: newID(), HotelID: h.ID, RoomTypeID: roomID, OwnerID: h.OwnerID, UserID: userID,
		CheckIn: in, CheckOut: out, Nights: n, Rooms: req.Rooms, Adults: req.Adults, Children: req.Children,
		GuestName: strings.TrimSpace(req.GuestName), GuestPhone: e164(req.GuestPhone),
		GuestEmail: trim(req.GuestEmail), SpecialRequest: trim(req.SpecialRequest), Currency: domain.DefaultCurrency,
		CommissionPercent: h.CommissionPercent, Status: domain.BookingRequested, PaymentStatus: domain.PayUnpaid}

	err = s.repo.Tx(ctx, func(r domain.Repository) error {
		room, err := r.LockRoom(ctx, roomID) // serialises bookings of this room type
		if err != nil || room.HotelID != h.ID || !room.IsActive || room.DeletedAt.Valid {
			return domain.ErrRoomNotFound
		}
		if req.Adults > room.MaxAdults*req.Rooms || req.Adults+req.Children > (room.MaxAdults+room.MaxChildren)*req.Rooms {
			return domain.ErrTooManyGuests.WithDetails(map[string]any{"max_adults_per_room": room.MaxAdults,
				"max_children_per_room": room.MaxChildren})
		}
		use, err := r.RoomUsage(ctx, []uuid.UUID{roomID}, in, out, uuid.Nil)
		if err != nil {
			return err
		}
		if free := room.TotalRooms - peakUse(use)[roomID]; free < req.Rooms {
			return domain.ErrNoAvailability.WithDetails(map[string]any{"available": max(free, 0)})
		}
		list, perRoom := price(room, in, out)
		b.RoomName, b.NightlyBreakdown = room.Name, jsonb.From(list)
		b.Subtotal = perRoom * req.Rooms
		b.TotalAmount = b.Subtotal
		if !h.CommissionCustom {
			if rate, ok := s.platformRate(ctx); ok {
				b.CommissionPercent, b.CommissionRateID = rate.Percent, &rate.ID
			}
		}
		b.CommissionAmount, b.HotelAmount = split(b.TotalAmount, b.CommissionPercent)
		// The rooms stay reserved while the hotel decides.
		hold := time.Now().UTC().Add(domain.RequestHours * time.Hour)
		b.HoldExpiresAt = &hold
		for attempt := 0; ; attempt++ {
			b.Code = randCode("HB-", 6)
			b.IntegrityHash = s.bookingHash(b)
			err := r.CreateBooking(ctx, b)
			if errors.Is(err, web.ErrDuplicate) && attempt < 3 { // code collision: try another
				continue
			}
			return err
		}
	})
	if err != nil {
		return nil, err
	}
	nb, err := s.repo.GetBooking(ctx, b.ID)
	if err != nil {
		return nil, err
	}
	s.bookingEvent(ctx, nb)
	s.notify.Notify(ctx, []uuid.UUID{nb.OwnerID}, shared.Notification{Type: "hotel_booking.requested",
		Title: "New booking request · " + nb.Code,
		Body: nb.GuestName + " wants " + itoa(nb.Rooms) + "× " + nb.RoomName + ", " + nb.CheckIn.Format("02 Jan") + " – " +
			nb.CheckOut.Format("02 Jan") + " (" + money(nb.TotalAmount) + "). Please confirm or decline within 24 hours.",
		Link: hotelLink(nb.ID), Data: map[string]any{"booking_id": nb.ID.String()}})
	res := s.toBooking(nb, shared.RoleUser)
	return &res, nil
}

func (s *Service) ListMine(ctx context.Context, userID uuid.UUID, q dto.BookingQuery) (response.Page[dto.BookingResponse], error) {
	f := bookingFilter(q)
	f.HotelID, f.UserID = uuid.Nil, userID
	res, err := s.repo.ListBookings(ctx, f)
	if err != nil {
		return response.Page[dto.BookingResponse]{}, err
	}
	return listing.Map(res, func(b *domain.Booking) dto.BookingResponse { return s.toBooking(b, shared.RoleUser) }), nil
}

func (s *Service) GetMine(ctx context.Context, userID, id uuid.UUID) (*dto.BookingResponse, error) {
	b, err := s.repo.GetBooking(ctx, id)
	if err != nil || b.UserID != userID {
		return nil, domain.ErrBookingNotFound
	}
	r := s.toBooking(b, shared.RoleUser)
	return &r, nil
}

// CancelMine cancels an UNPAID booking (frees the held rooms). Paid stays are cancelled by
// CholoBangladesh support, who also refunds.
func (s *Service) CancelMine(ctx context.Context, userID, id uuid.UUID) (*dto.BookingResponse, error) {
	err := s.repo.Tx(ctx, func(r domain.Repository) error {
		b, err := r.LockBooking(ctx, id)
		if err != nil || b.UserID != userID {
			return domain.ErrBookingNotFound
		}
		if b.PaymentStatus != domain.PayUnpaid {
			return domain.ErrPaidCancel
		}
		if b.Status != domain.BookingRequested && b.Status != domain.BookingPendingPayment {
			return domain.ErrBookingStatus
		}
		now := time.Now().UTC()
		return r.UpdateBooking(ctx, id, map[string]any{"status": domain.BookingCancelled, "cancelled_at": now,
			"cancelled_by": userID, "hold_expires_at": nil, "status_reason": "cancelled by the guest before payment"})
	})
	if err != nil {
		return nil, err
	}
	return s.GetMine(ctx, userID, id)
}

// HotelDecide: the hotel confirms (accept) or declines (reject) a booking request.
// Accepting keeps the rooms reserved and gives the guest PayHours to pay.
func (s *Service) HotelDecide(ctx context.Context, ownerID, bookingID uuid.UUID, accept bool, reason *string) (*dto.BookingResponse, error) {
	err := s.repo.Tx(ctx, func(r domain.Repository) error {
		b, err := r.LockBooking(ctx, bookingID)
		if err != nil || b.OwnerID != ownerID {
			return domain.ErrBookingNotFound
		}
		if b.Status != domain.BookingRequested {
			return domain.ErrBookingStatus
		}
		now := time.Now().UTC()
		if b.HoldExpiresAt == nil || b.HoldExpiresAt.Before(now) {
			return domain.ErrRequestExpired
		}
		if !accept {
			return r.UpdateBooking(ctx, b.ID, map[string]any{"status": domain.BookingRejected, "hold_expires_at": nil,
				"status_reason": strOr(trim(reason), "the hotel could not accept this request")})
		}
		return r.UpdateBooking(ctx, b.ID, map[string]any{"status": domain.BookingPendingPayment, "accepted_at": now,
			"hold_expires_at": payDeadline(b, now), "status_reason": trim(reason)})
	})
	if err != nil {
		return nil, err
	}
	b, err := s.repo.GetBooking(ctx, bookingID)
	if err != nil {
		return nil, err
	}
	s.bookingEvent(ctx, b)
	hotel := ""
	if b.Hotel != nil {
		hotel = b.Hotel.Name
	}
	if accept {
		s.notify.Notify(ctx, []uuid.UUID{b.UserID}, shared.Notification{Type: "hotel_booking.accepted",
			Title: hotel + " confirmed your request 🎉",
			Body:  "Pay " + money(b.TotalAmount) + " for " + b.Code + " to lock your rooms. The payment window closes soon.",
			Link:  touristLink(b.ID)})
	} else {
		s.notify.Notify(ctx, []uuid.UUID{b.UserID}, shared.Notification{Type: "hotel_booking.rejected",
			Title: hotel + " can't take this booking", Body: strOr(b.StatusReason, "Try other dates or another hotel nearby."),
			Link: touristLink(b.ID)})
	}
	res := s.toBooking(b, shared.RoleHotel)
	return &res, nil
}
