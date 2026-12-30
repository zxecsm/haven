package httpapi

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/apperr"
)

func (s *serverState) sshPublishHosts(userID string) {
	s.pushToUser(userID, "ssh", map[string]any{"type": "hosts"})
}

func (s *serverState) sshPublishQuick(userID string) {
	s.pushToUser(userID, "ssh", map[string]any{"type": "quick"})
}

func (s *serverState) registerSSHRoutes(api *gin.RouterGroup) {
	ssh := api.Group("/ssh", s.session.requireAuth())

	ssh.GET("/tree", s.handleSSHTree)
	ssh.GET("/export", s.handleSSHExport)
	ssh.POST("/import", s.handleSSHImport)

	ssh.POST("/hosts/batch/delete", s.handleSSHHostsBatchDelete)
	ssh.POST("/hosts/batch/position", s.handleSSHHostsBatchPosition)
	ssh.POST("/hosts", s.handleSSHHostCreate)
	ssh.GET("/hosts/:id", s.handleSSHHostGet)
	ssh.PATCH("/hosts/:id", s.handleSSHHostUpdate)
	ssh.DELETE("/hosts/:id", s.handleSSHHostDelete)
	ssh.POST("/hosts/:id/known-host/reset", s.handleSSHHostKnownHostReset)
	ssh.POST("/hosts/:id/test", s.sshRuntime().testLimiter.Middleware(), s.handleSSHHostTest)
	ssh.POST("/test", s.sshRuntime().testLimiter.Middleware(), s.handleSSHTestInput)

	ssh.POST("/groups/batch/delete", s.handleSSHGroupsBatchDelete)
	ssh.POST("/groups/batch/position", s.handleSSHGroupsBatchPosition)
	ssh.POST("/groups", s.handleSSHGroupCreate)
	ssh.PATCH("/groups/:id", s.handleSSHGroupUpdate)
	ssh.DELETE("/groups/:id", s.handleSSHGroupDelete)

	ssh.GET("/quick", s.handleSSHQuickList)
	ssh.POST("/quick/groups/batch/delete", s.handleSSHQuickGroupsBatchDelete)
	ssh.POST("/quick/groups/batch/position", s.handleSSHQuickGroupsBatchPosition)
	ssh.POST("/quick/groups/:id/reorder", s.handleSSHQuickGroupReorder)
	ssh.POST("/quick/groups", s.handleSSHQuickGroupCreate)
	ssh.PATCH("/quick/groups/:id", s.handleSSHQuickGroupUpdate)
	ssh.DELETE("/quick/groups/:id", s.handleSSHQuickGroupDelete)

	ssh.POST("/quick/commands/batch/delete", s.handleSSHQuickCommandsBatchDelete)
	ssh.POST("/quick/commands/batch/move", s.handleSSHQuickCommandsBatchMove)
	ssh.POST("/quick/commands/batch/position", s.handleSSHQuickCommandsBatchPosition)
	ssh.POST("/quick/commands/:id/reorder", s.handleSSHQuickCommandReorder)
	ssh.POST("/quick/commands/:id/move", s.handleSSHQuickCommandMove)
	ssh.POST("/quick/commands", s.handleSSHQuickCommandCreate)
	ssh.PATCH("/quick/commands/:id", s.handleSSHQuickCommandUpdate)
	ssh.DELETE("/quick/commands/:id", s.handleSSHQuickCommandDelete)

	ssh.GET("/history", s.handleSSHHistory)
	ssh.POST("/history", s.handleSSHHistoryPost)

	s.registerSSHSFTPRoutes(ssh)
}

/* --------------------------------- 主机树 --------------------------------- */

