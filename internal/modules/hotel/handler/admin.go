package handler

import (
	"net/http"
	"strings"

	"cholobangladesh-server/internal/modules/hotel/domain"
	"cholobangladesh-server/internal/modules/hotel/dto"
	"cholobangladesh-server/internal/modules/hotel/service"
	"cholobangladesh-server/internal/shared/web"
	"cholobangladesh-server/pkg/response"
	"cholobangladesh-server/pkg/validation"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// ================================================================== H8. admin · hotels

// AdminStats godoc
//
//	@Summary	Hotel marketplace overview (hotels by status, bookings, revenue, commission, payouts, refunds due)
//	@Tags		H8. Admin · Hotels
//	@Produce	json
//	@Security	BearerAuth
//	@Success	200	{object}	response.Body{data=dto.PlatformStats}
//	@Router		/admin/hotels/stats [get]
func (h *Handler) AdminStats(c *gin.Context) {
	res, err := h.svc.AdminStats(c.Request.Context())
	reply(c, http.StatusOK, "", res, err)
}

// AdminHotels godoc
//
//	@Summary	All hotels (any status) — `status=pending` is the verification queue
//	@Tags		H8. Admin · Hotels
//	@Produce	json
//	@Security	BearerAuth
//	@Param		query	query		dto.AdminHotelQuery	false	"Filters"
//	@Success	200		{object}	response.Body{data=dto.AdminHotelPage}
//	@Router		/admin/hotels [get]
func (h *Handler) AdminHotels(c *gin.Context) {
	var q dto.AdminHotelQuery
	if !web.BindQuery(c, &q) {
		return
	}
	res, err := h.svc.AdminHotels(c.Request.Context(), q)
	reply(c, http.StatusOK, "", res, err)
}

// AdminHotel godoc
//
//	@Summary	Hotel details for review (trade licence signed link valid 10 minutes, stats)
//	@Tags		H8. Admin · Hotels
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id	path		string	true	"Hotel ID"	format(uuid)
//	@Success	200	{object}	response.Body{data=dto.AdminHotelResponse}
//	@Router		/admin/hotels/{id} [get]
func (h *Handler) AdminHotel(c *gin.Context) {
	withID(c, "id", func(id uuid.UUID) {
		res, err := h.svc.AdminHotel(c.Request.Context(), id)
		reply(c, http.StatusOK, "", res, err)
	})
}

// AdminDecide godoc
//
//	@Summary		Verify a hotel: approve | reject | suspend | reinstate
//	@Description	approve (pending/rejected → approved = LIVE), reject (pending → rejected, `reason` required),
//	@Description	suspend (approved → suspended, hidden), reinstate (suspended → approved). The hotel is notified.
//	@Tags			H8. Admin · Hotels
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id		path		string						true	"Hotel ID"	format(uuid)
//	@Param			action	path		string						true	"approve | reject | suspend | reinstate"
//	@Param			body	body		dto.OptionalReasonRequest	false	"Reason (required for reject / suspend)"
//	@Success		200		{object}	response.Body{data=dto.AdminHotelResponse}
//	@Failure		409		{object}	response.ErrorResponse	"HOTEL_STATUS_CONFLICT"
//	@Router			/admin/hotels/{id}/{action} [post]
func (h *Handler) AdminDecide(c *gin.Context) {
	withID(c, "id", func(id uuid.UUID) {
		var req dto.OptionalReasonRequest
		_ = c.ShouldBindJSON(&req)
		action := c.Param("action")
		if (action == "reject" || action == "suspend") && (req.Reason == nil || len(strings.TrimSpace(*req.Reason)) < 3) {
			response.Fail(c, validation.Field("reason", "required", "a reason is required to "+action+" a hotel"))
			return
		}
		res, err := h.svc.AdminReview(c.Request.Context(), web.UserID(c), id, action, req.Reason)
		reply(c, http.StatusOK, "hotel "+action+"d", res, err)
	})
}

// AdminCommission godoc
//
//	@Summary		Set the hotel's CholoBangladesh commission (0–50 %)
//	@Description	Applies to NEW bookings; existing bookings keep the split they were made with.
//	@Tags			H8. Admin · Hotels
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id		path		string					true	"Hotel ID"	format(uuid)
//	@Param			body	body		dto.CommissionRequest	true	"Percent"
//	@Success		200		{object}	response.Body{data=dto.AdminHotelResponse}
//	@Router			/admin/hotels/{id}/commission [patch]
func (h *Handler) AdminCommission(c *gin.Context) {
	withID(c, "id", func(id uuid.UUID) {
		var req dto.CommissionRequest
		if !web.BindJSON(c, &req) {
			return
		}
		res, err := h.svc.AdminSetCommission(c.Request.Context(), id, req.Percent, req.UseDefault)
		reply(c, http.StatusOK, "commission updated", res, err)
	})
}

// AdminFeature godoc
//
//	@Summary	Feature / un-feature a hotel (shown first in "recommended")
//	@Tags		H8. Admin · Hotels
//	@Accept		json
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id		path		string				true	"Hotel ID"	format(uuid)
//	@Param		body	body		dto.FeatureRequest	true	"Featured"
//	@Success	200		{object}	response.Body{data=dto.AdminHotelResponse}
//	@Router		/admin/hotels/{id}/featured [patch]
func (h *Handler) AdminFeature(c *gin.Context) {
	withID(c, "id", func(id uuid.UUID) {
		var req dto.FeatureRequest
		if !web.BindJSON(c, &req) {
			return
		}
		res, err := h.svc.AdminSetFeatured(c.Request.Context(), id, req.Featured)
		reply(c, http.StatusOK, "updated", res, err)
	})
}

// ================================================================== H9. admin · bookings & money

// AdminBookings godoc
//
//	@Summary	All hotel bookings (filter by hotel, status, payment, dates; q = code / guest / hotel)
//	@Tags		H9. Admin · Hotel bookings & money
//	@Produce	json
//	@Security	BearerAuth
//	@Param		query	query		dto.BookingQuery	false	"Filters"
//	@Success	200		{object}	response.Body{data=dto.BookingPage}
//	@Router		/admin/hotel-bookings [get]
func (h *Handler) AdminBookings(c *gin.Context) {
	var q dto.BookingQuery
	if !web.BindQuery(c, &q) {
		return
	}
	res, err := h.svc.AdminBookings(c.Request.Context(), q)
	reply(c, http.StatusOK, "", res, err)
}

// AdminBooking godoc
//
//	@Summary	Hotel booking details (with `integrity_ok`)
//	@Tags		H9. Admin · Hotel bookings & money
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id	path		string	true	"Booking ID"	format(uuid)
//	@Success	200	{object}	response.Body{data=dto.BookingResponse}
//	@Router		/admin/hotel-bookings/{id} [get]
func (h *Handler) AdminBooking(c *gin.Context) {
	withID(c, "id", func(id uuid.UUID) {
		res, err := h.svc.AdminBooking(c.Request.Context(), id)
		reply(c, http.StatusOK, "", res, err)
	})
}

// AdminCancel godoc
//
//	@Summary		Cancel a hotel booking (support) — optionally mark it refunded
//	@Tags			H9. Admin · Hotel bookings & money
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id		path		string					true	"Booking ID"	format(uuid)
//	@Param			body	body		dto.AdminCancelRequest	true	"Reason + refund"
//	@Success		200		{object}	response.Body{data=dto.BookingResponse}
//	@Router			/admin/hotel-bookings/{id}/cancel [post]
func (h *Handler) AdminCancel(c *gin.Context) {
	withID(c, "id", func(id uuid.UUID) {
		var req dto.AdminCancelRequest
		if !web.BindJSON(c, &req) {
			return
		}
		res, err := h.svc.AdminCancel(c.Request.Context(), web.UserID(c), id, req)
		reply(c, http.StatusOK, "booking cancelled", res, err)
	})
}

// AdminPayments godoc
//
//	@Summary	All hotel online payments (aamarPay) with `integrity_ok`
//	@Tags		H9. Admin · Hotel bookings & money
//	@Produce	json
//	@Security	BearerAuth
//	@Param		query	query		dto.PaymentQuery	false	"Filters"
//	@Success	200		{object}	response.Body{data=dto.PaymentPage}
//	@Router		/admin/hotel-transactions [get]
func (h *Handler) AdminPayments(c *gin.Context) {
	var q dto.PaymentQuery
	if !web.BindQuery(c, &q) {
		return
	}
	res, err := h.svc.AdminPayments(c.Request.Context(), q)
	reply(c, http.StatusOK, "", res, err)
}

// AdminPayment godoc
//
//	@Summary	One hotel payment with its full audit trail (initiate, callbacks, verifications)
//	@Tags		H9. Admin · Hotel bookings & money
//	@Produce	json
//	@Security	BearerAuth
//	@Param		tran_id	path		string	true	"Transaction ID (CBH…)"
//	@Success	200		{object}	response.Body{data=dto.PaymentResponse}
//	@Router		/admin/hotel-transactions/{tran_id} [get]
func (h *Handler) AdminPayment(c *gin.Context) {
	tran := c.Param("tran_id")
	if !service.TranIDPattern.MatchString(tran) {
		response.Fail(c, domain.ErrPaymentNotFound)
		return
	}
	res, err := h.svc.AdminPayment(c.Request.Context(), tran)
	reply(c, http.StatusOK, "", res, err)
}

// AdminRefunded godoc
//
//	@Summary	Mark a duplicate / mismatched payment as refunded
//	@Tags		H9. Admin · Hotel bookings & money
//	@Accept		json
//	@Produce	json
//	@Security	BearerAuth
//	@Param		tran_id	path		string				true	"Transaction ID (CBH…)"
//	@Param		body	body		dto.ReasonRequest	true	"Refund note (e.g. bKash refund reference)"
//	@Success	200		{object}	response.Body{data=dto.PaymentResponse}
//	@Router		/admin/hotel-transactions/{tran_id}/refunded [post]
func (h *Handler) AdminRefunded(c *gin.Context) {
	tran := c.Param("tran_id")
	if !service.TranIDPattern.MatchString(tran) {
		response.Fail(c, domain.ErrPaymentNotFound)
		return
	}
	var req dto.ReasonRequest
	if !web.BindJSON(c, &req) {
		return
	}
	res, err := h.svc.MarkRefunded(c.Request.Context(), web.UserID(c), tran, req.Reason)
	reply(c, http.StatusOK, "marked as refunded", res, err)
}

// AdminSettlement godoc
//
//	@Summary		What CholoBangladesh owes a hotel (eligible paid stays, gross, commission, payable)
//	@Description	Eligible = paid and checked in / completed / no-show, not yet paid out, integrity verified.
//	@Description	Bookings that fail the integrity check are listed in `blocked_booking_codes` and never paid out.
//	@Tags			H9. Admin · Hotel bookings & money
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path		string	true	"Hotel ID"	format(uuid)
//	@Success		200	{object}	response.Body{data=dto.SettlementResponse}
//	@Router			/admin/hotels/{id}/settlement [get]
func (h *Handler) AdminSettlement(c *gin.Context) {
	withID(c, "id", func(id uuid.UUID) {
		res, err := h.svc.AdminSettlement(c.Request.Context(), id)
		reply(c, http.StatusOK, "", res, err)
	})
}

// AdminCreatePayout godoc
//
//	@Summary		Record a payout to a hotel (after sending the money)
//	@Description	Settles the given `booking_ids` (or all eligible ones). The payout row is HMAC-signed.
//	@Tags			H9. Admin · Hotel bookings & money
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id		path		string					true	"Hotel ID"	format(uuid)
//	@Param			body	body		dto.CreatePayoutRequest	true	"Payout"
//	@Success		201		{object}	response.Body{data=dto.PayoutResponse}
//	@Failure		422		{object}	response.ErrorResponse	"NOTHING_TO_PAY_OUT | PAYOUT_ACCOUNT_MISSING"
//	@Failure		409		{object}	response.ErrorResponse	"INTEGRITY_CHECK_FAILED"
//	@Router			/admin/hotels/{id}/payouts [post]
func (h *Handler) AdminCreatePayout(c *gin.Context) {
	withID(c, "id", func(id uuid.UUID) {
		var req dto.CreatePayoutRequest
		if !web.BindJSON(c, &req) {
			return
		}
		res, err := h.svc.CreatePayout(c.Request.Context(), web.UserID(c), id, req)
		reply(c, http.StatusCreated, "payout recorded", res, err)
	})
}

// AdminPayouts godoc
//
//	@Summary	All payouts to hotels
//	@Tags		H9. Admin · Hotel bookings & money
//	@Produce	json
//	@Security	BearerAuth
//	@Param		query	query		dto.PayoutQuery	false	"Filters"
//	@Success	200		{object}	response.Body{data=dto.PayoutPage}
//	@Router		/admin/hotel-payouts [get]
func (h *Handler) AdminPayouts(c *gin.Context) {
	var q dto.PayoutQuery
	if !web.BindQuery(c, &q) {
		return
	}
	res, err := h.svc.AdminPayouts(c.Request.Context(), q)
	reply(c, http.StatusOK, "", res, err)
}

// AdminReviews godoc
//
//	@Summary	All hotel reviews (incl. hidden)
//	@Tags		H9. Admin · Hotel bookings & money
//	@Produce	json
//	@Security	BearerAuth
//	@Param		query	query		dto.AdminReviewQuery	false	"Filters"
//	@Success	200		{object}	response.Body{data=dto.ReviewPage}
//	@Router		/admin/hotel-reviews [get]
func (h *Handler) AdminReviews(c *gin.Context) {
	var q dto.AdminReviewQuery
	if !web.BindQuery(c, &q) {
		return
	}
	res, err := h.svc.AdminReviews(c.Request.Context(), q)
	reply(c, http.StatusOK, "", res, err)
}

// AdminReviewVisibility godoc
//
//	@Summary	Hide / show a hotel review (moderation; ratings are recalculated)
//	@Tags		H9. Admin · Hotel bookings & money
//	@Accept		json
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id		path		string					true	"Review ID"	format(uuid)
//	@Param		body	body		dto.VisibilityRequest	true	"Visible"
//	@Success	200		{object}	response.Body{data=dto.ReviewResponse}
//	@Router		/admin/hotel-reviews/{id}/visibility [patch]
func (h *Handler) AdminReviewVisibility(c *gin.Context) {
	withID(c, "id", func(id uuid.UUID) {
		var req dto.VisibilityRequest
		if !web.BindJSON(c, &req) {
			return
		}
		res, err := h.svc.AdminReviewVisibility(c.Request.Context(), id, req.Visible)
		reply(c, http.StatusOK, "updated", res, err)
	})
}

// AdminVerify godoc
//
//	@Summary		Record a phone call to the hotel about a stay (confirmed / issue)
//	@Description	"confirmed" marks the stay "Verified by CholoBangladesh" (and accepts an unanswered request on the
//	@Description	hotel's behalf); "issue" is only logged. Every call goes to the staff activity log.
//	@Tags			H9. Admin · Hotel bookings & money
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id		path		string					true	"Booking ID"	format(uuid)
//	@Param			body	body		dto.AdminVerifyRequest	true	"Call outcome"
//	@Success		200		{object}	response.Body{data=dto.BookingResponse}
//	@Router			/admin/hotel-bookings/{id}/verify [post]
func (h *Handler) AdminVerify(c *gin.Context) {
	withID(c, "id", func(id uuid.UUID) {
		var req dto.AdminVerifyRequest
		if !web.BindJSON(c, &req) {
			return
		}
		res, err := h.svc.AdminVerify(c.Request.Context(), web.UserID(c), id, req)
		reply(c, http.StatusOK, "call recorded", res, err)
	})
}
