package ops

import (
	"encoding/json"
	"net/http"
	"time"

	"cholobangladesh-server/pkg/apperror"
)

var (
	ErrNotAdmin    = apperror.New(http.StatusUnprocessableEntity, "NOT_AN_ADMIN", "targets can only be set for staff members")
	ErrTargetScope = apperror.New(http.StatusForbidden, "TARGET_SCOPE", "you can set targets only for staff below you in your own team")
)

func jsonUnmarshal(b []byte, v any) error { return json.Unmarshal(b, v) }

// ActionQuery filters GET /admin/ops/actions.
type ActionQuery struct {
	AdminID string `form:"admin_id" binding:"omitempty,uuid"`
	// tour.completed | tour.cancelled | hotel.confirmed | hotel.issue | hotel.cancelled | chat.message
	Action string `form:"action" binding:"omitempty,max=40"`
	// One or more booking / hotel-booking ids (repeat or comma-separate). Also matches actions linked to them.
	TargetIDs []string `form:"target_id" binding:"omitempty,max=50"`
	Month     string   `form:"month" binding:"omitempty,datetime=2006-01" example:"2026-12"`
	Page      int      `form:"page" binding:"omitempty,gte=1"`
	Limit     int      `form:"limit" binding:"omitempty,gte=1,lte=100"`
}

// StaffRef is the admin who did an action.
type StaffRef struct {
	ID        string  `json:"id"`
	FullName  string  `json:"full_name"`
	Email     *string `json:"email,omitempty"`
	AvatarURL *string `json:"avatar_url,omitempty"`
}

type ActionResponse struct {
	ID         string         `json:"id"`
	Admin      StaffRef       `json:"admin"`
	Action     string         `json:"action" example:"hotel.confirmed"`
	TargetType string         `json:"target_type" example:"hotel_booking"`
	TargetID   string         `json:"target_id"`
	TargetCode *string        `json:"target_code,omitempty"`
	RelatedID  *string        `json:"related_id,omitempty"` // e.g. the guide booking a hotel was confirmed for
	Note       *string        `json:"note,omitempty"`
	Meta       map[string]any `json:"meta"`
	CreatedAt  time.Time      `json:"created_at"`
}

type Target struct {
	MonthlyTours       int `json:"monthly_tours" example:"20"`
	MonthlyHotelChecks int `json:"monthly_hotel_checks" example:"30"`
}

type TargetRequest struct {
	MonthlyTours       int `json:"monthly_tours" binding:"gte=0,lte=10000" example:"20"`
	MonthlyHotelChecks int `json:"monthly_hotel_checks" binding:"gte=0,lte=10000" example:"30"`
}

type TeamMember struct {
	Admin       StaffRef         `json:"admin"`
	StaffRole   string           `json:"staff_role"`
	ReportsTo   *string          `json:"reports_to,omitempty"`
	Status      string           `json:"status"`
	LastLoginAt *time.Time       `json:"last_login_at,omitempty"`
	Counts      map[string]int64 `json:"counts"` // action → count this month
	Total       int64            `json:"total"`
	// ToursDone = tour.completed; HotelChecksDone = hotel.confirmed + hotel.issue (calls made)
	ToursDone       int64  `json:"tours_done"`
	HotelChecksDone int64  `json:"hotel_checks_done"`
	Target          Target `json:"target"`
}

type TeamResponse struct {
	Month   string           `json:"month" example:"2026-12"`
	From    string           `json:"from" example:"2026-12-01"`
	To      string           `json:"to" example:"2026-12-31"`
	Members []TeamMember     `json:"members"`
	Totals  map[string]int64 `json:"totals"`
}
