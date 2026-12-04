// Package handler is the HTTP layer of the direct-message module (with swagger annotations).
package handler

import (
	"net/http"

	"cholobangladesh-server/internal/modules/chat/dto"
	"cholobangladesh-server/internal/modules/chat/service"
	"cholobangladesh-server/internal/shared/web"
	"cholobangladesh-server/pkg/response"

	"github.com/gin-gonic/gin"
)

type Handler struct{ svc *service.Service }

func New(svc *service.Service) *Handler { return &Handler{svc: svc} }

func reply(c *gin.Context, status int, msg string, data any, err error) {
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OK(c, status, msg, data)
}

// Start godoc
//
//	@Summary		Start a peer chat (message by @username)
//	@Description	Peer chats only: a traveller writes to another traveller, a guide to another guide. A traveller
//	@Description	and a guide talk ONLY in the booking chat (`/bookings/{id}/messages`), which opens once the booking
//	@Description	is paid — trying to start one here returns 403 CANNOT_MESSAGE. Pass the person in `to`.
//	@Description	Creates the conversation the first time (race-safe), then reuses it. Whoever starts can send
//	@Description	5 messages until the other side replies. Both sides receive `dm:new` over Socket.IO.
//	@Tags			20. Messages
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			body	body		dto.StartRequest	true	"Guide + first message"
//	@Success		201		{object}	response.Body{data=dto.StartResponse}
//	@Failure		403		{object}	response.ErrorResponse	"CANNOT_MESSAGE (traveller ↔ guide, or admin)"
//	@Failure		404		{object}	response.ErrorResponse	"USER_NOT_FOUND"
//	@Failure		422		{object}	response.ErrorResponse	"CANNOT_MESSAGE_SELF | EMPTY_MESSAGE"
//	@Router			/conversations [post]
func (h *Handler) Start(c *gin.Context) {
	var req dto.StartRequest
	if !web.BindJSON(c, &req) {
		return
	}
	res, err := h.svc.Start(c.Request.Context(), web.UserID(c), web.Role(c), req)
	reply(c, http.StatusCreated, "message sent", res, err)
}

// List godoc
//
//	@Summary	My conversations (inbox)
//	@Tags		20. Messages
//	@Produce	json
//	@Security	BearerAuth
//	@Param		query	query		dto.ConversationQuery	false	"Filters"
//	@Success	200		{object}	response.Body{data=dto.ConversationPage}
//	@Router		/conversations [get]
func (h *Handler) List(c *gin.Context) {
	var q dto.ConversationQuery
	if !web.BindQuery(c, &q) {
		return
	}
	res, err := h.svc.List(c.Request.Context(), web.UserID(c), q)
	reply(c, http.StatusOK, "", res, err)
}

// Unread godoc
//
//	@Summary	Unread direct messages (badge)
//	@Tags		20. Messages
//	@Produce	json
//	@Security	BearerAuth
//	@Success	200	{object}	response.Body{data=dto.DMUnread}
//	@Router		/conversations/unread [get]
func (h *Handler) Unread(c *gin.Context) {
	res, err := h.svc.Unread(c.Request.Context(), web.UserID(c))
	reply(c, http.StatusOK, "", res, err)
}

// With godoc
//
//	@Summary		My peer conversation with someone
//	@Description	`data` is null when the two have no peer chat yet (path name kept for compatibility).
//	@Tags			20. Messages
//	@Produce		json
//	@Security		BearerAuth
//	@Param			guideId	path		string	true	"Guide (user) ID"	format(uuid)
//	@Success		200		{object}	response.Body{data=dto.Conversation}
//	@Router			/conversations/with/{guideId} [get]
func (h *Handler) With(c *gin.Context) {
	id, ok := web.UUIDParam(c, "guideId")
	if !ok {
		return
	}
	res, err := h.svc.With(c.Request.Context(), web.UserID(c), web.Role(c), id)
	reply(c, http.StatusOK, "", res, err)
}

// Get godoc
//
//	@Summary	One conversation
//	@Tags		20. Messages
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id	path		string	true	"Conversation ID"	format(uuid)
//	@Success	200	{object}	response.Body{data=dto.Conversation}
//	@Failure	404	{object}	response.ErrorResponse	"CONVERSATION_NOT_FOUND"
//	@Router		/conversations/{id} [get]
func (h *Handler) Get(c *gin.Context) {
	id, ok := web.UUIDParam(c, "id")
	if !ok {
		return
	}
	res, err := h.svc.Get(c.Request.Context(), web.UserID(c), id)
	reply(c, http.StatusOK, "", res, err)
}

