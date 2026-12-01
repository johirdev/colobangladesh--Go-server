package service

import (
	"context"
	"errors"
	"log/slog"
	"net/url"
	"regexp"
	"strings"
	"time"

	"cholobangladesh-server/internal/modules/hotel/domain"
	"cholobangladesh-server/internal/modules/hotel/dto"
	"cholobangladesh-server/internal/platform/payment"
	"cholobangladesh-server/internal/platform/realtime"
	"cholobangladesh-server/internal/shared"
	"cholobangladesh-server/internal/shared/web"
	"cholobangladesh-server/pkg/jsonb"
	"cholobangladesh-server/pkg/listing"
	"cholobangladesh-server/pkg/response"

	"github.com/google/uuid"
)

// Payment security model
//
//   - The amount is the booking total computed by the server; the browser never sends one.
//   - Each payment row and booking row is HMAC-signed (see service.go). A row whose signature
//     does not verify is never confirmed and never paid out.
//   - aamarPay's browser redirect is NOT trusted: the result always comes from a
//     server-to-server "Search Transaction" call, and tran id / amount / currency / store must match.
//   - Finalisation runs in a transaction with row locks, so a callback, a manual "check again"
//     and the reconciler can race without confirming twice.
//   - A booking can have only one successful payment (unique index); a second one is kept as
//     `duplicate` and admins are alerted to refund it.

// ReturnPath is where aamarPay sends the browser back (registered outside CORS in router.go).
const ReturnPath = "/api/v1/hotel-payments/aamarpay/return"

// TranIDPattern validates our hotel merchant transaction ids ("CBH" + 24 chars).
var TranIDPattern = regexp.MustCompile(`^CBH[A-Z0-9]{24}$`)

func (s *Service) GatewayEnabled() bool { return s.gw != nil }

func (s *Service) event(ctx context.Context, r domain.Repository, paymentID uuid.UUID, ev string, payload any, ip string) {
	e := &domain.PaymentEvent{PaymentID: paymentID, Event: ev, Payload: jsonb.From(payload), CreatedAt: time.Now().UTC()}
	if ip != "" {
		e.IPAddress = &ip
	}
	if err := r.AddEvent(ctx, e); err != nil {
		slog.Warn("hotel payment event", "event", ev, "err", err)
	}
}

