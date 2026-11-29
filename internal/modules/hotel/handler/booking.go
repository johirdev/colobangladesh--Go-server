package handler

import (
	"net/http"
	"strings"

	"cholobangladesh-server/internal/modules/hotel/domain"
	"cholobangladesh-server/internal/modules/hotel/dto"
	"cholobangladesh-server/internal/modules/hotel/service"
	"cholobangladesh-server/internal/shared/web"
	"cholobangladesh-server/pkg/listing"
	"cholobangladesh-server/pkg/response"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// ================================================================== H3. tourist bookings

// Create godoc
//
//	@Summary		Book hotel rooms (tourist)
//	@Description	The server prices the stay from the room's nightly rates and holds the rooms for **30 minutes**
//	@Description	(`status = pending_payment`). Pay with `POST /hotel-bookings/{id}/pay`; unpaid holds expire automatically.
//	@Description	Guests per room are limited by the room type (`max_adults`, `max_children`).
//	@Tags			H3. Hotel bookings · Tourist
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			body	body		dto.CreateBookingRequest	true	"Stay"
//	@Success		201		{object}	response.Body{data=dto.BookingResponse}
//	@Failure		409		{object}	response.ErrorResponse	"ROOMS_NOT_AVAILABLE"
//	@Failure		422		{object}	response.ErrorResponse	"INVALID_STAY_DATES | TOO_MANY_GUESTS | HOTEL_NOT_BOOKABLE"
//	@Router			/hotel-bookings [post]
func (h *Handler) CreateBooking(c *gin.Context) {
	var req dto.CreateBookingRequest
	if !web.BindJSON(c, &req) {
		return
	}
	res, err := h.svc.Create(c.Request.Context(), web.UserID(c), req)
	reply(c, http.StatusCreated, "rooms held for 30 minutes — complete the payment to confirm", res, err)
}

// MyBookings godoc
//
//	@Summary	My hotel bookings (tourist)
//	@Tags		H3. Hotel bookings · Tourist
//	@Produce	json
//	@Security	BearerAuth
//	@Param		query	query		dto.BookingQuery	false	"Filters"
//	@Success	200		{object}	response.Body{data=dto.BookingPage}
//	@Router		/hotel-bookings/me [get]
func (h *Handler) MyBookings(c *gin.Context) {
	var q dto.BookingQuery
	if !web.BindQuery(c, &q) {
		return
	}
	res, err := h.svc.ListMine(c.Request.Context(), web.UserID(c), q)
	reply(c, http.StatusOK, "", res, err)
}

// MyBooking godoc
//
//	@Summary		One of my hotel bookings
//	@Description	`can_pay`, `can_cancel`, `can_review` tell the UI which buttons to show. Hotel contact appears after payment.
//	@Tags			H3. Hotel bookings · Tourist
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path		string	true	"Booking ID"	format(uuid)
//	@Success		200	{object}	response.Body{data=dto.BookingResponse}
//	@Failure		404	{object}	response.ErrorResponse	"HOTEL_BOOKING_NOT_FOUND"
//	@Router			/hotel-bookings/{id} [get]
func (h *Handler) MyBooking(c *gin.Context) {
	withID(c, "id", func(id uuid.UUID) {
		res, err := h.svc.GetMine(c.Request.Context(), web.UserID(c), id)
		reply(c, http.StatusOK, "", res, err)
	})
}

// CancelBooking godoc
//
//	@Summary		Cancel an unpaid booking (releases the rooms)
//	@Description	Paid bookings are cancelled (and refunded) by CholoBangladesh support: `PAID_BOOKING_CANCEL`.
//	@Tags			H3. Hotel bookings · Tourist
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path		string	true	"Booking ID"	format(uuid)
//	@Success		200	{object}	response.Body{data=dto.BookingResponse}
//	@Failure		409	{object}	response.ErrorResponse	"PAID_BOOKING_CANCEL | HOTEL_BOOKING_STATUS_CONFLICT"
//	@Router			/hotel-bookings/{id}/cancel [post]
func (h *Handler) CancelBooking(c *gin.Context) {
	withID(c, "id", func(id uuid.UUID) {
		res, err := h.svc.CancelMine(c.Request.Context(), web.UserID(c), id)
		reply(c, http.StatusOK, "booking cancelled", res, err)
	})
}

// Pay godoc
//
//	@Summary		Pay a booking online (aamarPay: bKash, Nagad, Rocket, cards)
//	@Description	Returns `payment_url` — redirect the browser there. The money goes to CholoBangladesh; the hotel
//	@Description	receives its share (total − commission) as a payout. The result is verified server-to-server.
//	@Tags			H3. Hotel bookings · Tourist
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path		string	true	"Booking ID"	format(uuid)
//	@Success		201	{object}	response.Body{data=dto.PayOnlineResponse}
//	@Failure		409	{object}	response.ErrorResponse	"BOOKING_NOT_PAYABLE | ROOMS_NOT_AVAILABLE | INTEGRITY_CHECK_FAILED"
//	@Failure		502	{object}	response.ErrorResponse	"PAYMENT_GATEWAY_ERROR"
//	@Failure		503	{object}	response.ErrorResponse	"PAYMENT_GATEWAY_DISABLED"
//	@Router			/hotel-bookings/{id}/pay [post]
func (h *Handler) Pay(c *gin.Context) {
	withID(c, "id", func(id uuid.UUID) {
		res, err := h.svc.PayOnline(c.Request.Context(), web.UserID(c), id, c.ClientIP())
		reply(c, http.StatusCreated, "redirect to the payment page", res, err)
	})
}

// BookingPayments godoc
//
//	@Summary	Payment attempts of a booking (tourist, hotel, admin)
//	@Tags		H3. Hotel bookings · Tourist
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id	path		string	true	"Booking ID"	format(uuid)
//	@Success	200	{object}	response.Body{data=[]dto.PaymentResponse}
//	@Router		/hotel-bookings/{id}/payments [get]
func (h *Handler) BookingPayments(c *gin.Context) {
	withID(c, "id", func(id uuid.UUID) {
		res, err := h.svc.BookingPayments(c.Request.Context(), web.UserID(c), web.Role(c), id)
		reply(c, http.StatusOK, "", res, err)
	})
}

// GatewayReturn godoc
//
//	@Summary		aamarPay return URL (browser redirect — not for API clients)
//	@Description	Nothing posted here is trusted: the API re-checks the transaction with aamarPay and 303-redirects
//	@Description	to `/account/hotel-bookings/{id}?payment=success|failed|cancelled|pending`.
//	@Tags			H3. Hotel bookings · Tourist
//	@Param			tran_id	query	string	true	"Our transaction ID (CBH…)"
//	@Param			result	query	string	true	"success | fail | cancel"
//	@Success		303
//	@Router			/hotel-payments/aamarpay/return [post]
func (h *Handler) GatewayReturn(c *gin.Context) {
	_ = c.Request.ParseForm()
	form := map[string]string{}
	for _, k := range []string{"pay_status", "mer_txnid", "pg_txnid", "amount", "currency", "card_type", "pay_time",
		"bank_txn", "status_code", "reason"} {
		if v := c.Request.PostForm.Get(k); v != "" {
			if len(v) > 200 {
				v = v[:200]
			}
			form[k] = v
		}
	}
	tran := strings.TrimSpace(c.Query("tran_id"))
	if tran == "" {
		tran = strings.TrimSpace(c.Request.PostForm.Get("mer_txnid"))
	}
	c.Header("Cache-Control", "no-store")
	c.Redirect(http.StatusSeeOther, h.svc.GatewayReturn(c.Request.Context(), tran, c.Query("result"), form, c.ClientIP()))
}

// CheckPayment godoc
//
//	@Summary		Re-check an online payment (payer or admin)
//	@Description	Asks aamarPay again (e.g. the tab was closed before returning). Safe to repeat.
//	@Tags			H3. Hotel bookings · Tourist
//	@Produce		json
//	@Security		BearerAuth
//	@Param			tran_id	path		string	true	"Transaction ID (CBH…)"
//	@Success		200		{object}	response.Body{data=dto.PaymentResponse}
//	@Failure		404		{object}	response.ErrorResponse	"PAYMENT_NOT_FOUND"
//	@Router			/hotel-payments/{tran_id}/verify [post]
func (h *Handler) CheckPayment(c *gin.Context) {
	tran := c.Param("tran_id")
	if !service.TranIDPattern.MatchString(tran) {
		response.Fail(c, domain.ErrPaymentNotFound)
		return
	}
	res, err := h.svc.CheckTransaction(c.Request.Context(), web.UserID(c), web.Role(c), tran)
	reply(c, http.StatusOK, "", res, err)
}

// ================================================================== H4. reviews

// CreateReview godoc
//
//	@Summary		Review my stay (multipart, photos optional)
//	@Description	After check-in of a paid stay, once. `rating` 1–5 in 0.5 steps (e.g. 4.5), `comment` 10–3000 chars,
//	@Description	optional `title` and up to 5 `images`. The review can be **edited for 48 hours**, then it is locked.
//	@Tags			H4. Hotel reviews
//	@Accept			multipart/form-data
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id		path		string	true	"Booking ID"	format(uuid)
//	@Param			rating	formData	number	true	"1–5, step 0.5"
//	@Param			title	formData	string	false	"Short title"
//	@Param			comment	formData	string	true	"Your experience"
//	@Param			images	formData	file	false	"Photo (repeatable, max 5)"
//	@Success		201		{object}	response.Body{data=dto.ReviewResponse}
//	@Failure		409		{object}	response.ErrorResponse	"STAY_NOT_FINISHED | ALREADY_REVIEWED"
//	@Failure		422		{object}	response.ErrorResponse	"INVALID_RATING | TOO_MANY_IMAGES | INVALID_IMAGE"
//	@Router			/hotel-bookings/{id}/review [post]
func (h *Handler) CreateReview(c *gin.Context) {
	withID(c, "id", func(id uuid.UUID) {
		in := service.ReviewInput{Rating: c.PostForm("rating"), Title: c.PostForm("title"), Comment: c.PostForm("comment")}
		if form, err := c.MultipartForm(); err == nil {
			in.Images = form.File["images"]
		}
		res, err := h.svc.CreateReview(c.Request.Context(), web.UserID(c), id, in)
		reply(c, http.StatusCreated, "thank you for your review", res, err)
	})
}

// MyBookingReview godoc
//
//	@Summary	My review of one stay
//	@Tags		H4. Hotel reviews
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id	path		string	true	"Booking ID"	format(uuid)
//	@Success	200	{object}	response.Body{data=dto.ReviewResponse}
//	@Failure	404	{object}	response.ErrorResponse	"REVIEW_NOT_FOUND"
//	@Router		/hotel-bookings/{id}/review [get]
func (h *Handler) MyBookingReview(c *gin.Context) {
	withID(c, "id", func(id uuid.UUID) {
		res, err := h.svc.MyReviewForBooking(c.Request.Context(), web.UserID(c), id)
		reply(c, http.StatusOK, "", res, err)
	})
}

// EditReview godoc
//
//	@Summary		Edit my review (within 48 hours)
//	@Description	multipart: any of `rating`, `title`, `comment`, new `images`, and `remove_image_ids` (repeatable).
//	@Description	After 48 hours: `REVIEW_EDIT_WINDOW_CLOSED`.
//	@Tags			H4. Hotel reviews
//	@Accept			multipart/form-data
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id					path		string	true	"Review ID"	format(uuid)
//	@Param			rating				formData	number	false	"1–5, step 0.5"
//	@Param			title				formData	string	false	"Title"
//	@Param			comment				formData	string	false	"Comment"
//	@Param			images				formData	file	false	"New photo (repeatable)"
//	@Param			remove_image_ids	formData	string	false	"Photo id to delete (repeatable)"
//	@Success		200					{object}	response.Body{data=dto.ReviewResponse}
//	@Failure		409					{object}	response.ErrorResponse	"REVIEW_EDIT_WINDOW_CLOSED"
//	@Router			/hotel-reviews/{id} [put]
func (h *Handler) EditReview(c *gin.Context) {
	withID(c, "id", func(id uuid.UUID) {
		in := service.ReviewInput{Rating: c.PostForm("rating"), Title: c.PostForm("title"), Comment: c.PostForm("comment")}
		if form, err := c.MultipartForm(); err == nil {
			in.Images = form.File["images"]
			in.RemoveImages = form.Value["remove_image_ids"]
		}
		res, err := h.svc.EditReview(c.Request.Context(), web.UserID(c), id, in)
		reply(c, http.StatusOK, "review updated", res, err)
	})
}

// MyReviews godoc
//
//	@Summary	Hotel reviews I wrote
//	@Tags		H4. Hotel reviews
//	@Produce	json
//	@Security	BearerAuth
//	@Param		query	query		listing.Params	false	"Paging"
//	@Success	200		{object}	response.Body{data=dto.ReviewPage}
//	@Router		/hotel-reviews/me [get]
func (h *Handler) MyReviews(c *gin.Context) {
	var p listing.Params
	if !web.BindQuery(c, &p) {
		return
	}
	res, err := h.svc.MyHotelReviews(c.Request.Context(), web.UserID(c), p)
	reply(c, http.StatusOK, "", res, err)
}