// Messages godoc
//
//	@Summary		Messages of a conversation
//	@Description	Oldest → newest. Without `before` it is the newest page and marks the conversation read.
//	@Tags			20. Messages
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id		path		string				true	"Conversation ID"	format(uuid)
//	@Param			query	query		dto.DMQuery	false	"Paging"
//	@Success		200		{object}	response.Body{data=[]dto.DMMessage}
//	@Router			/conversations/{id}/messages [get]
func (h *Handler) Messages(c *gin.Context) {
	id, ok := web.UUIDParam(c, "id")
	if !ok {
		return
	}
	var q dto.DMQuery
	if !web.BindQuery(c, &q) {
		return
	}
	res, err := h.svc.Messages(c.Request.Context(), web.UserID(c), id, q)
	reply(c, http.StatusOK, "", res, err)
}

// Send godoc
//
//	@Summary		Send a message
//	@Description	Plain text (`body`, no HTML / script markup). Tour cards (`gig_id`) are not allowed in peer chats.
//	@Tags			20. Messages
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id		path		string			true	"Conversation ID"	format(uuid)
//	@Param			body	body		dto.SendRequest	true	"Message"
//	@Success		201		{object}	response.Body{data=dto.DMMessage}
//	@Failure		422		{object}	response.ErrorResponse	"EMPTY_MESSAGE | GIG_NOT_SHAREABLE"
//	@Failure		429		{object}	response.ErrorResponse	"WAIT_FOR_REPLY"
//	@Failure		403		{object}	response.ErrorResponse	"CONVERSATION_BLOCKED"
//	@Router			/conversations/{id}/messages [post]
func (h *Handler) Send(c *gin.Context) {
	id, ok := web.UUIDParam(c, "id")
	if !ok {
		return
	}
	var req dto.SendRequest
	if !web.BindJSON(c, &req) {
		return
	}
	res, err := h.svc.Send(c.Request.Context(), web.UserID(c), id, req)
	reply(c, http.StatusCreated, "", res, err)
}

// Edit godoc
//
//	@Summary		Edit my message
//	@Description	Own text messages only, up to 15 minutes after sending. Contact details are hidden again
//	@Description	until a booking is accepted. Both sides receive `dm:edited` (the full message).
//	@Tags			20. Messages
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id			path		string				true	"Conversation ID"	format(uuid)
//	@Param			messageId	path		string				true	"Message ID"		format(uuid)
//	@Param			body		body		dto.EditRequest	true	"New text"
//	@Success		200			{object}	response.Body{data=dto.DMMessage}
//	@Failure		403			{object}	response.ErrorResponse	"NOT_YOUR_MESSAGE | CONVERSATION_BLOCKED"
//	@Failure		404			{object}	response.ErrorResponse	"MESSAGE_NOT_FOUND"
//	@Failure		422			{object}	response.ErrorResponse	"EMPTY_MESSAGE | MESSAGE_NOT_EDITABLE | EDIT_WINDOW_OVER"
//	@Router			/conversations/{id}/messages/{messageId} [patch]
func (h *Handler) Edit(c *gin.Context) {
	id, ok := web.UUIDParam(c, "id")
	if !ok {
		return
	}
	mid, ok := web.UUIDParam(c, "messageId")
	if !ok {
		return
	}
	var req dto.EditRequest
	if !web.BindJSON(c, &req) {
		return
	}
	res, err := h.svc.Edit(c.Request.Context(), web.UserID(c), id, mid, req)
	reply(c, http.StatusOK, "message edited", res, err)
}

// React godoc
//
//	@Summary		React to a message
//	@Description	One reaction per person per message (👍 ❤️ 😂 😮 😢 🙏); sending another replaces it.
//	@Description	Both sides receive `dm:reaction`.
//	@Tags			20. Messages
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id			path		string				true	"Conversation ID"	format(uuid)
//	@Param			messageId	path		string				true	"Message ID"		format(uuid)
//	@Param			body		body		dto.ReactRequest	true	"Emoji"
//	@Success		200			{object}	response.Body{data=dto.ReactionUpdate}
//	@Failure		403			{object}	response.ErrorResponse	"CONVERSATION_BLOCKED"
//	@Failure		404			{object}	response.ErrorResponse	"MESSAGE_NOT_FOUND"
//	@Failure		422			{object}	response.ErrorResponse	"INVALID_REACTION"
//	@Router			/conversations/{id}/messages/{messageId}/reaction [put]
func (h *Handler) React(c *gin.Context) {
	id, ok := web.UUIDParam(c, "id")
	if !ok {
		return
	}
	mid, ok := web.UUIDParam(c, "messageId")
	if !ok {
		return
	}
	var req dto.ReactRequest
	if !web.BindJSON(c, &req) {
		return
	}
	res, err := h.svc.React(c.Request.Context(), web.UserID(c), id, mid, req.Emoji)
	reply(c, http.StatusOK, "", res, err)
}

