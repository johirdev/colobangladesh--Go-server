package service

import (
	"context"
	"strings"
	"time"

	"cholobangladesh-server/internal/modules/hotel/domain"
	"cholobangladesh-server/internal/modules/hotel/dto"
	"cholobangladesh-server/internal/shared"

	"github.com/google/uuid"
)

// payDeadline: after the hotel accepts, the guest gets PayHours to pay — never past the start of the
// check-in day, and never less than a few hold periods.
func payDeadline(b *domain.Booking, now time.Time) time.Time {
	deadline := now.Add(domain.PayHours * time.Hour)
	if ci := b.CheckIn.Add(-6 * time.Hour); ci.After(now) && ci.Before(deadline) { // check-in day 00:00 in Dhaka
		deadline = ci
	}
	if !deadline.After(now.Add(domain.HoldMinutes * time.Minute)) {
		deadline = now.Add(domain.HoldMinutes * time.Minute * 4)
	}
	return deadline
}

// AdminVerify records an admin's phone call to the hotel about a stay, so the traveller never has to chase it.
//
//   - confirmed: the stay is marked "Verified by CholoBangladesh". A request the hotel had not answered yet is
//     accepted on the hotel's behalf (same rules as the hotel's own accept), so the guest can pay at once.
//   - issue: logged (with the note) for follow-up; the booking itself does not change.
//
// Both sides are notified on "confirmed"; every call is written to the staff activity log.
func (s *Service) AdminVerify(ctx context.Context, adminID, id uuid.UUID, req dto.AdminVerifyRequest) (*dto.BookingResponse, error) {
	confirmed := req.Outcome == "confirmed"
	note, contact := strings.TrimSpace(req.Note), strings.TrimSpace(req.ContactName)
	var statusBefore string
	acceptedNow := false

	err := s.repo.Tx(ctx, func(r domain.Repository) error {
		b, err := r.LockBooking(ctx, id)
		if err != nil {
			return domain.ErrBookingNotFound
		}
		statusBefore = b.Status
		switch b.Status {
		case domain.BookingRequested, domain.BookingPendingPayment, domain.BookingConfirmed, domain.BookingCheckedIn:
		default:
			return domain.ErrBookingStatus.WithMessage("only open or upcoming stays can be confirmed with the hotel")
		}
		if !confirmed {
			return nil
		}
		now := time.Now().UTC()
		f := map[string]any{"admin_verified_at": now, "admin_verified_by": adminID, "admin_verify_note": note,
			"hotel_contact_name": nil}
		if contact != "" {
			f["hotel_contact_name"] = contact
		}
		if b.Status == domain.BookingRequested && b.HoldExpiresAt != nil && b.HoldExpiresAt.After(now) {
			f["status"], f["accepted_at"], f["hold_expires_at"] = domain.BookingPendingPayment, now, payDeadline(b, now)
			f["status_reason"] = "Confirmed with the hotel by CholoBangladesh"
			acceptedNow = true
		}
		return r.UpdateBooking(ctx, b.ID, f)
	})
	if err != nil {
		return nil, err
	}
	b, err := s.repo.GetBooking(ctx, id)
	if err != nil {
		return nil, err
	}

	var related *uuid.UUID
	if req.TourBookingID != nil {
		if v, err := uuid.Parse(*req.TourBookingID); err == nil {
			related = &v
		}
	}
	action := shared.ActHotelIssue
	if confirmed {
		action = shared.ActHotelConfirmed
	}
	s.ops.Record(ctx, shared.AdminAction{AdminID: adminID, Action: action, TargetType: shared.TargetHotelBooking, TargetID: b.ID,
		TargetCode: b.Code, RelatedID: related, Note: note, Meta: map[string]any{"contact_name": contact, "hotel": hotelName(b),
			"status_before": statusBefore, "accepted_on_behalf": acceptedNow, "guest_id": b.UserID.String()}})

	if confirmed {
		s.bookingEvent(ctx, b)
		hotel := hotelName(b)
		if acceptedNow {
			s.notify.Notify(ctx, []uuid.UUID{b.UserID}, shared.Notification{Type: "hotel_booking.accepted",
				Title: hotel + " confirmed your request 🎉",
				Body:  "CholoBangladesh spoke to the hotel for you. Pay " + money(b.TotalAmount) + " for " + b.Code + " to lock your rooms.",
				Link:  touristLink(b.ID)})
		} else {
			s.notify.Notify(ctx, []uuid.UUID{b.UserID}, shared.Notification{Type: "hotel_booking.verified",
				Title: "Your stay at " + hotel + " is verified ✓",
				Body:  "CholoBangladesh called the hotel and confirmed booking " + b.Code + ". Nothing else to do — enjoy your trip!",
				Link:  touristLink(b.ID)})
		}
		body := "CholoBangladesh confirmed booking " + b.Code + " with your front desk by phone."
		if contact != "" {
			body = "CholoBangladesh confirmed booking " + b.Code + " with " + contact + " by phone."
		}
		if acceptedNow {
			body += " The request was accepted on your behalf — the guest can pay now."
		}
		s.notify.Notify(ctx, []uuid.UUID{b.OwnerID}, shared.Notification{Type: "hotel_booking.verified",
			Title: "Booking confirmed by CholoBangladesh · " + b.Code, Body: body, Link: hotelLink(b.ID)})
	}
	res := s.toBooking(b, shared.RoleAdmin)
	return &res, nil
}

// adminVerification: guests see who verified (first name) and when; hotels and admins also see the call notes.
func adminVerification(b *domain.Booking, viewer string) *dto.AdminVerification {
	if b.AdminVerifiedAt == nil {
		return nil
	}
	v := &dto.AdminVerification{VerifiedAt: ts(*b.AdminVerifiedAt), ByName: "CholoBangladesh team"}
	if b.Verifier != nil && b.Verifier.FullName != "" {
		v.ByName = b.Verifier.FullName
		if viewer == shared.RoleUser {
			v.ByName = strings.Fields(b.Verifier.FullName)[0] + " · CholoBangladesh"
		}
	}
	if viewer != shared.RoleUser {
		v.ContactName, v.Note = b.HotelContactName, b.AdminVerifyNote
	}
	if viewer == shared.RoleAdmin && b.AdminVerifiedBy != nil {
		id := b.AdminVerifiedBy.String()
		v.ByID = &id
	}
	return v
}

func hotelName(b *domain.Booking) string {
	if b.Hotel != nil {
		return b.Hotel.Name
	}
	return "the hotel"
}
