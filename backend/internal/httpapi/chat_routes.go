package httpapi

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

func (s *serverState) registerChatRoutes(api *gin.RouterGroup) {
	chat := api.Group("/chat", s.session.requireAuth())

	/* ---------------------------- conversations ---------------------------- */
	chat.GET("/conversations", s.handleChatConversations)
	chat.GET("/unread", s.handleChatUnread)
	chat.POST("/read/batch", s.handleChatReadBatch)
	chat.POST("/read/all", s.handleChatReadAll)
	chat.POST("/conversations/batch/pin", s.handleChatPinnedBatch)
	chat.POST("/conversations/batch/mute", s.handleChatMutedBatch)
	chat.GET("/conversations/:id", s.handleChatConversation)
	chat.GET("/conversations/:id/messages", s.handleChatMessages)
	chat.POST("/conversations/:id/messages", s.handleChatSend)
	chat.POST("/conversations/:id/messages/recall", s.handleChatRecall)
	chat.POST("/conversations/:id/messages/delete", s.handleChatDelete)
	chat.POST("/conversations/:id/messages/clear", s.handleChatClear)
	chat.POST("/conversations/:id/messages/forward", s.handleChatForward)
	chat.POST("/conversations/:id/read", s.handleChatRead)
	chat.POST("/conversations/:id/nudge", s.handleChatNudge)
	chat.PATCH("/conversations/:id/pinned", s.handleChatPinned)
	chat.GET("/conversations/:id/draft", s.handleChatDraftGet)
	chat.PATCH("/conversations/:id/draft", s.handleChatDraftSave)

	/* ------------------------------- groups ------------------------------- */
	chat.POST("/groups", s.handleChatGroupCreate)
	chat.GET("/groups/users", s.handleChatGroupSearchUsers)
	chat.GET("/groups/:id", s.handleChatGroupDetail)
	chat.PATCH("/groups/:id", s.handleChatGroupUpdate)
	chat.GET("/groups/:id/members", s.handleChatGroupMembers)
	chat.POST("/groups/:id/members", s.handleChatGroupAddMembers)
	chat.PATCH("/groups/:id/members/me", s.handleChatGroupSetMyNickname)
	chat.PATCH("/groups/:id/members/:userId", s.handleChatGroupSetMemberNickname)
	chat.DELETE("/groups/:id/members/:userId", s.handleChatGroupRemoveMember)
	chat.POST("/groups/:id/leave", s.handleChatGroupLeave)
	chat.POST("/groups/:id/transfer", s.handleChatGroupTransfer)
	chat.POST("/groups/:id/dissolve", s.handleChatGroupDissolve)
	chat.PATCH("/groups/:id/muted", s.handleChatGroupMuted)
	chat.GET("/groups/:id/candidates", s.handleChatGroupCandidates)

	/* ------------------------------- friends ------------------------------- */
	chat.GET("/users/:id", s.handleChatUserProfile)
	chat.GET("/friends/search", s.handleChatFriendSearch)
	chat.GET("/friends/requests", s.handleChatFriendRequests)
	chat.POST("/friends/requests", s.handleChatFriendSendRequest)
	chat.POST("/friends/requests/:id/accept", s.handleChatFriendAccept)
	chat.POST("/friends/requests/:id/reject", s.handleChatFriendReject)
	chat.DELETE("/friends/requests/:id", s.handleChatFriendCancel)
	chat.POST("/friends/batch-delete", s.handleChatFriendBatchDelete)
	chat.POST("/friends/batch-mute", s.handleChatFriendBatchMute)
	chat.PATCH("/friends/:userId/muted", s.handleChatFriendMuted)
	chat.PATCH("/friends/:userId", s.handleChatFriendRemark)
	chat.DELETE("/friends/:userId", s.handleChatFriendRemove)

	/* ----------------------------- attachments ----------------------------- */
	chat.GET("/thumb/:key", s.serveChatThumb)
	chat.GET("/avatar/:key", s.serveChatAvatar)
	chat.GET("/file/:key", s.serveChatFile)
}

/* ------------------------------ conversations ------------------------------ */