// Unreact godoc
//
//	@Summary	Remove my reaction from a message
//	@Tags		20. Messages
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id			path		string	true	"Conversation ID"	format(uuid)
//	@Param		messageId	path		string	true	"Message ID"		format(uuid)
//	@Success	200			{object}	response.Body{data=dto.ReactionUpdate}
//	@Router		/conversations/{id}/messages/{messageId}/reaction [delete]
func (h *Handler) Unreact(c *gin.Context) {
	id, ok := web.UUIDParam(c, "id")
	if !ok {
		return
	}
	mid, ok := web.UUIDParam(c, "messageId")
	if !ok {
		return
	}
	res, err := h.svc.React(c.Request.Context(), web.UserID(c), id, mid, "")
	reply(c, http.StatusOK, "", res, err)
}

// People godoc
//
//	@Summary		Find someone to message (@username, phone or e-mail)
//	@Description	Travellers find travellers (by @username, exact BD mobile number or exact e-mail); guides find guides (also
//	@Description	by name). Usernames need at least 2 characters; phone / e-mail lookups are capped at 30 per hour.
//	@Description	Exact username first. The phone / e-mail is never returned. `conversation_id` is set when you already chat.
//	@Tags			20. Messages
//	@Produce		json
//	@Security		BearerAuth
//	@Param			query	query		dto.PeopleQuery	true	"Search"
//	@Success		200		{object}	response.Body{data=[]dto.PersonHit}
//	@Router			/conversations/people [get]
func (h *Handler) People(c *gin.Context) {
	var q dto.PeopleQuery
	if !web.BindQuery(c, &q) {
		return
	}
	res, err := h.svc.People(c.Request.Context(), web.UserID(c), web.Role(c), q)
	reply(c, http.StatusOK, "", res, err)
}

// PersonProfile godoc
//
//	@Summary		Someone's public profile
//	@Description	Used by chat headers (direct and booking chat). Guides are public; a traveller's profile is
//	@Description	visible to people they chat or have a booking with. Another traveller who has not chatted with
//	@Description	them yet (new chat found by @username) gets only the basic card: name, photo, @username, presence.
//	@Description	Anyone else gets 404. Never contact details, date of birth or gender.
//	@Tags			20. Messages
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path		string	true	"User ID"	format(uuid)
//	@Success		200	{object}	response.Body{data=dto.Profile}
//	@Failure		404	{object}	response.ErrorResponse	"USER_NOT_FOUND"
//	@Router			/people/{id} [get]
func (h *Handler) PersonProfile(c *gin.Context) {
	id, ok := web.UUIDParam(c, "id")
	if !ok {
		return
	}
	res, err := h.svc.PersonProfile(c.Request.Context(), web.UserID(c), web.Role(c), id)
	reply(c, http.StatusOK, "", res, err)
}

// Profile godoc
//
//	@Summary		The other person's profile (from the chat header)
//	@Description	Public profile of the person you are chatting with: name, photo, bio, city / country,
//	@Description	verified badges, member since, trips and reviews, tours together. Only participants of the
//	@Description	conversation can see it; phone, e-mail, WhatsApp, date of birth and gender are never included.
//	@Tags			20. Messages
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path		string	true	"Conversation ID"	format(uuid)
//	@Success		200	{object}	response.Body{data=dto.Profile}
//	@Failure		404	{object}	response.ErrorResponse	"CONVERSATION_NOT_FOUND"
//	@Router			/conversations/{id}/profile [get]
func (h *Handler) Profile(c *gin.Context) {
	id, ok := web.UUIDParam(c, "id")
	if !ok {
		return
	}
	res, err := h.svc.Profile(c.Request.Context(), web.UserID(c), id)
	reply(c, http.StatusOK, "", res, err)
}

// Delete godoc
//
//	@Summary		Delete conversations (for me)
//	@Description	Removes one or many conversations (up to 100) from MY inbox — travellers and guides alike.
//	@Description	The other person keeps the full history. If they write again, the conversation comes back
//	@Description	showing only the new messages. Ids you don't take part in are ignored.
//	@Tags			20. Messages
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			body	body		dto.DeleteRequest	true	"Conversation ids"
//	@Success		200		{object}	response.Body{data=dto.DeleteResponse}
//	@Router			/conversations/delete [post]
func (h *Handler) Delete(c *gin.Context) {
	var req dto.DeleteRequest
	if !web.BindJSON(c, &req) {
		return
	}
	res, err := h.svc.Delete(c.Request.Context(), web.UserID(c), req)
	reply(c, http.StatusOK, "conversations deleted", res, err)
}

