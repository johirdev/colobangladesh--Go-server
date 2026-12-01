package service

import (
	"context"
	"strings"
	"time"

	"cholobangladesh-server/internal/modules/hotel/domain"
	"cholobangladesh-server/internal/modules/hotel/dto"
	"cholobangladesh-server/internal/shared"
	"cholobangladesh-server/internal/shared/web"
	"cholobangladesh-server/pkg/listing"
	"cholobangladesh-server/pkg/response"

	"github.com/google/uuid"
)

// ================================================================== hotels

func (s *Service) AdminHotels(ctx context.Context, q dto.AdminHotelQuery) (response.Page[dto.MyHotelResponse], error) {
	p := q.Params
	if p.Sort == "" {
		p.Sort = "newest"
		if q.Status == domain.HotelPending {
			p.Sort = "submitted"
		}
	}
	res, err := s.repo.ListHotels(ctx, domain.HotelFilter{Status: q.Status, DistrictID: q.District, OwnerQ: q.Owner, Params: p})
	if err != nil {
		return response.Page[dto.MyHotelResponse]{}, err
	}
	return listing.Map(res, func(h *domain.Hotel) dto.MyHotelResponse {
		r := s.toMine(h)
		r.Rooms, r.Gallery = nil, nil // list view: keep it light
		return r
	}), nil
}

func (s *Service) AdminHotel(ctx context.Context, id uuid.UUID) (*dto.AdminHotelResponse, error) {
	h, err := s.repo.GetHotel(ctx, id)
	if err != nil {
		return nil, web.As(err, web.ErrNotFound, domain.ErrHotelNotFound)
	}
	res := &dto.AdminHotelResponse{MyHotelResponse: s.toMine(h)}
	if h.TradeLicensePublicID != nil && s.files != nil {
		if u, err := s.files.SignedURL(*h.TradeLicensePublicID, 10*time.Minute); err == nil {
			res.TradeLicenseURL = &u
		}
	}
	if st, err := s.repo.HotelStats(ctx, h.ID, s.today()); err == nil {
		v := toStats(st, daysIn(s.today()))
		res.Stats = &v
	}
	return res, nil
}

// AdminReview: approve | reject | suspend | reinstate.
func (s *Service) AdminReview(ctx context.Context, adminID, id uuid.UUID, action string, reason *string) (*dto.AdminHotelResponse, error) {
	var h *domain.Hotel
	err := s.repo.Tx(ctx, func(r domain.Repository) error {
		var err error
		h, err = r.LockHotel(ctx, id)
		if err != nil {
			return web.As(err, web.ErrNotFound, domain.ErrHotelNotFound)
		}
		now := time.Now().UTC()
		f := map[string]any{"reviewed_by": adminID, "reviewed_at": now}
		switch action {
		case "approve":
			if h.Status != domain.HotelPending && h.Status != domain.HotelRejected {
				return domain.ErrHotelStatus
			}
			f["status"], f["status_reason"] = domain.HotelApproved, nil
		case "reject":
			if h.Status != domain.HotelPending {
				return domain.ErrHotelStatus
			}
			f["status"], f["status_reason"] = domain.HotelRejected, trim(reason)
		case "suspend":
			if h.Status != domain.HotelApproved {
				return domain.ErrHotelStatus
			}
			f["status"], f["status_reason"] = domain.HotelSuspended, trim(reason)
		case "reinstate":
			if h.Status != domain.HotelSuspended {
				return domain.ErrHotelStatus
			}
			f["status"], f["status_reason"] = domain.HotelApproved, nil
		default:
			return domain.ErrHotelStatus
		}
		return r.UpdateHotel(ctx, id, f)
	})
	if err != nil {
		return nil, err
	}
	msg := map[string][2]string{
		"approve":   {"Your hotel is live 🎉", h.Name + " was verified by CholoBangladesh and is now visible to travellers."},
		"reject":    {"Verification needs changes", "CholoBangladesh could not verify " + h.Name + ": " + strOr(reason, "see the details") + ". Fix it and submit again."},
		"suspend":   {"Hotel suspended", h.Name + " is hidden from travellers: " + strOr(reason, "contact support") + "."},
		"reinstate": {"Hotel reinstated", h.Name + " is visible to travellers again."},
	}[action]
	s.notify.Notify(ctx, []uuid.UUID{h.OwnerID}, shared.Notification{Type: "hotel." + action, Title: msg[0], Body: msg[1],
		Link: "/hotel-panel/listing", Data: map[string]any{"hotel_id": id.String()}})
	return s.AdminHotel(ctx, id)
}