// PayOnline starts an aamarPay checkout for an unpaid booking (tourist only).
func (s *Service) PayOnline(ctx context.Context, userID, bookingID uuid.UUID, ip string) (*dto.PayOnlineResponse, error) {
	if s.gw == nil {
		return nil, domain.ErrGatewayDisabled
	}
	// Security: an applied coupon is validated AGAIN right before payment (window, status, limits).
	if cur, err := s.repo.GetBooking(ctx, bookingID); err == nil && cur.UserID == userID && cur.CouponID != nil {
		if err := s.coupon.Recheck(ctx, shared.CouponHotel, bookingID); err != nil {
			return nil, err
		}
	}
	var b *domain.Booking
	err := s.repo.Tx(ctx, func(r domain.Repository) error {
		var err error
		b, err = r.LockBooking(ctx, bookingID)
		if err != nil || b.UserID != userID {
			return domain.ErrBookingNotFound
		}
		// Payment opens only after the hotel confirmed the request.
		if b.PaymentStatus != domain.PayUnpaid || !b.Accepted() ||
			(b.Status != domain.BookingPendingPayment && b.Status != domain.BookingExpired) || b.CheckIn.Before(s.today()) {
			return domain.ErrNotPayable
		}
		if !s.bookingOK(b) {
			s.integrityAlert(ctx, "booking", b.Code)
			return domain.ErrIntegrity
		}
		// Give the guest time on the payment page; an expired hold is renewed only if rooms are still free.
		if b.Status == domain.BookingExpired || b.HoldExpiresAt == nil || b.HoldExpiresAt.Before(time.Now()) {
			room, err := r.LockRoom(ctx, b.RoomTypeID)
			if err != nil {
				return domain.ErrRoomNotFound
			}
			use, err := r.RoomUsage(ctx, []uuid.UUID{b.RoomTypeID}, b.CheckIn, b.CheckOut, b.ID)
			if err != nil {
				return err
			}
			if room.TotalRooms-peakUse(use)[b.RoomTypeID] < b.Rooms {
				return domain.ErrNoAvailability
			}
		}
		// Keep the hotel-given deadline, but always leave enough time on the payment page.
		hold := time.Now().UTC().Add(domain.HoldMinutes * time.Minute)
		if b.Status == domain.BookingPendingPayment && b.HoldExpiresAt != nil && b.HoldExpiresAt.After(hold) {
			hold = *b.HoldExpiresAt
		}
		b.HoldExpiresAt = &hold
		return r.UpdateBooking(ctx, b.ID, map[string]any{"status": domain.BookingPendingPayment, "hold_expires_at": hold,
			"status_reason": nil})
	})
	if err != nil {
		return nil, err
	}
	b, err = s.repo.GetBooking(ctx, bookingID)
	if err != nil {
		return nil, err
	}
	login, person, err := s.repo.PayerContact(ctx, userID)
	if err != nil {
		return nil, err
	}

	p := &domain.Payment{ID: newID(), Gateway: "aamarpay", Mode: s.gw.Mode(), TranID: randCode("CBH", 24),
		BookingID: b.ID, HotelID: b.HotelID, PayerID: userID, Amount: b.TotalAmount, Currency: b.Currency,
		Status: domain.GwInitiated, ClientIP: &ip}
	p.IntegrityHash = s.paymentHash(p)
	if err := s.repo.CreatePayment(ctx, p); err != nil {
		return nil, err
	}

	email := "payments@cholobangladesh.com"
	if b.GuestEmail != nil {
		email = *b.GuestEmail
	} else if login.Email != nil {
		email = *login.Email
	}
	city, country := "Dhaka", "Bangladesh"
	if person.City != nil && *person.City != "" {
		city = *person.City
	}
	if person.CountryCode != nil && *person.CountryCode != "" {
		country = *person.CountryCode
	}
	hotelName := "Hotel"
	if b.Hotel != nil {
		hotelName = b.Hotel.Name
	}
	cb := func(result string) string {
		return s.apiURL + ReturnPath + "?" + url.Values{"tran_id": {p.TranID}, "result": {result}}.Encode()
	}
	checkout := payment.Checkout{TranID: p.TranID, Amount: p.Amount, Currency: p.Currency,
		Desc:    truncate(hotelName+" · "+b.RoomName+" · "+b.Code, 200),
		CusName: truncate(b.GuestName, 100), CusEmail: email, CusPhone: phoneOr(b.GuestPhone, login.Phone), CusCity: city, CusCountry: country,
		SuccessURL: cb("success"), FailURL: cb("fail"), CancelURL: cb("cancel"),
		OptA: b.ID.String(), OptB: b.Code, OptC: userID.String(), OptD: "hotel:" + b.HotelID.String()}

	payURL, err := s.gw.Start(ctx, checkout)
	if err != nil {
		reason := truncate(err.Error(), 500)
		_ = s.repo.UpdatePayment(ctx, p.ID, map[string]any{"status": domain.GwFailed, "failure_reason": reason})
		s.event(ctx, s.repo, p.ID, "initiate_failed", map[string]any{"error": err.Error()}, ip)
		if errors.Is(err, payment.ErrRejected) {
			return nil, domain.ErrGatewayRejected.WithDetails(map[string]string{
				"gateway_message": strings.TrimPrefix(err.Error(), payment.ErrRejected.Error()+": ")})
		}
		return nil, domain.ErrGatewayFailed
	}
	s.event(ctx, s.repo, p.ID, "initiated", map[string]any{"amount": p.Amount, "currency": p.Currency, "mode": p.Mode}, ip)
	return &dto.PayOnlineResponse{PaymentURL: payURL, TranID: p.TranID, Amount: p.Amount, Currency: p.Currency,
		Sandbox: s.gw.Sandbox()}, nil
}