func (s *serverState) handleSSHTree(c *gin.Context) {
	user := currentUserFrom(c)
	result, err := s.sshTree(c.Request.Context(), user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleSSHExport(c *gin.Context) {
	scope, includeSecrets, err := sshParseExportQuery(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	cfg, err := s.sshExportConfig(c.Request.Context(), user.ID, scope, includeSecrets)
	if err != nil {
		abortWithError(c, err)
		return
	}
	suffix := "all"
	if scope == "hosts" {
		suffix = "hosts"
	} else if scope == "quick" {
		suffix = "quick"
	}
	date := time.Now().UTC().Format("2006-01-02")
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="haven-ssh-%s-%s.json"`, suffix, date))
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, cfg)
}

func (s *serverState) handleSSHImport(c *gin.Context) {
	input, err := s.sshParseImportConfig(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.sshImportConfig(c.Request.Context(), user.ID, input)
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.sshPublishHosts(user.ID)
	s.sshPublishQuick(user.ID)
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleSSHHostCreate(c *gin.Context) {
	payload, err := sshParseHostPayload(c, false)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.sshCreateHost(c.Request.Context(), user.ID, payload)
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.sshPublishHosts(user.ID)
	c.JSON(http.StatusCreated, result)
}

func (s *serverState) handleSSHHostGet(c *gin.Context) {
	idValue, err := sshParseIDParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.sshGetHost(c.Request.Context(), user.ID, idValue)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleSSHHostUpdate(c *gin.Context) {
	idValue, err := sshParseIDParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	payload, err := sshParseHostPayload(c, true)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.sshUpdateHost(c.Request.Context(), user.ID, idValue, payload)
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.sshPublishHosts(user.ID)
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleSSHHostDelete(c *gin.Context) {
	idValue, err := sshParseIDParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	if err := s.sshRemoveHost(c.Request.Context(), user.ID, idValue); err != nil {
		abortWithError(c, err)
		return
	}
	s.sshPublishHosts(user.ID)
	c.Status(http.StatusNoContent)
}

func (s *serverState) handleSSHHostKnownHostReset(c *gin.Context) {
	idValue, err := sshParseIDParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	row, err := sshHostFindOwned(c.Request.Context(), s.db.SQL, user.ID, idValue)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if row == nil {
		abortWithError(c, apperr.NotFound("SSH 配置不存在"))
		return
	}
	hostKey := strings.ToLower(noteTrimSpace(row.Host))
	if err := sshKnownHostRemoveHost(c.Request.Context(), s.db.SQL, user.ID, hostKey, row.Port); err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (s *serverState) handleSSHHostsBatchDelete(c *gin.Context) {
	ids, err := s.sshParseIDsBody(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	removed, err := s.sshRemoveHosts(c.Request.Context(), user.ID, ids)
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.sshPublishHosts(user.ID)
	c.JSON(http.StatusOK, gin.H{"removed": removed})
}

func (s *serverState) handleSSHHostsBatchPosition(c *gin.Context) {
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	ids, err := s.sshParseULIDArray(obj, "ids", 1)
	if err != nil {
		abortWithError(c, err)
		return
	}
	before, after, err := sshParsePositionAnchors(obj)
	if err != nil {
		abortWithError(c, err)
		return
	}
	groupID, err := noteNullishUlid(obj, "groupId")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	if err := s.sshPositionHosts(c.Request.Context(), user.ID, ids, groupID.Value, before, after); err != nil {
		abortWithError(c, err)
		return
	}
	s.sshPublishHosts(user.ID)
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (s *serverState) handleSSHHostTest(c *gin.Context) {
	idValue, err := sshParseIDParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	if err := s.sshTestHost(c.Request.Context(), user.ID, idValue); err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "连接成功"})
}

func (s *serverState) handleSSHTestInput(c *gin.Context) {
	payload, err := sshParseHostPayload(c, false)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	if err := s.sshTestInput(c.Request.Context(), user.ID, payload); err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "连接成功"})
}

/* ---------------------------------- 分组 ---------------------------------- */

func (s *serverState) handleSSHGroupCreate(c *gin.Context) {
	payload, err := sshParseGroupPayload(c, false)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.sshCreateGroup(c.Request.Context(), user.ID, *payload.Name, payload.ParentID.Value)
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.sshPublishHosts(user.ID)
	c.JSON(http.StatusCreated, result)
}

func (s *serverState) handleSSHGroupUpdate(c *gin.Context) {
	idValue, err := sshParseIDParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	payload, err := sshParseGroupPayload(c, true)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	result, err := s.sshUpdateGroup(c.Request.Context(), user.ID, idValue, payload)
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.sshPublishHosts(user.ID)
	c.JSON(http.StatusOK, result)
}

func (s *serverState) handleSSHGroupDelete(c *gin.Context) {
	idValue, err := sshParseIDParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	if err := s.sshRemoveGroup(c.Request.Context(), user.ID, idValue); err != nil {
		abortWithError(c, err)
		return
	}
	s.sshPublishHosts(user.ID)
	c.Status(http.StatusNoContent)
}

func (s *serverState) handleSSHGroupsBatchDelete(c *gin.Context) {
	ids, err := s.sshParseIDsBody(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	removed, err := s.sshRemoveGroups(c.Request.Context(), user.ID, ids)
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.sshPublishHosts(user.ID)
	c.JSON(http.StatusOK, gin.H{"removed": removed})
}

func (s *serverState) handleSSHGroupsBatchPosition(c *gin.Context) {
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	ids, err := s.sshParseULIDArray(obj, "ids", 1)
	if err != nil {
		abortWithError(c, err)
		return
	}
	before, after, err := sshParsePositionAnchors(obj)
	if err != nil {
		abortWithError(c, err)
		return
	}
	parentID, err := noteNullishUlid(obj, "parentId")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	if err := s.sshPositionGroups(c.Request.Context(), user.ID, ids, parentID.Value, before, after); err != nil {
		abortWithError(c, err)
		return
	}
	s.sshPublishHosts(user.ID)
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

/* -------------------------------- 快捷命令 -------------------------------- */

func sshQuickGroupSummaryFrom(row *sshQuickGroupRow) sshQuickGroupSummary {
	return sshQuickGroupSummary{
		ID: row.ID, Title: row.Title, IsDefault: row.IsDefault == 1, SortOrder: row.SortOrder,
	}
}

func (s *serverState) handleSSHQuickList(c *gin.Context) {
	user := currentUserFrom(c)
	groups, err := s.sshQuickList(c.Request.Context(), user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"groups": groups})
}

func (s *serverState) handleSSHQuickGroupCreate(c *gin.Context) {
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	title, err := sshParseRequiredStringField(obj, "title", 1, 64, true)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	row, err := s.sshQuickCreateGroup(c.Request.Context(), user.ID, title)
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.sshPublishQuick(user.ID)
	c.JSON(http.StatusCreated, sshQuickGroupSummaryFrom(row))
}

func (s *serverState) handleSSHQuickGroupUpdate(c *gin.Context) {
	idValue, err := sshParseIDParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	title, err := sshParseRequiredStringField(obj, "title", 1, 64, true)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	row, err := s.sshQuickUpdateGroup(c.Request.Context(), user.ID, idValue, title)
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.sshPublishQuick(user.ID)
	c.JSON(http.StatusOK, sshQuickGroupSummaryFrom(row))
}

func (s *serverState) handleSSHQuickGroupDelete(c *gin.Context) {
	idValue, err := sshParseIDParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	if err := s.sshQuickRemoveGroup(c.Request.Context(), user.ID, idValue); err != nil {
		abortWithError(c, err)
		return
	}
	s.sshPublishQuick(user.ID)
	c.Status(http.StatusNoContent)
}

func (s *serverState) handleSSHQuickGroupReorder(c *gin.Context) {
	idValue, err := sshParseIDParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	toID, err := noteRequiredUlid(obj, "toId")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	if err := s.sshQuickReorderGroups(c.Request.Context(), user.ID, idValue, toID); err != nil {
		abortWithError(c, err)
		return
	}
	s.sshPublishQuick(user.ID)
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (s *serverState) handleSSHQuickGroupsBatchDelete(c *gin.Context) {
	ids, err := s.sshParseIDsBody(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	removed, err := s.sshQuickRemoveGroups(c.Request.Context(), user.ID, ids)
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.sshPublishQuick(user.ID)
	c.JSON(http.StatusOK, gin.H{"removed": removed})
}

func (s *serverState) handleSSHQuickGroupsBatchPosition(c *gin.Context) {
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	ids, err := s.sshParseULIDArray(obj, "ids", 1)
	if err != nil {
		abortWithError(c, err)
		return
	}
	before, after, err := sshParsePositionAnchors(obj)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	if err := s.sshQuickPositionGroups(c.Request.Context(), user.ID, ids, before, after); err != nil {
		abortWithError(c, err)
		return
	}
	s.sshPublishQuick(user.ID)
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func sshParseQuickCommandCreate(c *gin.Context) (groupID, title, command string, enter bool, err error) {
	obj, err := readObject(c)
	if err != nil {
		return "", "", "", false, err
	}
	groupID, err = noteRequiredUlid(obj, "groupId")
	if err != nil {
		return "", "", "", false, err
	}
	title, err = sshParseRequiredStringField(obj, "title", 1, 64, true)
	if err != nil {
		return "", "", "", false, err
	}
	command, _, err = zString(obj, "command", true)
	if err != nil {
		return "", "", "", false, err
	}
	if err := checkStringRange(command, "command", 1, 10000, "", ""); err != nil {
		return "", "", "", false, err
	}
	enterValue, present, err := zBool(obj, "enter")
	if err != nil {
		return "", "", "", false, err
	}
	if !present {
		enterValue = false
	}
	return groupID, title, command, enterValue, nil
}

func (s *serverState) handleSSHQuickCommandCreate(c *gin.Context) {
	groupID, title, command, enter, err := sshParseQuickCommandCreate(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	row, err := s.sshQuickCreateCommand(c.Request.Context(), user.ID, groupID, title, command, enter)
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.sshPublishQuick(user.ID)
	c.JSON(http.StatusCreated, sshToQuickCommandPublic(row))
}

func (s *serverState) handleSSHQuickCommandUpdate(c *gin.Context) {
	idValue, err := sshParseIDParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	hasAny := false
	for _, key := range []string{"groupId", "title", "command", "enter"} {
		if sshHasKey(obj, key) {
			hasAny = true
			break
		}
	}
	if !hasAny {
		abortWithError(c, fieldError("", "至少提供一个字段"))
		return
	}
	patch := sshQuickCommandPatch{}
	if sshHasKey(obj, "groupId") {
		groupID, err := noteRequiredUlid(obj, "groupId")
		if err != nil {
			abortWithError(c, err)
			return
		}
		patch.GroupID = &groupID
	}
	if sshHasKey(obj, "title") {
		title, err := sshParseRequiredStringField(obj, "title", 1, 64, true)
		if err != nil {
			abortWithError(c, err)
			return
		}
		patch.Title = &title
	}
	if sshHasKey(obj, "command") {
		command, _, err := zString(obj, "command", true)
		if err != nil {
			abortWithError(c, err)
			return
		}
		if err := checkStringRange(command, "command", 1, 10000, "", ""); err != nil {
			abortWithError(c, err)
			return
		}
		patch.Command = &command
	}
	if sshHasKey(obj, "enter") {
		enter, err := sshParseBoolField(obj, "enter")
		if err != nil {
			abortWithError(c, err)
			return
		}
		patch.Enter = enter
	}
	user := currentUserFrom(c)
	row, err := s.sshQuickUpdateCommand(c.Request.Context(), user.ID, idValue, patch)
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.sshPublishQuick(user.ID)
	c.JSON(http.StatusOK, sshToQuickCommandPublic(row))
}

func (s *serverState) handleSSHQuickCommandDelete(c *gin.Context) {
	idValue, err := sshParseIDParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	if err := s.sshQuickRemoveCommand(c.Request.Context(), user.ID, idValue); err != nil {
		abortWithError(c, err)
		return
	}
	s.sshPublishQuick(user.ID)
	c.Status(http.StatusNoContent)
}

func (s *serverState) handleSSHQuickCommandReorder(c *gin.Context) {
	idValue, err := sshParseIDParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	groupID, err := noteRequiredUlid(obj, "groupId")
	if err != nil {
		abortWithError(c, err)
		return
	}
	toID, err := noteRequiredUlid(obj, "toId")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	if err := s.sshQuickReorderCommands(c.Request.Context(), user.ID, groupID, idValue, toID); err != nil {
		abortWithError(c, err)
		return
	}
	s.sshPublishQuick(user.ID)
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (s *serverState) handleSSHQuickCommandMove(c *gin.Context) {
	idValue, err := sshParseIDParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	groupID, err := noteRequiredUlid(obj, "groupId")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	row, err := s.sshQuickMoveCommand(c.Request.Context(), user.ID, idValue, groupID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.sshPublishQuick(user.ID)
	c.JSON(http.StatusOK, sshToQuickCommandPublic(row))
}

func (s *serverState) handleSSHQuickCommandsBatchDelete(c *gin.Context) {
	ids, err := s.sshParseIDsBody(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	removed, err := s.sshQuickRemoveCommands(c.Request.Context(), user.ID, ids)
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.sshPublishQuick(user.ID)
	c.JSON(http.StatusOK, gin.H{"removed": removed})
}

func (s *serverState) handleSSHQuickCommandsBatchMove(c *gin.Context) {
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	ids, err := s.sshParseULIDArray(obj, "ids", 1)
	if err != nil {
		abortWithError(c, err)
		return
	}
	groupID, err := noteRequiredUlid(obj, "groupId")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	moved, gid, err := s.sshQuickMoveCommands(c.Request.Context(), user.ID, ids, groupID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.sshPublishQuick(user.ID)
	c.JSON(http.StatusOK, gin.H{"moved": moved, "groupId": gid})
}

func (s *serverState) handleSSHQuickCommandsBatchPosition(c *gin.Context) {
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	ids, err := s.sshParseULIDArray(obj, "ids", 1)
	if err != nil {
		abortWithError(c, err)
		return
	}
	groupID, err := noteRequiredUlid(obj, "groupId")
	if err != nil {
		abortWithError(c, err)
		return
	}
	before, after, err := sshParsePositionAnchors(obj)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	if err := s.sshQuickPositionCommands(c.Request.Context(), user.ID, groupID, ids, before, after); err != nil {
		abortWithError(c, err)
		return
	}
	s.sshPublishQuick(user.ID)
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

/* ---------------------------------- 历史 ---------------------------------- */

func (s *serverState) handleSSHHistory(c *gin.Context) {
	user := currentUserFrom(c)
	items, err := s.sshHistory(c.Request.Context(), user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func (s *serverState) handleSSHHistoryPost(c *gin.Context) {
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	command, err := sshParseRequiredStringField(obj, "command", 1, 2000, true)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	items, err := s.sshAddHistory(c.Request.Context(), user.ID, command)
	if err != nil {
		abortWithError(c, err)
		return
	}
	s.pushToUser(user.ID, "ssh", map[string]any{"type": "history", "items": items})
	c.JSON(http.StatusOK, gin.H{"items": items})
}