func (s *serverState) handleChatConversations(c *gin.Context) {
	query, err := parseChatConversationsQuery(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.chatListConversations(c.Request.Context(), user.ID, query)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleChatUnread(c *gin.Context) {
	user := currentUserFrom(c)
	count, err := s.chatTotalUnread(c.Request.Context(), user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, map[string]any{"count": count})
}

func (s *serverState) handleChatConversation(c *gin.Context) {
	id, err := chatParseParamULID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.chatConversation(c.Request.Context(), user.ID, id)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleChatMessages(c *gin.Context) {
	id, err := chatParseParamULID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	query, err := parseChatMessagesQuery(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	items, err := s.chatListMessages(c.Request.Context(), user.ID, id, query)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, map[string]any{"items": items})
}

func (s *serverState) handleChatSend(c *gin.Context) {
	id, err := chatParseParamULID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	input, err := parseChatSendInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	input.ConversationID = id
	user := currentUserFrom(c)
	result, err := s.chatSend(c.Request.Context(), user.ID, input)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusCreated, result)
}

func (s *serverState) handleChatRecall(c *gin.Context) {
	id, err := chatParseParamULID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	ids, err := parseChatBatchIDs(c, s, "ids")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.chatRecall(c.Request.Context(), user.ID, id, ids)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleChatDelete(c *gin.Context) {
	id, err := chatParseParamULID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	ids, err := parseChatBatchIDs(c, s, "ids")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.chatDeleteMessages(c.Request.Context(), user.ID, id, ids)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleChatClear(c *gin.Context) {
	id, err := chatParseParamULID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.chatClear(c.Request.Context(), user.ID, id)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleChatForward(c *gin.Context) {
	id, err := chatParseParamULID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	toConvID, ids, err := parseChatForwardInput(c, s)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.chatForward(c.Request.Context(), user.ID, id, ids, toConvID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleChatRead(c *gin.Context) {
	id, err := chatParseParamULID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	read, err := s.chatMarkRead(c.Request.Context(), user.ID, id)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, map[string]any{"read": read})
}

func (s *serverState) handleChatReadBatch(c *gin.Context) {
	ids, err := parseChatBatchIDs(c, s, "conversationIds")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.chatMarkReadMany(c.Request.Context(), user.ID, ids)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleChatReadAll(c *gin.Context) {
	user := currentUserFrom(c)
	read, err := s.chatMarkAllRead(c.Request.Context(), user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, map[string]any{"read": read})
}

func (s *serverState) handleChatNudge(c *gin.Context) {
	id, err := chatParseParamULID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.chatNudge(c.Request.Context(), user.ID, id)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleChatPinned(c *gin.Context) {
	id, err := chatParseParamULID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	pinned, err := parseChatBoolField(c, "pinned")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.chatSetPinned(c.Request.Context(), user.ID, id, pinned)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleChatPinnedBatch(c *gin.Context) {
	ids, pinned, err := parseChatBatchBoolIDs(c, s, "conversationIds", "pinned")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.chatSetPinnedMany(c.Request.Context(), user.ID, ids, pinned)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleChatMutedBatch(c *gin.Context) {
	ids, muted, err := parseChatBatchBoolIDs(c, s, "conversationIds", "muted")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.chatSetMutedMany(c.Request.Context(), user.ID, ids, muted)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleChatDraftGet(c *gin.Context) {
	id, err := chatParseParamULID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.chatGetDraft(c.Request.Context(), user.ID, id)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleChatDraftSave(c *gin.Context) {
	id, err := chatParseParamULID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	content, err := parseChatDraftInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.chatSaveDraft(c.Request.Context(), user.ID, id, content)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

/* --------------------------------- groups --------------------------------- */

func (s *serverState) handleChatGroupCreate(c *gin.Context) {
	input, err := parseChatGroupCreateInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.chatGroupCreate(c.Request.Context(), user.ID, input)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusCreated, result)
}

func (s *serverState) handleChatGroupSearchUsers(c *gin.Context) {
	query, err := parseChatGroupUserQuery(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.chatGroupSearchUsers(c.Request.Context(), user.ID, query.Q, query.Page, query.Limit, query.Cursor)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleChatGroupDetail(c *gin.Context) {
	id, err := chatParseParamULID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.chatGroupDetail(c.Request.Context(), user.ID, id)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleChatGroupUpdate(c *gin.Context) {
	id, err := chatParseParamULID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	input, err := parseChatGroupUpdateInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.chatGroupUpdate(c.Request.Context(), user.ID, id, input)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleChatGroupMembers(c *gin.Context) {
	id, err := chatParseParamULID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	q, err := parseChatGroupMembersQuery(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.chatGroupMembers(c.Request.Context(), user.ID, id, q)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleChatGroupAddMembers(c *gin.Context) {
	id, err := chatParseParamULID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	userIDs, err := parseChatGroupAddMembersInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.chatGroupAddMembers(c.Request.Context(), user.ID, id, userIDs)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleChatGroupSetMyNickname(c *gin.Context) {
	id, err := chatParseParamULID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	nickname, err := parseChatGroupNicknameInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.chatGroupSetMemberNickname(c.Request.Context(), user.ID, id, user.ID, nickname)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleChatGroupSetMemberNickname(c *gin.Context) {
	id, err := chatParseParamULID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	targetID, err := chatParseParamULID(c, "userId")
	if err != nil {
		abortWithError(c, err)
		return
	}
	nickname, err := parseChatGroupNicknameInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.chatGroupSetMemberNickname(c.Request.Context(), user.ID, id, targetID, nickname)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleChatGroupRemoveMember(c *gin.Context) {
	id, err := chatParseParamULID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	targetID, err := chatParseParamULID(c, "userId")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.chatGroupRemoveMember(c.Request.Context(), user.ID, id, targetID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleChatGroupLeave(c *gin.Context) {
	id, err := chatParseParamULID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.chatGroupLeave(c.Request.Context(), user.ID, id)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleChatGroupTransfer(c *gin.Context) {
	id, err := chatParseParamULID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	targetID, err := parseChatGroupTransferInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.chatGroupTransfer(c.Request.Context(), user.ID, id, targetID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleChatGroupDissolve(c *gin.Context) {
	id, err := chatParseParamULID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.chatGroupDissolve(c.Request.Context(), user.ID, id)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleChatGroupMuted(c *gin.Context) {
	id, err := chatParseParamULID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	muted, err := parseChatBoolField(c, "muted")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.chatGroupSetMuted(c.Request.Context(), user.ID, id, muted)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleChatGroupCandidates(c *gin.Context) {
	id, err := chatParseParamULID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	query, err := parseChatGroupUserQuery(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.chatGroupCandidates(c.Request.Context(), user.ID, id, query.Q, query.Page, query.Limit, query.Cursor)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

/* --------------------------------- friends --------------------------------- */

func (s *serverState) handleChatUserProfile(c *gin.Context) {
	id, err := chatParseParamULID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.chatFriendProfile(c.Request.Context(), user.ID, id)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleChatFriendSearch(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	query, err := parseChatGroupUserQuery(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.chatFriendSearch(c.Request.Context(), user.ID, query.Q, query.Page, query.Limit, query.Cursor)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleChatFriendRequests(c *gin.Context) {
	user := currentUserFrom(c)
	result, err := s.chatFriendListRequests(c.Request.Context(), user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleChatFriendSendRequest(c *gin.Context) {
	targetID, err := parseChatFriendRequestCreate(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.chatFriendSendRequest(c.Request.Context(), user.ID, targetID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusCreated, result)
}

func (s *serverState) handleChatFriendAccept(c *gin.Context) {
	id, err := chatParseParamULID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.chatFriendAccept(c.Request.Context(), user.ID, id)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleChatFriendReject(c *gin.Context) {
	id, err := chatParseParamULID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.chatFriendReject(c.Request.Context(), user.ID, id)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleChatFriendCancel(c *gin.Context) {
	id, err := chatParseParamULID(c, "id")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.chatFriendCancel(c.Request.Context(), user.ID, id)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleChatFriendMuted(c *gin.Context) {
	targetID, err := chatParseParamULID(c, "userId")
	if err != nil {
		abortWithError(c, err)
		return
	}
	muted, err := parseChatBoolField(c, "muted")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.chatFriendSetMuted(c.Request.Context(), user.ID, targetID, muted)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleChatFriendRemark(c *gin.Context) {
	targetID, err := chatParseParamULID(c, "userId")
	if err != nil {
		abortWithError(c, err)
		return
	}
	remark, err := parseChatRemarkInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.chatFriendSetRemark(c.Request.Context(), user.ID, targetID, remark)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleChatFriendRemove(c *gin.Context) {
	targetID, err := chatParseParamULID(c, "userId")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.chatFriendRemove(c.Request.Context(), user.ID, targetID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleChatFriendBatchDelete(c *gin.Context) {
	ids, err := parseChatBatchIDs(c, s, "friendIds")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.chatFriendRemoveMany(c.Request.Context(), user.ID, ids)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleChatFriendBatchMute(c *gin.Context) {
	ids, muted, err := parseChatBatchBoolIDs(c, s, "friendIds", "muted")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.chatFriendSetMutedMany(c.Request.Context(), user.ID, ids, muted)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}