// GatewayReturn handles aamarPay's browser redirect and returns where to send the tourist.
func (s *Service) GatewayReturn(ctx context.Context, tranID, result string, form map[string]string, ip string) string {
	fallback := s.webURL + "/account/hotel-bookings?payment=unknown"
	if !TranIDPattern.MatchString(tranID) {
		return fallback
	}
	switch result {
	case "success", "fail", "cancel":
	default:
		result = "unknown"
	}
	p, err := s.repo.GetPayment(ctx, tranID)
	if err != nil {
		return fallback
	}
	s.event(ctx, s.repo, p.ID, "callback_"+result, form, ip)
	if fp, _ := s.finalize(ctx, tranID, result); fp != nil {
		p = fp
	}
	status := "pending"
	switch p.Status {
	case domain.GwSuccess:
		status = "success"
	case domain.GwDuplicate:
		status = "duplicate"
	case domain.GwFailed:
		status = "failed"
	case domain.GwCancelled:
		status = "cancelled"
	}
	return s.webURL + touristLink(p.BookingID) + "?" + url.Values{"payment": {status}, "tran": {tranID}}.Encode()
}

// finalize verifies a transaction with aamarPay and applies the result exactly once.
func (s *Service) finalize(ctx context.Context, tranID, source string) (*domain.Payment, error) {
	cur, err := s.repo.GetPayment(ctx, tranID)
	if err != nil {
		return nil, web.As(err, web.ErrNotFound, domain.ErrPaymentNotFound)
	}
	if cur.Status != domain.GwInitiated || s.gw == nil {
		return cur, nil
	}
	vctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	v, verr := s.gw.Verify(vctx, tranID)
	cancel()
	if verr != nil {
		s.event(ctx, s.repo, cur.ID, "verify_error", map[string]any{"error": verr.Error(), "source": source}, "")
		return cur, nil
	}

	var became string
	err = s.repo.Tx(ctx, func(r domain.Repository) error {
		p, err := r.LockPayment(ctx, tranID)
		if err != nil {
			return err
		}
		if p.Status != domain.GwInitiated {
			return nil
		}
		b, err := r.LockBooking(ctx, p.BookingID)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		f := map[string]any{"gateway_response": jsonb.From(v.Raw), "verified_at": now}
		setStr := func(col, val string) {
			if val != "" {
				f[col] = truncate(val, 100)
			}
		}
		setStr("pg_txn_id", v.PgTxnID)
		setStr("bank_txn", v.BankTrx)
		setStr("payment_type", v.PaymentType)
		setStr("card_number", v.CardNumber)
		if v.Amount > 0 {
			f["paid_amount"] = v.Amount
		}
		if v.StoreAmount > 0 {
			f["store_amount"] = v.StoreAmount
		}
		if v.ProcessingCharge > 0 {
			f["processing_charge"] = v.ProcessingCharge
		}

		switch {
		case v.Successful():
			mismatch := ""
			switch {
			case !s.paymentOK(p):
				mismatch = "payment record integrity"
			case !s.bookingOK(b):
				mismatch = "booking record integrity"
			case p.Amount != b.TotalAmount || p.Currency != b.Currency || p.HotelID != b.HotelID:
				mismatch = "payment does not match booking"
			case v.MerTxnID != "" && v.MerTxnID != p.TranID:
				mismatch = "transaction id mismatch"
			case !v.AmountMatches(p.Amount):
				mismatch = "amount mismatch"
			case v.Currency != "" && !strings.EqualFold(v.Currency, p.Currency):
				mismatch = "currency mismatch"
			case !s.gw.StoreMatches(v):
				mismatch = "store mismatch"
			}
			if mismatch != "" {
				// Money arrived but something does not add up: keep it for an admin to check & refund.
				f["status"], f["failure_reason"] = domain.GwDuplicate, "verification failed: "+mismatch+" — refund / review needed"
				became = domain.GwDuplicate
				slog.Error("SECURITY: hotel payment verification mismatch", "tran_id", tranID, "reason", mismatch)
				break
			}
			if b.PaymentStatus == domain.PayPaid || !b.Accepted() || (b.Status != domain.BookingPendingPayment && b.Status != domain.BookingExpired) {
				f["status"], f["failure_reason"] = domain.GwDuplicate, "booking was already paid or closed — refund needed"
				became = domain.GwDuplicate
				break
			}
			// A late payment after the hold expired is accepted only if the rooms are still free.
			room, err := r.LockRoom(ctx, b.RoomTypeID)
			if err != nil {
				return err
			}
			use, err := r.RoomUsage(ctx, []uuid.UUID{b.RoomTypeID}, b.CheckIn, b.CheckOut, b.ID)
			if err != nil {
				return err
			}
			if room.TotalRooms-peakUse(use)[b.RoomTypeID] < b.Rooms {
				f["status"], f["failure_reason"] = domain.GwDuplicate, "rooms were taken after the hold expired — refund needed"
				became = domain.GwDuplicate
				if err := r.UpdateBooking(ctx, b.ID, map[string]any{"status": domain.BookingExpired,
					"status_reason": "paid after the hold expired and the rooms were no longer free — refund in progress"}); err != nil {
					return err
				}
				break
			}
			f["status"] = domain.GwSuccess
			became = domain.GwSuccess
			if err := r.UpdateBooking(ctx, b.ID, map[string]any{"status": domain.BookingConfirmed,
				"payment_status": domain.PayPaid, "paid_at": now, "confirmed_at": now, "hold_expires_at": nil,
				"status_reason": nil}); err != nil {
				return err
			}
			if err := r.IncBookingCount(ctx, b.HotelID); err != nil {
				return err
			}
		case v.Failed() || source == "fail":
			f["status"], f["failure_reason"] = domain.GwFailed, "payment "+strings.ToLower(v.PayStatus)
			became = domain.GwFailed
		case source == "cancel":
			f["status"], f["failure_reason"] = domain.GwCancelled, "cancelled by the payer"
			became = domain.GwCancelled
		}
		if err := r.UpdatePayment(ctx, p.ID, f); err != nil {
			if errors.Is(err, web.ErrDuplicate) { // pg_txn_id reused by another row
				delete(f, "pg_txn_id")
				f["status"], f["failure_reason"] = domain.GwFailed, "gateway transaction id already used"
				became = domain.GwFailed
				return r.UpdatePayment(ctx, p.ID, f)
			}
			return err
		}
		s.event(ctx, r, p.ID, "verified", map[string]any{"source": source, "pay_status": v.PayStatus,
			"status_code": v.StatusCode, "amount": v.Amount, "result": became}, "")
		return nil
	})
	if err != nil {
		slog.Error("hotel payment finalize", "tran_id", tranID, "err", err)
		return cur, err
	}
	p, err := s.repo.GetPayment(ctx, tranID)
	if err != nil {
		return cur, nil
	}
	if became != "" {
		s.afterPayment(ctx, p, became)
	}
	return p, nil
}