// Read godoc
//
//	@Summary	Mark a conversation read
//	@Tags		20. Messages
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id	path		string	true	"Conversation ID"	format(uuid)
//	@Success	200	{object}	response.Body
//	@Router		/conversations/{id}/read [post]
func (h *Handler) Read(c *gin.Context) {
	id, ok := web.UUIDParam(c, "id")
	if !ok {
		return
	}
	reply(c, http.StatusOK, "marked read", nil, h.svc.MarkRead(c.Request.Context(), web.UserID(c), id))
}

// GuideStatus godoc
//
//	@Summary		Guide online status & responsiveness (public)
//	@Description	Live: online / last seen, average first-reply time and response rate (last 90 days),
//	@Description	date of the last completed tour. Shown on the guide profile next to "Contact me".
//	@Tags			20. Messages
//	@Produce		json
//	@Param			id	path		string	true	"Guide (user) ID"	format(uuid)
//	@Success		200	{object}	response.Body{data=dto.GuideStatus}
//	@Failure		404	{object}	response.ErrorResponse	"GUIDE_NOT_FOUND"
//	@Router			/guides/{id}/status [get]
func (h *Handler) GuideStatus(c *gin.Context) {
	id, ok := web.UUIDParam(c, "id")
	if !ok {
		return
	}
	res, err := h.svc.GuideStatus(c.Request.Context(), id)
	reply(c, http.StatusOK, "", res, err)
}

// Typing godoc
//
//	@Summary		"Is typing…" signal
//	@Description	Pushes `dm:typing` to the other side (nothing is stored). Send at most every few seconds.
//	@Tags			20. Messages
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path		string	true	"Conversation ID"	format(uuid)
//	@Success		200	{object}	response.Body
//	@Router			/conversations/{id}/typing [post]
func (h *Handler) Typing(c *gin.Context) {
	id, ok := web.UUIDParam(c, "id")
	if !ok {
		return
	}
	reply(c, http.StatusOK, "", nil, h.svc.Typing(c.Request.Context(), web.UserID(c), id))
}

// Block godoc
//
//	@Summary		Block a conversation
//	@Description	Nobody can write until the person who blocked unblocks. Both sides receive `dm:updated`.
//	@Tags			20. Messages
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path		string	true	"Conversation ID"	format(uuid)
//	@Success		200	{object}	response.Body{data=dto.Conversation}
//	@Router			/conversations/{id}/block [post]
func (h *Handler) Block(c *gin.Context) {
	id, ok := web.UUIDParam(c, "id")
	if !ok {
		return
	}
	res, err := h.svc.Block(c.Request.Context(), web.UserID(c), id)
	reply(c, http.StatusOK, "conversation blocked", res, err)
}

// Unblock godoc
//
//	@Summary	Unblock a conversation (only the person who blocked it)
//	@Tags		20. Messages
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id	path		string	true	"Conversation ID"	format(uuid)
//	@Success	200	{object}	response.Body{data=dto.Conversation}
//	@Failure	403	{object}	response.ErrorResponse	"NOT_BLOCKER"
//	@Router		/conversations/{id}/unblock [post]
func (h *Handler) Unblock(c *gin.Context) {
	id, ok := web.UUIDParam(c, "id")
	if !ok {
		return
	}
	res, err := h.svc.Unblock(c.Request.Context(), web.UserID(c), id)
	reply(c, http.StatusOK, "conversation unblocked", res, err)
}

// Report godoc
//
//	@Summary		Report a conversation (spam, scam, abuse, off-platform payment)
//	@Description	Once per person per conversation. Admins are notified.
//	@Tags			20. Messages
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id		path		string				true	"Conversation ID"	format(uuid)
//	@Param			body	body		dto.ReportRequest	true	"Reason"
//	@Success		201		{object}	response.Body
//	@Failure		409		{object}	response.ErrorResponse	"ALREADY_REPORTED"
//	@Router			/conversations/{id}/report [post]
func (h *Handler) Report(c *gin.Context) {
	id, ok := web.UUIDParam(c, "id")
	if !ok {
		return
	}
	var req dto.ReportRequest
	if !web.BindJSON(c, &req) {
		return
	}
	reply(c, http.StatusCreated, "thanks — our team will review this chat", nil, h.svc.Report(c.Request.Context(), web.UserID(c), id, req))
}