// AdminSetCommission gives a hotel its own negotiated rate, or (useDefault) puts it back on the platform rate.
// Only NEW booking requests use the change — existing stays keep the % they were booked with.
func (s *Service) AdminSetCommission(ctx context.Context, id uuid.UUID, pct float64, useDefault bool) (*dto.AdminHotelResponse, error) {
	f := map[string]any{"commission_percent": pct, "commission_custom": true}
	if useDefault {
		rate, ok := s.platformRate(ctx)
		if !ok {
			return nil, domain.ErrIntegrity
		}
		f = map[string]any{"commission_percent": rate.Percent, "commission_custom": false}
	}
	if err := s.repo.UpdateHotel(ctx, id, f); err != nil {
		return nil, web.As(err, web.ErrNotFound, domain.ErrHotelNotFound)
	}
	return s.AdminHotel(ctx, id)
}

func (s *Service) AdminSetFeatured(ctx context.Context, id uuid.UUID, featured bool) (*dto.AdminHotelResponse, error) {
	if err := s.repo.UpdateHotel(ctx, id, map[string]any{"is_featured": featured}); err != nil {
		return nil, web.As(err, web.ErrNotFound, domain.ErrHotelNotFound)
	}
	return s.AdminHotel(ctx, id)
}

func (s *Service) AdminStats(ctx context.Context) (*dto.PlatformStats, error) {
	st, err := s.repo.PlatformStats(ctx, s.today())
	if err != nil {
		return nil, err
	}
	return &dto.PlatformStats{Hotels: st.Hotels, Bookings: st.Bookings, GrossRevenue: st.GrossRevenue,
		Commission: st.Commission, HotelEarnings: st.HotelEarnings, PaidOut: st.PaidOut, PendingPayout: st.PendingPayout,
		RefundsDue: st.RefundsDue, PaymentsToday: st.PaymentsToday, RevenueToday: st.RevenueToday,
		Months: toMonths(st.Months)}, nil
}

// ================================================================== bookings

func (s *Service) AdminBookings(ctx context.Context, q dto.BookingQuery) (response.Page[dto.BookingResponse], error) {
	f := bookingFilter(q)
	if id, err := uuid.Parse(q.GuestID); err == nil {
		f.UserID = id
	}
	res, err := s.repo.ListBookings(ctx, f)
	if err != nil {
		return response.Page[dto.BookingResponse]{}, err
	}
	return listing.Map(res, func(b *domain.Booking) dto.BookingResponse { return s.toBooking(b, shared.RoleAdmin) }), nil
}

func (s *Service) AdminBooking(ctx context.Context, id uuid.UUID) (*dto.BookingResponse, error) {
	b, err := s.repo.GetBooking(ctx, id)
	if err != nil {
		return nil, domain.ErrBookingNotFound
	}
	r := s.toBooking(b, shared.RoleAdmin)
	return &r, nil
}

