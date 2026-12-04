// Package handler exposes the group-chat endpoints (HTTP ↔ service).
package handler

import (
	"net/http"

	"cholobangladesh-server/internal/modules/group/dto"
	"cholobangladesh-server/internal/modules/group/service"
	"cholobangladesh-server/internal/shared/web"
	"cholobangladesh-server/pkg/response"
	"cholobangladesh-server/pkg/validation"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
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

func ids(c *gin.Context, names ...string) ([]uuid.UUID, bool) {
	out := make([]uuid.UUID, len(names))
	for i, n := range names {
		id, ok := web.UUIDParam(c, n)
		if !ok {
			return nil, false
		}
		out[i] = id
	}
	return out, true
}

// Create godoc
//
//	@Summary		Create a group
//	@Description	Travellers create traveller groups, guides create guide groups (find people first with
//	@Description	`GET /conversations/people?q=` — phone, e-mail or @username). You become the owner. Up to 199 others
//	@Description	(200 members); people of another role, suspended or unknown are skipped. Upload the photo afterwards
//	@Description	with `PUT /groups/{id}/photo`. Every member receives `group:updated`.
//	@Tags			21. Group chats
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			body	body		dto.GroupCreateRequest	true	"Name + members"
//	@Success		201		{object}	response.Body{data=dto.GroupDetail}
//	@Failure		403		{object}	response.ErrorResponse	"CANNOT_CREATE_GROUP (admins)"
//	@Failure		422		{object}	response.ErrorResponse	"INVALID_GROUP_NAME | GROUP_FULL"
//	@Router			/groups [post]
func (h *Handler) Create(c *gin.Context) {
	var req dto.GroupCreateRequest
	if !web.BindJSON(c, &req) {
		return
	}
	res, err := h.svc.Create(c.Request.Context(), web.UserID(c), web.Role(c), req)
	reply(c, http.StatusCreated, "group created", res, err)
}

// List godoc
//
//	@Summary		My groups
//	@Description	Most recent activity first, with my unread count (capped at 100) and the last message. `?q=` searches names.
//	@Tags			21. Group chats
//	@Produce		json
//	@Security		BearerAuth
//	@Param			query	query		dto.GroupListQuery	false	"Paging / search"
//	@Success		200		{object}	response.Body{data=dto.GroupPage}
//	@Router			/groups [get]
func (h *Handler) List(c *gin.Context) {
	var q dto.GroupListQuery
	if !web.BindQuery(c, &q) {
		return
	}
	res, err := h.svc.List(c.Request.Context(), web.UserID(c), q)
	reply(c, http.StatusOK, "", res, err)
}

// Unread godoc
//
//	@Summary	Unread group messages (badge)
//	@Tags		21. Group chats
//	@Produce	json
//	@Security	BearerAuth
//	@Success	200	{object}	response.Body{data=dto.GroupUnread}
//	@Router		/groups/unread [get]
func (h *Handler) Unread(c *gin.Context) {
	res, err := h.svc.Unread(c.Request.Context(), web.UserID(c))
	reply(c, http.StatusOK, "", res, err)
}

// Get godoc
//
//	@Summary		A group with its members
//	@Description	Members carry role, online status and `last_read_at` ("seen by"). Non-members get 404.
//	@Tags			21. Group chats
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path		string	true	"Group ID"	format(uuid)
//	@Success		200	{object}	response.Body{data=dto.GroupDetail}
//	@Failure		404	{object}	response.ErrorResponse	"GROUP_NOT_FOUND"
//	@Router			/groups/{id} [get]
func (h *Handler) Get(c *gin.Context) {
	p, ok := ids(c, "id")
	if !ok {
		return
	}
	res, err := h.svc.Detail(c.Request.Context(), web.UserID(c), p[0])
	reply(c, http.StatusOK, "", res, err)
}

// Rename godoc
//
//	@Summary	Rename the group (admins)
//	@Tags		21. Group chats
//	@Accept		json
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id		path		string				true	"Group ID"	format(uuid)
//	@Param		body	body		dto.GroupUpdateRequest	true	"New name"
//	@Success	200		{object}	response.Body{data=dto.GroupDetail}
//	@Failure	403		{object}	response.ErrorResponse	"GROUP_ADMIN_ONLY"
//	@Router		/groups/{id} [patch]
func (h *Handler) Rename(c *gin.Context) {
	p, ok := ids(c, "id")
	if !ok {
		return
	}
	var req dto.GroupUpdateRequest
	if !web.BindJSON(c, &req) {
		return
	}
	res, err := h.svc.Rename(c.Request.Context(), web.UserID(c), p[0], req)
	reply(c, http.StatusOK, "group updated", res, err)
}

// Delete godoc
//
//	@Summary		Delete the group (owner)
//	@Description	Removes the group and its history for everyone; members receive `group:removed`.
//	@Tags			21. Group chats
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path		string	true	"Group ID"	format(uuid)
//	@Success		200	{object}	response.Body
//	@Failure		403	{object}	response.ErrorResponse	"GROUP_OWNER_ONLY"
//	@Router			/groups/{id} [delete]
func (h *Handler) Delete(c *gin.Context) {
	p, ok := ids(c, "id")
	if !ok {
		return
	}
	reply(c, http.StatusOK, "group deleted", nil, h.svc.Delete(c.Request.Context(), web.UserID(c), p[0]))
}

// UploadPhoto godoc
//
//	@Summary		Set the group photo (admins)
//	@Description	multipart/form-data with field `photo`. JPEG, PNG or WEBP, max MAX_UPLOAD_SIZE_MB, min 100x100;
//	@Description	the type is detected from the content, not the name.
//	@Tags			21. Group chats
//	@Accept			multipart/form-data
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id		path		string	true	"Group ID"	format(uuid)
//	@Param			photo	formData	file	true	"Image file"
//	@Success		200		{object}	response.Body{data=dto.GroupDetail}
//	@Failure		422		{object}	response.ErrorResponse	"INVALID_IMAGE"
//	@Failure		503		{object}	response.ErrorResponse	"UPLOAD_UNAVAILABLE"
//	@Router			/groups/{id}/photo [put]
func (h *Handler) UploadPhoto(c *gin.Context) {
	p, ok := ids(c, "id")
	if !ok {
		return
	}
	fh, err := c.FormFile("photo")
	if err != nil {
		response.Fail(c, validation.Field("photo", "required", "file is required"))
		return
	}
	res, err := h.svc.UploadPhoto(c.Request.Context(), web.UserID(c), p[0], fh)
	reply(c, http.StatusOK, "photo updated", res, err)
}

// DeletePhoto godoc
//
//	@Summary	Remove the group photo (admins)
//	@Tags		21. Group chats
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id	path		string	true	"Group ID"	format(uuid)
//	@Success	200	{object}	response.Body{data=dto.GroupDetail}
//	@Router		/groups/{id}/photo [delete]
func (h *Handler) DeletePhoto(c *gin.Context) {
	p, ok := ids(c, "id")
	if !ok {
		return
	}
	res, err := h.svc.DeletePhoto(c.Request.Context(), web.UserID(c), p[0])
	reply(c, http.StatusOK, "photo removed", res, err)
}

// Mute godoc
//
//	@Summary	Mute / unmute the group for me
//	@Tags		21. Group chats
//	@Accept		json
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id		path		string			true	"Group ID"	format(uuid)
//	@Param		body	body		dto.GroupMuteRequest	true	"Muted?"
//	@Success	200		{object}	response.Body
//	@Router		/groups/{id}/mute [put]
func (h *Handler) Mute(c *gin.Context) {
	p, ok := ids(c, "id")
	if !ok {
		return
	}
	var req dto.GroupMuteRequest
	if !web.BindJSON(c, &req) {
		return
	}
	reply(c, http.StatusOK, "", gin.H{"muted": req.Muted}, h.svc.Mute(c.Request.Context(), web.UserID(c), p[0], req.Muted))
}

// Leave godoc
//
//	@Summary		Leave the group
//	@Description	If the owner leaves, the longest-standing admin (else member) becomes owner. The last one out deletes it.
//	@Tags			21. Group chats
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id	path		string	true	"Group ID"	format(uuid)
//	@Success		200	{object}	response.Body
//	@Router			/groups/{id}/leave [post]
func (h *Handler) Leave(c *gin.Context) {
	p, ok := ids(c, "id")
	if !ok {
		return
	}
	reply(c, http.StatusOK, "you left the group", nil, h.svc.Leave(c.Request.Context(), web.UserID(c), p[0]))
}

// AddMembers godoc
//
//	@Summary		Add members (admins)
//	@Description	Up to 50 per request, 200 members in all. Same role as the group only; existing members are skipped.
//	@Tags			21. Group chats
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id		path		string					true	"Group ID"	format(uuid)
//	@Param			body	body		dto.GroupAddMembersRequest	true	"People"
//	@Success		200		{object}	response.Body{data=dto.GroupDetail}
//	@Failure		422		{object}	response.ErrorResponse	"GROUP_FULL | NO_VALID_PEOPLE"
//	@Router			/groups/{id}/members [post]
func (h *Handler) AddMembers(c *gin.Context) {
	p, ok := ids(c, "id")
	if !ok {
		return
	}
	var req dto.GroupAddMembersRequest
	if !web.BindJSON(c, &req) {
		return
	}
	res, err := h.svc.AddMembers(c.Request.Context(), web.UserID(c), p[0], req)
	reply(c, http.StatusOK, "members added", res, err)
}

// RemoveMember godoc
//
//	@Summary		Remove a member (admins)
//	@Description	Only the owner removes an admin; the owner can't be removed. Use /leave for yourself.
//	@Tags			21. Group chats
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id		path		string	true	"Group ID"	format(uuid)
//	@Param			userId	path		string	true	"Member user ID"	format(uuid)
//	@Success		200		{object}	response.Body{data=dto.GroupDetail}
//	@Failure		403		{object}	response.ErrorResponse	"GROUP_ADMIN_ONLY | OWNER_PROTECTED | ADMIN_PROTECTED"
//	@Router			/groups/{id}/members/{userId} [delete]
func (h *Handler) RemoveMember(c *gin.Context) {
	p, ok := ids(c, "id", "userId")
	if !ok {
		return
	}
	res, err := h.svc.RemoveMember(c.Request.Context(), web.UserID(c), p[0], p[1])
	reply(c, http.StatusOK, "member removed", res, err)
}

// SetRole godoc
//
//	@Summary		Make admin / remove admin
//	@Description	Admins promote members; only the owner demotes an admin.
//	@Tags			21. Group chats
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id		path		string			true	"Group ID"	format(uuid)
//	@Param			userId	path		string			true	"Member user ID"	format(uuid)
//	@Param			body	body		dto.GroupRoleRequest	true	"Role"
//	@Success		200		{object}	response.Body{data=dto.GroupDetail}
//	@Router			/groups/{id}/members/{userId} [patch]
func (h *Handler) SetRole(c *gin.Context) {
	p, ok := ids(c, "id", "userId")
	if !ok {
		return
	}
	var req dto.GroupRoleRequest
	if !web.BindJSON(c, &req) {
		return
	}
	res, err := h.svc.SetRole(c.Request.Context(), web.UserID(c), p[0], p[1], req)
	reply(c, http.StatusOK, "role updated", res, err)
}

// Messages godoc
//
//	@Summary		Group messages
//	@Description	Oldest → newest. Without `before` it is the newest page and marks the group read.
//	@Tags			21. Group chats
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id		path		string				true	"Group ID"	format(uuid)
//	@Param			query	query		dto.GroupMessagesQuery	false	"Paging"
//	@Success		200		{object}	response.Body{data=[]dto.GroupMessage}
//	@Router			/groups/{id}/messages [get]
func (h *Handler) Messages(c *gin.Context) {
	p, ok := ids(c, "id")
	if !ok {
		return
	}
	var q dto.GroupMessagesQuery
	if !web.BindQuery(c, &q) {
		return
	}
	res, err := h.svc.Messages(c.Request.Context(), web.UserID(c), p[0], q)
	reply(c, http.StatusOK, "", res, err)
}

// Send godoc
//
//	@Summary		Send a group message
//	@Description	Plain text only (no HTML / script). Idempotent by `client_id`. Members receive `group:new`.
//	@Tags			21. Group chats
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id		path		string			true	"Group ID"	format(uuid)
//	@Param			body	body		dto.GroupSendRequest	true	"Message"
//	@Success		201		{object}	response.Body{data=dto.GroupMessage}
//	@Failure		404		{object}	response.ErrorResponse	"GROUP_NOT_FOUND (not a member)"
//	@Router			/groups/{id}/messages [post]
func (h *Handler) Send(c *gin.Context) {
	p, ok := ids(c, "id")
	if !ok {
		return
	}
	var req dto.GroupSendRequest
	if !web.BindJSON(c, &req) {
		return
	}
	res, err := h.svc.Send(c.Request.Context(), web.UserID(c), p[0], req)
	reply(c, http.StatusCreated, "message sent", res, err)
}

// Edit godoc
//
//	@Summary	Edit my message (15 minutes)
//	@Tags		21. Group chats
//	@Accept		json
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id			path		string			true	"Group ID"	format(uuid)
//	@Param		messageId	path		string			true	"Message ID"	format(uuid)
//	@Param		body		body		dto.GroupEditRequest	true	"New text"
//	@Success	200			{object}	response.Body{data=dto.GroupMessage}
//	@Router		/groups/{id}/messages/{messageId} [patch]
func (h *Handler) Edit(c *gin.Context) {
	p, ok := ids(c, "id", "messageId")
	if !ok {
		return
	}
	var req dto.GroupEditRequest
	if !web.BindJSON(c, &req) {
		return
	}
	res, err := h.svc.Edit(c.Request.Context(), web.UserID(c), p[0], p[1], req)
	reply(c, http.StatusOK, "message edited", res, err)
}

// Unsend godoc
//
//	@Summary		Remove a message
//	@Description	The author removes their own; admins remove anyone's. The bubble stays as "message removed".
//	@Tags			21. Group chats
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id			path		string	true	"Group ID"	format(uuid)
//	@Param			messageId	path		string	true	"Message ID"	format(uuid)
//	@Success		200			{object}	response.Body{data=dto.GroupMessage}
//	@Router			/groups/{id}/messages/{messageId} [delete]
func (h *Handler) Unsend(c *gin.Context) {
	p, ok := ids(c, "id", "messageId")
	if !ok {
		return
	}
	res, err := h.svc.Unsend(c.Request.Context(), web.UserID(c), p[0], p[1])
	reply(c, http.StatusOK, "message removed", res, err)
}

// Pin godoc
//
//	@Summary	Pin a message (admins, up to 20)
//	@Tags		21. Group chats
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id			path		string	true	"Group ID"	format(uuid)
//	@Param		messageId	path		string	true	"Message ID"	format(uuid)
//	@Success	200			{object}	response.Body{data=dto.GroupMessage}
//	@Failure	422			{object}	response.ErrorResponse	"TOO_MANY_PINS"
//	@Router		/groups/{id}/messages/{messageId}/pin [put]
func (h *Handler) Pin(c *gin.Context) { h.pin(c, true) }

// Unpin godoc
//
//	@Summary	Unpin a message (admins)
//	@Tags		21. Group chats
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id			path		string	true	"Group ID"	format(uuid)
//	@Param		messageId	path		string	true	"Message ID"	format(uuid)
//	@Success	200			{object}	response.Body{data=dto.GroupMessage}
//	@Router		/groups/{id}/messages/{messageId}/pin [delete]
func (h *Handler) Unpin(c *gin.Context) { h.pin(c, false) }

func (h *Handler) pin(c *gin.Context, on bool) {
	p, ok := ids(c, "id", "messageId")
	if !ok {
		return
	}
	res, err := h.svc.Pin(c.Request.Context(), web.UserID(c), p[0], p[1], on)
	reply(c, http.StatusOK, "", res, err)
}

// React godoc
//
//	@Summary		React to a group message
//	@Description	One emoji per member per message: 👍 ❤️ 😂 😮 😢 🙏 (anything else → 422 INVALID_REACTION).
//	@Description	Reacting again replaces mine. Every member receives `group:reaction` with the full list.
//	@Tags			21. Group chats
//	@Accept			json
//	@Produce		json
//	@Security		BearerAuth
//	@Param			id			path		string					true	"Group ID"	format(uuid)
//	@Param			messageId	path		string					true	"Message ID"	format(uuid)
//	@Param			body		body		dto.GroupReactRequest	true	"Emoji"
//	@Success		200			{object}	response.Body{data=dto.GroupReactionUpdate}
//	@Failure		422			{object}	response.ErrorResponse	"INVALID_REACTION | MESSAGE_NOT_EDITABLE (removed / system)"
//	@Router			/groups/{id}/messages/{messageId}/reaction [put]
func (h *Handler) React(c *gin.Context) {
	p, ok := ids(c, "id", "messageId")
	if !ok {
		return
	}
	var req dto.GroupReactRequest
	if !web.BindJSON(c, &req) {
		return
	}
	res, err := h.svc.React(c.Request.Context(), web.UserID(c), p[0], p[1], req.Emoji)
	reply(c, http.StatusOK, "", res, err)
}

// Unreact godoc
//
//	@Summary	Remove my reaction from a group message
//	@Tags		21. Group chats
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id			path		string	true	"Group ID"	format(uuid)
//	@Param		messageId	path		string	true	"Message ID"	format(uuid)
//	@Success	200			{object}	response.Body{data=dto.GroupReactionUpdate}
//	@Router		/groups/{id}/messages/{messageId}/reaction [delete]
func (h *Handler) Unreact(c *gin.Context) {
	p, ok := ids(c, "id", "messageId")
	if !ok {
		return
	}
	res, err := h.svc.React(c.Request.Context(), web.UserID(c), p[0], p[1], "")
	reply(c, http.StatusOK, "", res, err)
}

// Pins godoc
//
//	@Summary	Pinned messages
//	@Tags		21. Group chats
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id	path		string	true	"Group ID"	format(uuid)
//	@Success	200	{object}	response.Body{data=[]dto.GroupMessage}
//	@Router		/groups/{id}/pins [get]
func (h *Handler) Pins(c *gin.Context) {
	p, ok := ids(c, "id")
	if !ok {
		return
	}
	res, err := h.svc.Pins(c.Request.Context(), web.UserID(c), p[0])
	reply(c, http.StatusOK, "", res, err)
}

// Read godoc
//
//	@Summary	Mark the group read
//	@Tags		21. Group chats
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id	path		string	true	"Group ID"	format(uuid)
//	@Success	200	{object}	response.Body
//	@Router		/groups/{id}/read [post]
func (h *Handler) Read(c *gin.Context) {
	p, ok := ids(c, "id")
	if !ok {
		return
	}
	reply(c, http.StatusOK, "", nil, h.svc.Read(c.Request.Context(), web.UserID(c), p[0]))
}

// Typing godoc
//
//	@Summary	I'm typing (live `group:typing` to the others)
//	@Tags		21. Group chats
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id	path		string	true	"Group ID"	format(uuid)
//	@Success	200	{object}	response.Body
//	@Router		/groups/{id}/typing [post]
func (h *Handler) Typing(c *gin.Context) {
	p, ok := ids(c, "id")
	if !ok {
		return
	}
	reply(c, http.StatusOK, "", nil, h.svc.Typing(c.Request.Context(), web.UserID(c), p[0]))
}
