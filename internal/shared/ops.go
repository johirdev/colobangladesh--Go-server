package shared

import (
	"context"

	"github.com/google/uuid"
)

// Admin operation kinds recorded in the admin_actions log (the "ops" module).
// Every staff action that changes a customer's trip is recorded with WHO did it, so admins can be
// measured against monthly targets and every booking shows who handled it.
const (
	ActTourCompleted  = "tour.completed"  // admin completed a guide booking (after calling the guide)
	ActTourCancelled  = "tour.cancelled"  // admin cancelled a guide booking (meta: refunded)
	ActHotelConfirmed = "hotel.confirmed" // admin called the hotel and confirmed the guest's stay
	ActHotelIssue     = "hotel.issue"     // admin called the hotel and found a problem
	ActHotelCancelled = "hotel.cancelled" // admin cancelled a hotel booking (meta: refunded)
	ActChatMessage    = "chat.message"    // admin wrote into a tourist ↔ guide chat

	TargetBooking      = "booking"       // guide booking
	TargetHotelBooking = "hotel_booking" // hotel stay
)

// AdminAction is one entry of the staff activity log.
type AdminAction struct {
	AdminID    uuid.UUID
	Action     string
	TargetType string
	TargetID   uuid.UUID
	TargetCode string
	// RelatedID links the action to a tour (e.g. a hotel confirmed while handling guide booking X).
	RelatedID *uuid.UUID
	Note      string
	Meta      map[string]any
}

// OpsLog is implemented by the ops module. Best-effort: failures are logged, never returned.
type OpsLog interface {
	Record(ctx context.Context, a AdminAction)
}

// NopOps is used until the ops module is wired (and in tools / tests).
type NopOps struct{}

func (NopOps) Record(context.Context, AdminAction) {}