// AdminCancel cancels any open booking; for a paid one, refund=true records the refund.
func (s *Service) AdminCancel(ctx context.Context, adminID, id uuid.UUID, req dto.AdminCancelRequest) (*dto.BookingResponse, error) {
	err := s.repo.Tx(ctx, func(r domain.Repository) error {
		b, err := r.LockBooking(ctx, id)
		if err != nil {
			return domain.ErrBookingNotFound
		}
		if b.Status != domain.BookingRequested && b.Status != domain.BookingPendingPayment && b.Status != domain.BookingConfirmed && b.Status != domain.BookingExpired {
			return domain.ErrBookingStatus
		}
		if b.PayoutID != nil {
			return domain.ErrBookingStatus.WithMessage("this stay was already paid out to the hotel")
		}
		now := time.Now().UTC()
		f := map[string]any{"status": domain.BookingCancelled, "cancelled_at": now, "cancelled_by": adminID,
			"status_reason": strings.TrimSpace(req.Reason)}
		if b.PaymentStatus == domain.PayPaid && req.Refund {
			f["payment_status"] = domain.PayRefunded
			if p, err := r.SuccessPayment(ctx, b.ID); err == nil {
				s.event(ctx, r, p.ID, "refunded", map[string]any{"by": adminID.String(), "reason": req.Reason}, "")
			}
		}
		return r.UpdateBooking(ctx, id, f)
	})
	if err != nil {
		return nil, err
	}
	b, err := s.repo.GetBooking(ctx, id)
	if err != nil {
		return nil, err
	}
	s.bookingEvent(ctx, b)
	body := "Booking " + b.Code + " was cancelled by CholoBangladesh: " + req.Reason
	if b.PaymentStatus == domain.PayRefunded {
		body += " A refund of " + money(b.TotalAmount) + " is on its way."
	}
	s.notify.Notify(ctx, []uuid.UUID{b.UserID}, shared.Notification{Type: "hotel_booking.cancelled", Title: "Booking cancelled",
		Body: body, Link: touristLink(b.ID)})
	s.notify.Notify(ctx, []uuid.UUID{b.OwnerID}, shared.Notification{Type: "hotel_booking.cancelled", Title: "Booking cancelled · " + b.Code,
		Body: "CholoBangladesh cancelled this booking: " + req.Reason, Link: hotelLink(b.ID)})
	s.ops.Record(ctx, shared.AdminAction{AdminID: adminID, Action: shared.ActHotelCancelled, TargetType: shared.TargetHotelBooking,
		TargetID: b.ID, TargetCode: b.Code, Note: req.Reason, Meta: map[string]any{"refunded": b.PaymentStatus == domain.PayRefunded,
			"amount": b.TotalAmount, "hotel": hotelName(b), "guest_id": b.UserID.String()}})
	r := s.toBooking(b, shared.RoleAdmin)
	return &r, nil
}

// ================================================================== payouts

func (s *Service) settlement(ctx context.Context, h *domain.Hotel, viewer string) (*dto.SettlementResponse, error) {
	list, err := s.repo.EligibleForPayout(ctx, h.ID)
	if err != nil {
		return nil, err
	}
	out := &dto.SettlementResponse{HotelID: h.ID.String(), HotelName: h.Name, Bookings: []dto.BookingResponse{}, Blocked: []string{}}
	if h.PayoutMethod != nil {
		out.PayoutAccount = &dto.PayoutAcct{Method: *h.PayoutMethod, AccountName: strOr(h.PayoutAccountName, ""),
			Masked: maskAccount(h.PayoutAccountLast4), BankName: h.PayoutBankName, Branch: h.PayoutBranch, Routing: h.PayoutRouting}
	}
	for i := range list {
		b := &list[i]
		if !s.bookingOK(b) {
			out.Blocked = append(out.Blocked, b.Code)
			continue
		}
		out.BookingCount++
		out.Gross += b.TotalAmount
		out.Commission += b.CommissionAmount
		out.Payable += b.HotelAmount
		out.Bookings = append(out.Bookings, s.toBooking(b, viewer))
	}
	return out, nil
}

func (s *Service) AdminSettlement(ctx context.Context, hotelID uuid.UUID) (*dto.SettlementResponse, error) {
	h, err := s.repo.GetHotel(ctx, hotelID)
	if err != nil {
		return nil, web.As(err, web.ErrNotFound, domain.ErrHotelNotFound)
	}
	res, err := s.settlement(ctx, h, shared.RoleAdmin)
	if err == nil && len(res.Blocked) > 0 {
		s.integrityAlert(ctx, "booking", strings.Join(res.Blocked, ","))
	}
	return res, err
}