func (s *Service) afterPayment(ctx context.Context, p *domain.Payment, became string) {
	b, err := s.repo.GetBooking(ctx, p.BookingID)
	if err != nil {
		return
	}
	payload := map[string]any{"tran_id": p.TranID, "booking_id": b.ID.String(), "status": p.Status, "amount": p.Amount}
	s.notify.Push(ctx, []string{realtime.UserRoom(p.PayerID), realtime.UserRoom(b.OwnerID), realtime.RoleRoom(shared.RoleAdmin)},
		"hotel_payment:updated", payload)
	s.bookingEvent(ctx, b)
	hotelName := ""
	if b.Hotel != nil {
		hotelName = b.Hotel.Name
	}
	switch became {
	case domain.GwSuccess:
		s.notify.Notify(ctx, []uuid.UUID{b.UserID}, shared.Notification{Type: "hotel_booking.confirmed",
			Title: "Booking confirmed · " + b.Code,
			Body:  hotelName + " · " + b.RoomName + " · " + b.CheckIn.Format("02 Jan") + " – " + b.CheckOut.Format("02 Jan 2006") + ". Paid " + money(b.TotalAmount) + ".",
			Link:  touristLink(b.ID), Data: payload})
		s.notify.Notify(ctx, []uuid.UUID{b.OwnerID}, shared.Notification{Type: "hotel_booking.new",
			Title: "New booking · " + b.Code,
			Body: b.GuestName + " booked " + itoa(b.Rooms) + "× " + b.RoomName + " for " + itoa(b.Nights) + " night(s) from " +
				b.CheckIn.Format("02 Jan") + ". Your share: " + money(b.HotelAmount) + ".",
			Link: hotelLink(b.ID), Data: payload})
		s.notify.Push(ctx, []string{realtime.RoleRoom(shared.RoleAdmin)}, realtime.EvAdminActivity,
			map[string]any{"type": "hotel_booking.paid", "code": b.Code, "amount": b.TotalAmount, "hotel": hotelName})
	case domain.GwFailed, domain.GwCancelled:
		s.notify.Notify(ctx, []uuid.UUID{b.UserID}, shared.Notification{Type: "hotel_payment.failed",
			Title: "Payment not completed · " + b.Code, Body: "Your rooms stay on hold for a short time — you can try again.",
			Link: touristLink(b.ID), Data: payload})
	case domain.GwDuplicate:
		s.notify.NotifyRole(ctx, shared.RoleAdmin, shared.Notification{Type: "hotel_payment.refund_needed",
			Title: "Hotel payment needs review / refund", Body: "Transaction " + p.TranID + " for booking " + b.Code + ": " +
				strOr(p.FailureReason, "check the transaction"), Link: "/admin/hotel-transactions/" + p.TranID, Data: payload})
	}
}

