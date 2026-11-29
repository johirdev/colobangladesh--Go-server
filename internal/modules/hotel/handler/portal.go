package handler

import (
	"net/http"

	"cholobangladesh-server/internal/modules/hotel/dto"
	"cholobangladesh-server/internal/shared/web"
	"cholobangladesh-server/pkg/response"
	"cholobangladesh-server/pkg/validation"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// ================================================================== H5. hotel portal · listing

// MyHotel godoc
//
//	@Summary		My hotel listing (everything, incl. verification status)
//	@Description	`missing` lists what still blocks verification; `can_submit` is true when it can be submitted.
//	@Tags			H5. Hotel portal · Listing
//	@Produce		json
//	@Security		BearerAuth
//	@Success		200	{object}	response.Body{data=dto.MyHotelResponse}
//	@Router			/hotel-portal/hotel [get]
func (h *Handler) MyHotel(c *gin.Context) {
	res, err := h.svc.MyHotel(c.Request.Context(), web.UserID(c))
	reply(c, http.StatusOK, "", res, err)
}

// UpdateHotel godoc
//
//	@Summary		Edit my hotel listing
//	@Description	Send only what changes. `nearby_spots` links the hotel to tourist spots (shown on the spot page).
//	@Description	`support_contacts` is the support team shown to guests. Amenities use the values from `/hotels/options`.
//	@Tags			H5. Hotel portal · Listing
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			body	body		dto.UpdateHotelRequest	true	"Changes"
//	@Success		200		{object}	response.Body{data=dto.MyHotelResponse}
//	@Failure		403		{object}	response.ErrorResponse	"HOTEL_SUSPENDED"
//	@Router			/hotel-portal/hotel [patch]
func (h *Handler) UpdateHotel(c *gin.Context) {
	var req dto.UpdateHotelRequest
	if !web.BindJSON(c, &req) {
		return
	}
	res, err := h.svc.UpdateHotel(c.Request.Context(), web.UserID(c), req)
	reply(c, http.StatusOK, "hotel updated", res, err)
}

// Submit godoc
//
//	@Summary		Submit my hotel for CholoBangladesh verification
//	@Description	Needs: description (80+ chars), district, address, map location, 3+ photos, 1+ room type with a photo,
//	@Description	trade licence number + photo, support phone. Status becomes `pending`; travellers see the hotel after approval.
//	@Tags			H5. Hotel portal · Listing
//	@Produce		json
//	@Security		BearerAuth
//	@Success		200	{object}	response.Body{data=dto.MyHotelResponse}
//	@Failure		422	{object}	response.ErrorResponse	"HOTEL_INCOMPLETE (details.missing)"
//	@Failure		409	{object}	response.ErrorResponse	"HOTEL_STATUS_CONFLICT"
//	@Router			/hotel-portal/hotel/submit [post]
func (h *Handler) Submit(c *gin.Context) {
	res, err := h.svc.SubmitForReview(c.Request.Context(), web.UserID(c))
	reply(c, http.StatusOK, "submitted for verification", res, err)
}

// UploadImages godoc
//
//	@Summary		Upload hotel photos (gallery / banner)
//	@Description	multipart: repeat `images` (JPEG/PNG/WEBP, min 400×400 — crop in the browser first), optional `captions`.
//	@Description	Max 20 photos; the first one is the banner / cover.
//	@Tags			H5. Hotel portal · Listing
//	@Accept			multipart/form-data
//	@Produce		json
//	@Security		BearerAuth
//	@Param			images		formData	file	true	"Photo (repeatable)"
//	@Param			captions	formData	string	false	"Caption per photo (repeatable)"
//	@Success		201			{object}	response.Body{data=dto.MyHotelResponse}
//	@Failure		422			{object}	response.ErrorResponse	"INVALID_IMAGE | TOO_MANY_IMAGES"
//	@Router			/hotel-portal/hotel/images [post]
func (h *Handler) UploadImages(c *gin.Context) {
	form, err := c.MultipartForm()
	if err != nil {
		response.Fail(c, validation.Field("images", "required", "send the photos as multipart/form-data"))
		return
	}
	res, err := h.svc.UploadImages(c.Request.Context(), web.UserID(c), form.File["images"], form.Value["captions"])
	reply(c, http.StatusCreated, "photos uploaded", res, err)
}

// UpdateImage godoc
//
//	@Summary	Edit a photo caption / make it the banner
//	@Tags		H5. Hotel portal · Listing
//	@Accept		json
//	@Produce	json
//	@Security	BearerAuth
//	@Param		imageId	path		string					true	"Photo ID"	format(uuid)
//	@Param		body	body		dto.UpdateImageRequest	true	"Changes"
//	@Success	200		{object}	response.Body{data=dto.MyHotelResponse}
//	@Router		/hotel-portal/hotel/images/{imageId} [patch]
func (h *Handler) UpdateImage(c *gin.Context) {
	withID(c, "imageId", func(id uuid.UUID) {
		var req dto.UpdateImageRequest
		if !web.BindJSON(c, &req) {
			return
		}
		res, err := h.svc.UpdateImage(c.Request.Context(), web.UserID(c), id, req)
		reply(c, http.StatusOK, "photo updated", res, err)
	})
}

// DeleteImage godoc
//
//	@Summary	Delete a hotel photo
//	@Tags		H5. Hotel portal · Listing
//	@Produce	json
//	@Security	BearerAuth
//	@Param		imageId	path		string	true	"Photo ID"	format(uuid)
//	@Success	200		{object}	response.Body{data=dto.MyHotelResponse}
//	@Router		/hotel-portal/hotel/images/{imageId} [delete]
func (h *Handler) DeleteImage(c *gin.Context) {
	withID(c, "imageId", func(id uuid.UUID) {
		res, err := h.svc.DeleteImage(c.Request.Context(), web.UserID(c), id)
		reply(c, http.StatusOK, "photo deleted", res, err)
	})
}

// TradeLicense godoc
//
//	@Summary		Upload the trade licence photo (private)
//	@Description	multipart `file` (JPEG/PNG/WEBP, min 600 px). Stored as a private file — only CholoBangladesh admins
//	@Description	can open it (10-minute signed link). Replaceable while the listing is a draft or was rejected.
//	@Tags			H5. Hotel portal · Listing
//	@Accept			multipart/form-data
//	@Produce		json
//	@Security		BearerAuth
//	@Param			file	formData	file	true	"Trade licence photo"
//	@Success		200		{object}	response.Body{data=dto.MyHotelResponse}
//	@Router			/hotel-portal/hotel/trade-license [put]
func (h *Handler) TradeLicense(c *gin.Context) {
	fh, err := c.FormFile("file")
	if err != nil {
		response.Fail(c, validation.Field("file", "required", "attach the trade licence photo"))
		return
	}
	res, err := h.svc.UploadTradeLicense(c.Request.Context(), web.UserID(c), fh)
	reply(c, http.StatusOK, "trade licence uploaded", res, err)
}

// PayoutAccount godoc
//
//	@Summary		Set the payout account (bank / bKash / Nagad / Rocket)
//	@Description	Where CholoBangladesh sends the hotel's earnings. The account number is encrypted (AES-256-GCM);
//	@Description	only the last 4 digits are ever shown again.
//	@Tags			H5. Hotel portal · Listing
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			body	body		dto.PayoutAccountRequest	true	"Account"
//	@Success		200		{object}	response.Body{data=dto.MyHotelResponse}
//	@Router			/hotel-portal/payout-account [put]
func (h *Handler) PayoutAccount(c *gin.Context) {
	var req dto.PayoutAccountRequest
	if !web.BindJSON(c, &req) {
		return
	}
	res, err := h.svc.SetPayoutAccount(c.Request.Context(), web.UserID(c), req)
	reply(c, http.StatusOK, "payout account saved", res, err)
}

// ================================================================== H6. rooms

// CreateRoom godoc
//
//	@Summary		Add a room type
//	@Description	Category (standard, deluxe, suite, family…), guest type (family / couple / bachelor / female_only / group),
//	@Description	capacity, nightly + optional weekend (Thu/Fri) price, number of identical rooms (`total_rooms`), services.
//	@Tags			H6. Hotel portal · Rooms
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			body	body		dto.RoomRequest	true	"Room type (name + price_per_night required)"
//	@Success		201		{object}	response.Body{data=dto.RoomResponse}
//	@Router			/hotel-portal/rooms [post]
func (h *Handler) CreateRoom(c *gin.Context) {
	var req dto.RoomRequest
	if !web.BindJSON(c, &req) {
		return
	}
	res, err := h.svc.CreateRoom(c.Request.Context(), web.UserID(c), req)
	reply(c, http.StatusCreated, "room type added", res, err)
}

// GetRoom godoc
//
//	@Summary	One of my room types
//	@Tags		H6. Hotel portal · Rooms
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id	path		string	true	"Room type ID"	format(uuid)
//	@Success	200	{object}	response.Body{data=dto.RoomResponse}
//	@Router		/hotel-portal/rooms/{id} [get]
func (h *Handler) GetRoom(c *gin.Context) {
	withID(c, "id", func(id uuid.UUID) {
		res, err := h.svc.MyRoom(c.Request.Context(), web.UserID(c), id)
		reply(c, http.StatusOK, "", res, err)
	})
}

// UpdateRoom godoc
//
//	@Summary	Edit a room type (price, capacity, inventory, active…)
//	@Tags		H6. Hotel portal · Rooms
//	@Accept		json
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id		path		string			true	"Room type ID"	format(uuid)
//	@Param		body	body		dto.RoomRequest	true	"Changes"
//	@Success	200		{object}	response.Body{data=dto.RoomResponse}
//	@Router		/hotel-portal/rooms/{id} [patch]
func (h *Handler) UpdateRoom(c *gin.Context) {
	withID(c, "id", func(id uuid.UUID) {
		var req dto.RoomRequest
		if !web.BindJSON(c, &req) {
			return
		}
		res, err := h.svc.UpdateRoom(c.Request.Context(), web.UserID(c), id, req)
		reply(c, http.StatusOK, "room type updated", res, err)
	})
}

// DeleteRoom godoc
//
//	@Summary		Delete a room type
//	@Description	Not possible while it has upcoming bookings (`ROOM_HAS_BOOKINGS`) — set `is_active: false` instead.
//	@Tags			H6. Hotel portal · Rooms
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path		string	true	"Room type ID"	format(uuid)
//	@Success		200	{object}	response.Body
//	@Router			/hotel-portal/rooms/{id} [delete]
func (h *Handler) DeleteRoom(c *gin.Context) {
	withID(c, "id", func(id uuid.UUID) {
		err := h.svc.DeleteRoom(c.Request.Context(), web.UserID(c), id)
		reply(c, http.StatusOK, "room type deleted", nil, err)
	})
}

// UploadRoomImages godoc
//
//	@Summary		Upload room photos (max 5 per room type)
//	@Description	multipart: repeat `images` (cropped in the browser, min 400×400).
//	@Tags			H6. Hotel portal · Rooms
//	@Accept			multipart/form-data
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id		path		string	true	"Room type ID"	format(uuid)
//	@Param			images	formData	file	true	"Photo (repeatable)"
//	@Success		201		{object}	response.Body{data=dto.RoomResponse}
//	@Router			/hotel-portal/rooms/{id}/images [post]
func (h *Handler) UploadRoomImages(c *gin.Context) {
	withID(c, "id", func(id uuid.UUID) {
		form, err := c.MultipartForm()
		if err != nil {
			response.Fail(c, validation.Field("images", "required", "send the photos as multipart/form-data"))
			return
		}
		res, err := h.svc.UploadRoomImages(c.Request.Context(), web.UserID(c), id, form.File["images"])
		reply(c, http.StatusCreated, "photos uploaded", res, err)
	})
}

// DeleteRoomImage godoc
//
//	@Summary	Delete a room photo
//	@Tags		H6. Hotel portal · Rooms
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id		path		string	true	"Room type ID"	format(uuid)
//	@Param		imageId	path		string	true	"Photo ID"		format(uuid)
//	@Success	200		{object}	response.Body{data=dto.RoomResponse}
//	@Router		/hotel-portal/rooms/{id}/images/{imageId} [delete]
func (h *Handler) DeleteRoomImage(c *gin.Context) {
	withID(c, "id", func(id uuid.UUID) {
		withID(c, "imageId", func(img uuid.UUID) {
			res, err := h.svc.DeleteRoomImage(c.Request.Context(), web.UserID(c), id, img)
			reply(c, http.StatusOK, "photo deleted", res, err)
		})
	})
}

// ================================================================== H7. dashboard & bookings

// Dashboard godoc
//
//	@Summary		Hotel dashboard
//	@Description	Bookings, today's arrivals, in-house guests, revenue, CholoBangladesh commission, earnings,
//	@Description	paid out vs pending payout, occupancy this month and the last 6 months.
//	@Tags			H7. Hotel portal · Bookings & money
//	@Produce		json
//	@Security		BearerAuth
//	@Success		200	{object}	response.Body{data=dto.DashboardResponse}
//	@Router			/hotel-portal/dashboard [get]
func (h *Handler) Dashboard(c *gin.Context) {
	res, err := h.svc.Dashboard(c.Request.Context(), web.UserID(c))
	reply(c, http.StatusOK, "", res, err)
}

// HotelBookings godoc
//
//	@Summary	Bookings of my hotel
//	@Tags		H7. Hotel portal · Bookings & money
//	@Produce	json
//	@Security	BearerAuth
//	@Param		query	query		dto.BookingQuery	false	"Filters (status, dates, q = code / guest / phone)"
//	@Success	200		{object}	response.Body{data=dto.BookingPage}
//	@Router		/hotel-portal/bookings [get]
func (h *Handler) HotelBookings(c *gin.Context) {
	var q dto.BookingQuery
	if !web.BindQuery(c, &q) {
		return
	}
	res, err := h.svc.HotelBookings(c.Request.Context(), web.UserID(c), q)
	reply(c, http.StatusOK, "", res, err)
}

// HotelBooking godoc
//
//	@Summary	One booking of my hotel (guest, money split, front-desk actions)
//	@Tags		H7. Hotel portal · Bookings & money
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id	path		string	true	"Booking ID"	format(uuid)
//	@Success	200	{object}	response.Body{data=dto.BookingResponse}
//	@Router		/hotel-portal/bookings/{id} [get]
func (h *Handler) HotelBooking(c *gin.Context) {
	withID(c, "id", func(id uuid.UUID) {
		res, err := h.svc.HotelBooking(c.Request.Context(), web.UserID(c), id)
		reply(c, http.StatusOK, "", res, err)
	})
}

// HotelAction godoc
//
//	@Summary		Confirm / decline a request, or front desk: check-in / check-out / no-show
//	@Description	`accept` / `reject` answer a booking REQUEST (status `requested`, within 24 h; optional JSON `{"reason": "…"}`).
//	@Description	After `accept` the guest has 24 h to pay (`pending_payment`). Front desk (paid bookings only): `check-in` and
//	@Description	`no-show` on/after the check-in date; `check-out` after check-in.
//	@Tags			H7. Hotel portal · Bookings & money
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id		path		string	true	"Booking ID"	format(uuid)
//	@Param			action	path		string						true	"accept | reject | check-in | check-out | no-show"
//	@Param			body	body		dto.OptionalReasonRequest	false	"Reason (accept / reject)"
//	@Success		200		{object}	response.Body{data=dto.BookingResponse}
//	@Failure		409		{object}	response.ErrorResponse	"HOTEL_BOOKING_STATUS_CONFLICT | TOO_EARLY | REQUEST_EXPIRED"
//	@Router			/hotel-portal/bookings/{id}/{action} [post]
func (h *Handler) HotelAction(c *gin.Context) {
	withID(c, "id", func(id uuid.UUID) {
		if a := c.Param("action"); a == "accept" || a == "reject" {
			var req dto.OptionalReasonRequest
			_ = c.ShouldBindJSON(&req)
			res, err := h.svc.HotelDecide(c.Request.Context(), web.UserID(c), id, a == "accept", req.Reason)
			reply(c, http.StatusOK, "booking request "+a+"ed", res, err)
			return
		}
		res, err := h.svc.HotelAction(c.Request.Context(), web.UserID(c), id, c.Param("action"))
		reply(c, http.StatusOK, "booking updated", res, err)
	})
}

// MyPayouts godoc
//
//	@Summary	Payouts CholoBangladesh sent to my hotel
//	@Tags		H7. Hotel portal · Bookings & money
//	@Produce	json
//	@Security	BearerAuth
//	@Param		query	query		dto.PayoutQuery	false	"Paging"
//	@Success	200		{object}	response.Body{data=dto.PayoutPage}
//	@Router		/hotel-portal/payouts [get]
func (h *Handler) MyPayouts(c *gin.Context) {
	var q dto.PayoutQuery
	if !web.BindQuery(c, &q) {
		return
	}
	res, err := h.svc.MyPayouts(c.Request.Context(), web.UserID(c), q)
	reply(c, http.StatusOK, "", res, err)
}

// MySettlement godoc
//
//	@Summary	What CholoBangladesh owes my hotel right now (earned, not yet paid out)
//	@Tags		H7. Hotel portal · Bookings & money
//	@Produce	json
//	@Security	BearerAuth
//	@Success	200	{object}	response.Body{data=dto.SettlementResponse}
//	@Router		/hotel-portal/settlement [get]
func (h *Handler) MySettlement(c *gin.Context) {
	res, err := h.svc.MySettlement(c.Request.Context(), web.UserID(c))
	reply(c, http.StatusOK, "", res, err)
}

// HotelReviews godoc
//
//	@Summary	Reviews of my hotel
//	@Tags		H7. Hotel portal · Bookings & money
//	@Produce	json
//	@Security	BearerAuth
//	@Param		query	query		dto.ReviewQuery	false	"Paging"
//	@Success	200		{object}	response.Body{data=dto.ReviewList}
//	@Router		/hotel-portal/reviews [get]
func (h *Handler) HotelReviews(c *gin.Context) {
	var q dto.ReviewQuery
	if !web.BindQuery(c, &q) {
		return
	}
	res, err := h.svc.MyReviews(c.Request.Context(), web.UserID(c), q)
	reply(c, http.StatusOK, "", res, err)
}

// ReplyReview godoc
//
//	@Summary	Reply to a guest review (once)
//	@Tags		H7. Hotel portal · Bookings & money
//	@Accept		json
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id		path		string				true	"Review ID"	format(uuid)
//	@Param		body	body		dto.ReplyRequest	true	"Reply"
//	@Success	200		{object}	response.Body{data=dto.ReviewResponse}
//	@Failure	409		{object}	response.ErrorResponse	"ALREADY_REPLIED"
//	@Router		/hotel-portal/reviews/{id}/reply [post]
func (h *Handler) ReplyReview(c *gin.Context) {
	withID(c, "id", func(id uuid.UUID) {
		var req dto.ReplyRequest
		if !web.BindJSON(c, &req) {
			return
		}
		res, err := h.svc.ReplyReview(c.Request.Context(), web.UserID(c), id, req.Reply)
		reply(c, http.StatusOK, "reply posted", res, err)
	})
}

// Cover godoc
//
//	@Summary		Upload / change the hotel cover (banner) photo
//	@Description	multipart `image` (JPEG/PNG/WEBP, min 400 px — crop it wide in the browser first). The photo is added
//	@Description	to the gallery and becomes the first photo: the banner on the hotel page, the search card and the dashboard.
//	@Tags			H5. Hotel portal · Listing
//	@Accept			multipart/form-data
//	@Produce		json
//	@Security		BearerAuth
//	@Param			image	formData	file	true	"Cover photo"
//	@Success		200		{object}	response.Body{data=dto.MyHotelResponse}
//	@Failure		422		{object}	response.ErrorResponse	"INVALID_IMAGE | TOO_MANY_IMAGES"
//	@Router			/hotel-portal/hotel/cover [put]
func (h *Handler) Cover(c *gin.Context) {
	fh, err := c.FormFile("image")
	if err != nil {
		response.Fail(c, validation.Field("image", "required", "attach the cover photo"))
		return
	}
	res, err := h.svc.SetCover(c.Request.Context(), web.UserID(c), fh)
	reply(c, http.StatusOK, "cover photo updated", res, err)
}