// CreatePayout records money CholoBangladesh sent to the hotel and settles those bookings.
func (s *Service) CreatePayout(ctx context.Context, adminID, hotelID uuid.UUID, req dto.CreatePayoutRequest) (*dto.PayoutResponse, error) {
	var payout *domain.Payout
	err := s.repo.Tx(ctx, func(r domain.Repository) error {
		h, err := r.LockHotel(ctx, hotelID) // one payout per hotel at a time
		if err != nil {
			return web.As(err, web.ErrNotFound, domain.ErrHotelNotFound)
		}
		if h.PayoutMethod == nil && req.Method != "cash" {
			return domain.ErrPayoutAccount
		}
		list, err := r.EligibleForPayout(ctx, hotelID)
		if err != nil {
			return err
		}
		want := map[uuid.UUID]bool{}
		for _, v := range req.BookingIDs {
			if id, err := uuid.Parse(v); err == nil {
				want[id] = true
			}
		}
		p := &domain.Payout{ID: newID(), HotelID: hotelID, Currency: domain.DefaultCurrency, Method: req.Method,
			Reference: strings.TrimSpace(req.Reference), Note: trim(req.Note), CreatedBy: adminID, CreatedAt: time.Now().UTC()}
		ids := []uuid.UUID{}
		for i := range list {
			b := &list[i]
			if len(want) > 0 && !want[b.ID] {
				continue
			}
			if !s.bookingOK(b) {
				s.integrityAlert(ctx, "booking", b.Code)
				return domain.ErrIntegrity.WithDetails(map[string]string{"booking": b.Code})
			}
			ids = append(ids, b.ID)
			p.Amount += b.HotelAmount
			p.GrossAmount += b.TotalAmount
			p.Commission += b.CommissionAmount
		}
		if len(ids) == 0 || p.Amount <= 0 {
			return domain.ErrNothingToPay
		}
		p.BookingCount = len(ids)
		if h.PayoutMethod != nil {
			snap := *h.PayoutMethod + " · " + strOr(h.PayoutAccountName, "") + " · " + maskAccount(h.PayoutAccountLast4)
			if h.PayoutBankName != nil {
				snap += " · " + *h.PayoutBankName
			}
			p.AccountSnapshot = &snap
		}
		p.Code = randCode("PO-", 6)
		p.IntegrityHash = s.payoutHash(p)
		if err := r.CreatePayout(ctx, p, ids); err != nil {
			return err
		}
		payout = p
		return nil
	})
	if err != nil {
		return nil, err
	}
	p, err := s.repo.GetPayout(ctx, payout.ID)
	if err != nil {
		return nil, err
	}
	if h, err := s.repo.GetHotel(ctx, hotelID); err == nil {
		s.notify.Notify(ctx, []uuid.UUID{h.OwnerID}, shared.Notification{Type: "hotel.payout",
			Title: "Payout sent · " + money(p.Amount),
			Body:  "CholoBangladesh paid " + money(p.Amount) + " for " + itoa(p.BookingCount) + " booking(s). Ref: " + p.Reference + ".",
			Link:  "/hotel-panel/payouts", Data: map[string]any{"payout_id": p.ID.String()}})
	}
	r := s.toPayout(p)
	return &r, nil
}

func (s *Service) AdminPayouts(ctx context.Context, q dto.PayoutQuery) (response.Page[dto.PayoutResponse], error) {
	f := domain.PayoutFilter{Params: q.Params}
	if id, err := uuid.Parse(q.HotelID); err == nil {
		f.HotelID = id
	}
	res, err := s.repo.ListPayouts(ctx, f)
	if err != nil {
		return response.Page[dto.PayoutResponse]{}, err
	}
	return listing.Map(res, s.toPayout), nil
}

// ================================================================== reviews

func (s *Service) AdminReviews(ctx context.Context, q dto.AdminReviewQuery) (response.Page[dto.ReviewResponse], error) {
	f := domain.ReviewFilter{IncludeHide: true, Params: q.Params}
	if id, err := uuid.Parse(q.HotelID); err == nil {
		f.HotelID = id
	}
	res, err := s.repo.ListReviews(ctx, f)
	if err != nil {
		return response.Page[dto.ReviewResponse]{}, err
	}
	now := time.Now().UTC()
	return listing.Map(res, func(r *domain.Review) dto.ReviewResponse { return toReview(r, now) }), nil
}

func (s *Service) AdminReviewVisibility(ctx context.Context, id uuid.UUID, visible bool) (*dto.ReviewResponse, error) {
	rv, err := s.repo.GetReview(ctx, id)
	if err != nil {
		return nil, domain.ErrReviewNotFound
	}
	if err := s.repo.UpdateReview(ctx, id, map[string]any{"is_visible": visible}); err != nil {
		return nil, err
	}
	_ = s.repo.RefreshRating(ctx, rv.HotelID)
	rv, _ = s.repo.GetReview(ctx, id)
	out := toReview(rv, time.Now().UTC())
	return &out, nil
}