// CheckTransaction re-verifies a transaction (payer or admin), e.g. when the redirect was missed.
func (s *Service) CheckTransaction(ctx context.Context, viewer uuid.UUID, role, tranID string) (*dto.PaymentResponse, error) {
	if !TranIDPattern.MatchString(tranID) {
		return nil, domain.ErrPaymentNotFound
	}
	p, err := s.repo.GetPayment(ctx, tranID)
	if err != nil || (role != shared.RoleAdmin && p.PayerID != viewer) {
		return nil, domain.ErrPaymentNotFound
	}
	if fp, err := s.finalize(ctx, tranID, "manual"); err != nil && fp == nil {
		return nil, err
	} else if fp != nil {
		p = fp
	}
	r := s.toPayment(p, nil)
	return &r, nil
}

// BookingPayments lists payment attempts of one booking (tourist / hotel / admin).
func (s *Service) BookingPayments(ctx context.Context, viewer uuid.UUID, role string, bookingID uuid.UUID) ([]dto.PaymentResponse, error) {
	b, err := s.repo.GetBooking(ctx, bookingID)
	if err != nil || (role != shared.RoleAdmin && b.UserID != viewer && b.OwnerID != viewer) {
		return nil, domain.ErrBookingNotFound
	}
	res, err := s.repo.ListPayments(ctx, domain.PaymentFilter{BookingID: bookingID, Params: listing.Params{Limit: 50}})
	if err != nil {
		return nil, err
	}
	return listing.Map(res, func(p *domain.Payment) dto.PaymentResponse { return s.toPayment(p, nil) }).Items, nil
}

func (s *Service) AdminPayments(ctx context.Context, q dto.PaymentQuery) (response.Page[dto.PaymentResponse], error) {
	f := domain.PaymentFilter{Status: q.Status, Params: q.Params}
	if id, err := uuid.Parse(q.HotelID); err == nil {
		f.HotelID = id
	}
	res, err := s.repo.ListPayments(ctx, f)
	if err != nil {
		return response.Page[dto.PaymentResponse]{}, err
	}
	return listing.Map(res, func(p *domain.Payment) dto.PaymentResponse { return s.toPayment(p, nil) }), nil
}

func (s *Service) AdminPayment(ctx context.Context, tranID string) (*dto.PaymentResponse, error) {
	if !TranIDPattern.MatchString(tranID) {
		return nil, domain.ErrPaymentNotFound
	}
	p, err := s.repo.GetPayment(ctx, tranID)
	if err != nil {
		return nil, web.As(err, web.ErrNotFound, domain.ErrPaymentNotFound)
	}
	events, err := s.repo.Events(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	r := s.toPayment(p, events)
	return &r, nil
}

// MarkRefunded records that an admin refunded a duplicate / mismatched payment.
func (s *Service) MarkRefunded(ctx context.Context, adminID uuid.UUID, tranID, note string) (*dto.PaymentResponse, error) {
	if !TranIDPattern.MatchString(tranID) {
		return nil, domain.ErrPaymentNotFound
	}
	err := s.repo.Tx(ctx, func(r domain.Repository) error {
		p, err := r.LockPayment(ctx, tranID)
		if err != nil {
			return domain.ErrPaymentNotFound
		}
		if p.Status != domain.GwDuplicate {
			return domain.ErrBookingStatus.WithMessage("only duplicate / mismatched payments are refunded here — cancel the booking to refund a confirmed stay")
		}
		if err := r.UpdatePayment(ctx, p.ID, map[string]any{"status": domain.GwRefunded}); err != nil {
			return err
		}
		s.event(ctx, r, p.ID, "refunded", map[string]any{"by": adminID.String(), "note": note}, "")
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.AdminPayment(ctx, tranID)
}

// ================================================================== background jobs

// Start runs the payment reconciler, releases expired holds and completes past stays.
func (s *Service) Start(ctx context.Context) {
	go func() {
		holds := time.NewTicker(2 * time.Minute)
		recon := time.NewTicker(10 * time.Minute)
		done := time.NewTicker(time.Hour)
		defer holds.Stop()
		defer recon.Stop()
		defer done.Stop()
		s.completePastStays(ctx)
		for {
			select {
			case <-ctx.Done():
				return
			case <-holds.C:
				if n, err := s.repo.ExpireHolds(ctx, time.Now().UTC()); err != nil {
					slog.Warn("hotel holds", "err", err)
				} else if n > 0 {
					slog.Info("hotel holds released", "count", n)
				}
			case <-recon.C:
				s.reconcile(ctx)
			case <-done.C:
				s.completePastStays(ctx)
			}
		}
	}()
}

func (s *Service) reconcile(ctx context.Context) {
	if s.gw == nil {
		return
	}
	res, err := s.repo.ListPayments(ctx, domain.PaymentFilter{Status: domain.GwInitiated, Params: listing.Params{Limit: 50, Sort: "oldest"}})
	if err != nil {
		return
	}
	for i := range res.Items {
		p := res.Items[i]
		age := time.Since(p.CreatedAt)
		if age < 10*time.Minute {
			continue
		}
		fp, _ := s.finalize(ctx, p.TranID, "reconcile")
		if fp != nil && fp.Status == domain.GwInitiated && age > 24*time.Hour {
			_ = s.repo.UpdatePayment(ctx, p.ID, map[string]any{"status": domain.GwFailed, "failure_reason": "expired: no payment within 24 hours"})
			s.event(ctx, s.repo, p.ID, "expired", nil, "")
		}
	}
}

// completePastStays closes paid stays whose check-out date has passed.
func (s *Service) completePastStays(ctx context.Context) {
	list, err := s.repo.DueCompletions(ctx, s.today())
	if err != nil {
		return
	}
	now := time.Now().UTC()
	for i := range list {
		b := list[i]
		f := map[string]any{"status": domain.BookingCompleted, "completed_at": now}
		if b.Status == domain.BookingConfirmed { // never checked in by the hotel
			f["status_reason"] = "completed automatically after the check-out date"
		}
		if err := s.repo.UpdateBooking(ctx, b.ID, f); err == nil {
			s.notify.Notify(ctx, []uuid.UUID{b.UserID}, shared.Notification{Type: "hotel_booking.completed",
				Title: "How was your stay?", Body: "Rate your stay " + b.Code + " and help other travellers.", Link: touristLink(b.ID)})
		}
	}
}

// phoneOr: aamarPay requires a phone; guests without one (many foreigners) get a neutral placeholder.
func phoneOr(guest, account *string) string {
	for _, p := range []*string{guest, account} {
		if p != nil && strings.TrimSpace(*p) != "" {
			return truncate(strings.TrimSpace(*p), 20)
		}
	}
	return "+8801700000000"
}
