package httpapi

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/pkg/sftp"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/utils/id"
)

func (s *serverState) registerSSHSFTPRoutes(ssh *gin.RouterGroup) {
	ssh.POST("/sftp/sessions", s.handleSSHSFTPCreateSession)
	ssh.DELETE("/sftp/sessions/:id", s.handleSSHSFTPCloseSession)
	ssh.GET("/sftp/list", s.handleSSHSFTPList)
	ssh.POST("/sftp/mkdir", s.handleSSHSFTPMkdir)
	ssh.POST("/sftp/create", s.handleSSHSFTPCreateFile)
	ssh.GET("/sftp/read", s.handleSSHSFTPRead)
	ssh.POST("/sftp/write", s.handleSSHSFTPWrite)
	ssh.POST("/sftp/rename", s.handleSSHSFTPRename)
	ssh.POST("/sftp/move", s.handleSSHSFTPMove)
	ssh.POST("/sftp/copy", s.handleSSHSFTPCopy)
	ssh.POST("/sftp/mode", s.handleSSHSFTPMode)
	ssh.POST("/sftp/chown", s.handleSSHSFTPChown)
	ssh.POST("/sftp/exists", s.handleSSHSFTPExists)
	ssh.POST("/sftp/delete", s.handleSSHSFTPDelete)
	ssh.POST("/sftp/zip", s.handleSSHSFTPZip)
	ssh.POST("/sftp/unzip", s.handleSSHSFTPUnzip)
	ssh.GET("/sftp/download", s.handleSSHSFTPDownload)
	ssh.POST("/sftp/upload", s.handleSSHSFTPUpload)
}

func sshSFTPBodyString(obj map[string]any, field string, maxLen int) (string, error) {
	value, _, err := zString(obj, field, true)
	if err != nil {
		return "", err
	}
	if err := checkStringRange(value, field, 1, maxLen, "", ""); err != nil {
		return "", err
	}
	return value, nil
}

func sshSFTPBodySessionID(obj map[string]any) (string, error) {
	raw, present := obj["sessionId"]
	if !present {
		return "", invalidTypeError("sessionId", "string", nil, false)
	}
	value, ok := raw.(string)
	if !ok {
		return "", invalidTypeError("sessionId", "string", raw, true)
	}
	if !id.IsUlid(value) {
		return "", fieldError("sessionId", "ID 格式不正确")
	}
	return value, nil
}

func sshSFTPBodyPathAndName(c *gin.Context) (sessionID, dirPath, name string, err error) {
	obj, err := readObject(c)
	if err != nil {
		return "", "", "", err
	}
	if sessionID, err = sshSFTPBodySessionID(obj); err != nil {
		return "", "", "", err
	}
	if dirPath, err = sshSFTPBodyString(obj, "path", 4096); err != nil {
		return "", "", "", err
	}
	if name, err = sshSFTPBodyString(obj, "name", 255); err != nil {
		return "", "", "", err
	}
	return sessionID, dirPath, name, nil
}

func sshSFTPTarget(dirPath, name string) (string, error) {
	cleanName, err := sshSFTPSanitizeName(name)
	if err != nil {
		return "", err
	}
	base := strings.TrimSuffix(sshSFTPNormalizePath(dirPath), "/")
	return base + "/" + cleanName, nil
}

func (s *serverState) handleSSHSFTPCreateSession(c *gin.Context) {
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	hostID, err := noteRequiredUlid(obj, "hostId")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	loginSessionID := currentSessionIDFrom(c)
	mgr := s.sshRuntime().sftp
	idValue, err := mgr.createSession(c.Request.Context(), user.ID, hostID, loginSessionID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	sess, err := mgr.get(c.Request.Context(), user.ID, idValue)
	if err != nil {
		abortWithError(c, err)
		return
	}
	home := "/"
	if value, err := sess.sftp.RealPath(sshSFTPNormalizePath(".")); err == nil {
		home = sshSFTPNormalizePath(value)
	}
	c.JSON(http.StatusCreated, gin.H{"id": idValue, "home": home})
}

func (s *serverState) handleSSHSFTPCloseSession(c *gin.Context) {
	idValue, err := sshParseIDParam(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	mgr := s.sshRuntime().sftp
	if _, err := mgr.get(c.Request.Context(), user.ID, idValue); err != nil {
		abortWithError(c, err)
		return
	}
	mgr.closeSession(idValue)
	c.Status(http.StatusNoContent)
}

func (s *serverState) handleSSHSFTPList(c *gin.Context) {
	sessionID, err := sshParseSFTPQuerySessionID(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	rawPath, err := sshParseSFTPQueryPath(c, "path", false, "/")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	sess, err := s.sshRuntime().sftp.get(c.Request.Context(), user.ID, sessionID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	target := sshSFTPNormalizePath(rawPath)
	items, err := sshSFTPListDir(sess.sftp, target)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"path": target, "items": items})
}

func (s *serverState) handleSSHSFTPMkdir(c *gin.Context) {
	sessionID, dirPath, name, err := sshSFTPBodyPathAndName(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	sess, err := s.sshRuntime().sftp.get(c.Request.Context(), user.ID, sessionID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	target, err := sshSFTPTarget(dirPath, name)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if _, exists, statErr := sshSFTPLstat(sess.sftp, target); statErr != nil {
		abortWithError(c, statErr)
		return
	} else if exists {
		abortWithError(c, apperr.Conflict("同名文件或目录已存在"))
		return
	}
	if err := sess.sftp.Mkdir(target); err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (s *serverState) handleSSHSFTPCreateFile(c *gin.Context) {
	sessionID, dirPath, name, err := sshSFTPBodyPathAndName(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	sess, err := s.sshRuntime().sftp.get(c.Request.Context(), user.ID, sessionID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	target, err := sshSFTPTarget(dirPath, name)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if _, exists, statErr := sshSFTPLstat(sess.sftp, target); statErr != nil {
		abortWithError(c, statErr)
		return
	} else if exists {
		abortWithError(c, apperr.Conflict("同名文件或目录已存在"))
		return
	}
	if err := sshSFTPWriteFile(sess.sftp, target, []byte{}); err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"ok": true})
}

func (s *serverState) handleSSHSFTPRead(c *gin.Context) {
	sessionID, err := sshParseSFTPQuerySessionID(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	rawPath, err := sshParseSFTPQueryPath(c, "path", true, "")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	sess, err := s.sshRuntime().sftp.get(c.Request.Context(), user.ID, sessionID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	target := sshSFTPNormalizePath(rawPath)
	info, err := sshSFTPStat(sess.sftp, target)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if info.IsDir() {
		abortWithError(c, apperr.BadRequest("目录不能读取为文件"))
		return
	}
	if info.Size() > sshSFTPMaxReadBytes {
		c.JSON(http.StatusOK, gin.H{"type": "other"})
		return
	}
	buffer, err := sshSFTPReadFile(sess.sftp, target, sshSFTPMaxReadBytes)
	if err != nil {
		if errors.Is(err, errSSHFileTooLarge) {
			c.JSON(http.StatusOK, gin.H{"type": "other"})
			return
		}
		abortWithError(c, err)
		return
	}
	if !sshSFTPIsProbablyText(buffer) {
		c.JSON(http.StatusOK, gin.H{"type": "other"})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"type":  "text",
		"data":  string(buffer),
		"mtime": info.ModTime().Unix() * 1000,
	})
}

func (s *serverState) handleSSHSFTPWrite(c *gin.Context) {
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	sessionID, err := sshSFTPBodySessionID(obj)
	if err != nil {
		abortWithError(c, err)
		return
	}
	rawPath, err := sshSFTPBodyString(obj, "path", 4096)
	if err != nil {
		abortWithError(c, err)
		return
	}
	content, _, err := zString(obj, "content", true)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if err := checkStringRange(content, "content", 0, 1_000_000, "", ""); err != nil {
		abortWithError(c, err)
		return
	}
	expectedMtime, err := sshParseOptionalAnyIntField(obj, "expectedMtime")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	sess, err := s.sshRuntime().sftp.get(c.Request.Context(), user.ID, sessionID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	target := sshSFTPNormalizePath(rawPath)
	info, err := sshSFTPStat(sess.sftp, target)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if info.IsDir() {
		abortWithError(c, apperr.BadRequest("目录不能作为文件保存"))
		return
	}
	if expectedMtime != nil && info.ModTime().Unix()*1000 != *expectedMtime {
		abortWithError(c, apperr.Conflict("文件已被其他操作修改，请重新打开后再保存"))
		return
	}
	if err := sshSFTPWriteFileAtomic(sess.sftp, target, []byte(content)); err != nil {
		abortWithError(c, err)
		return
	}
	mtime := info.ModTime().Unix() * 1000
	if nextInfo, err := sshSFTPStat(sess.sftp, target); err == nil {
		mtime = nextInfo.ModTime().Unix() * 1000
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "mtime": mtime})
}

func (s *serverState) handleSSHSFTPRename(c *gin.Context) {
	sessionID, dirPath, name, err := sshSFTPBodyPathAndName(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	sess, err := s.sshRuntime().sftp.get(c.Request.Context(), user.ID, sessionID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	target := sshSFTPNormalizePath(dirPath)
	if target == "/" {
		abortWithError(c, apperr.BadRequest("不能重命名根目录"))
		return
	}
	nextName, err := sshSFTPSanitizeName(name)
	if err != nil {
		abortWithError(c, err)
		return
	}
	parent := sshSFTPNormalizePath(path.Dir(target))
	to := sshSFTPJoinPath(parent, nextName)
	if to == target {
		c.JSON(http.StatusOK, gin.H{"ok": true})
		return
	}
	_, existsAtTo, statErr := sshSFTPLstat(sess.sftp, to)
	if statErr != nil {
		abortWithError(c, statErr)
		return
	}
	if existsAtTo {
		if !strings.EqualFold(target, to) {
			abortWithError(c, apperr.Conflict("同名文件或目录已存在"))
			return
		}
		// 大小写不敏感服务端仅改大小写时，to 会命中源自身；先移到临时名验证
		// to 是否仍然存在：仍存在说明是另一个独立条目，恢复原名并报冲突。
		parentDir := path.Dir(target)
		tmp := path.Join(parentDir, ".haven-rename-"+id.New()+".tmp")
		if err := sess.sftp.Rename(target, tmp); err != nil {
			abortWithError(c, err)
			return
		}
		_, stillExists, checkErr := sshSFTPLstat(sess.sftp, to)
		if checkErr != nil || stillExists {
			restoreErr := sess.sftp.Rename(tmp, target)
			if stillExists {
				if restoreErr != nil {
					abortWithError(c, errors.Join(
						apperr.Conflict("同名文件或目录已存在"),
						fmt.Errorf("恢复原路径失败，文件保留在临时路径 %s: %w", tmp, restoreErr),
					))
					return
				}
				abortWithError(c, apperr.Conflict("同名文件或目录已存在"))
				return
			}
			abortWithError(c, errors.Join(checkErr, restoreErr))
			return
		}
		if err := sess.sftp.Rename(tmp, to); err != nil {
			if restoreErr := sess.sftp.Rename(tmp, target); restoreErr != nil {
				abortWithError(c, fmt.Errorf("重命名失败且恢复原名失败，文件保留在临时路径 %s: %w", tmp, errors.Join(err, restoreErr)))
				return
			}
			abortWithError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"ok": true})
		return
	}
	if err := sshSFTPRename(sess.sftp, target, to); err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (s *serverState) handleSSHSFTPDelete(c *gin.Context) {
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	sessionID, err := sshSFTPBodySessionID(obj)
	if err != nil {
		abortWithError(c, err)
		return
	}
	paths, err := sshSFTPBodyPaths(s, obj)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if err := sshSFTPRejectRootPaths(paths, "不能删除根目录"); err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	if err := s.sshSFTPValidateSession(c, user.ID, sessionID); err != nil {
		abortWithError(c, err)
		return
	}
	task := s.taskStart(user.ID, taskStartOptions{
		App: "ssh", Type: "delete", Title: fmt.Sprintf("SSH 删除 %d 个项目", len(paths)), SessionID: sessionID,
	}, func(tctx *taskRunContext) (any, error) {
		return s.sshSFTPDeleteTask(user.ID, sessionID, paths, tctx)
	})
	c.JSON(http.StatusAccepted, gin.H{"task": task})
}

func (s *serverState) handleSSHSFTPZip(c *gin.Context) {
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	sessionID, err := sshSFTPBodySessionID(obj)
	if err != nil {
		abortWithError(c, err)
		return
	}
	paths, err := sshSFTPBodyPaths(s, obj)
	if err != nil {
		abortWithError(c, err)
		return
	}
	dest, err := fileBodyStringDefault(obj, "dest", "/", 4096)
	if err != nil {
		abortWithError(c, err)
		return
	}
	name, err := fileBodyStringRequired(obj, "name", 1, 200, true)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if err := sshSFTPRejectRootPaths(paths, "不能压缩根目录"); err != nil {
		abortWithError(c, err)
		return
	}
	cleanName, err := sshSFTPSanitizeName(name)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if !strings.HasSuffix(strings.ToLower(cleanName), ".zip") {
		cleanName += ".zip"
	}
	if _, err := sshSFTPSanitizeName(cleanName); err != nil {
		abortWithError(c, apperr.BadRequest("压缩包名称过长"))
		return
	}
	user := currentUserFrom(c)
	sess, err := s.sshSFTPRequireSession(c, user.ID, sessionID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if err := s.sshSFTPValidateTargetDir(sess, dest); err != nil {
		abortWithError(c, err)
		return
	}
	task := s.taskStart(user.ID, taskStartOptions{
		App: "ssh", Type: "zip", Title: fmt.Sprintf("SSH 压缩 %d 个项目", len(paths)), SessionID: sessionID,
	}, func(tctx *taskRunContext) (any, error) {
		return s.sshSFTPZipTask(user.ID, sessionID, paths, dest, name, tctx)
	})
	c.JSON(http.StatusAccepted, gin.H{"task": task})
}

func (s *serverState) handleSSHSFTPUnzip(c *gin.Context) {
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	sessionID, err := sshSFTPBodySessionID(obj)
	if err != nil {
		abortWithError(c, err)
		return
	}
	pathValue, err := sshSFTPBodyString(obj, "path", 4096)
	if err != nil {
		abortWithError(c, err)
		return
	}
	dest, err := fileBodyOptionalString(obj, "dest", 4096, false)
	if err != nil {
		abortWithError(c, err)
		return
	}
	source := sshSFTPNormalizePath(pathValue)
	if source == "/" || !strings.HasSuffix(strings.ToLower(source), ".zip") {
		abortWithError(c, apperr.BadRequest("只能解压 zip 文件"))
		return
	}
	user := currentUserFrom(c)
	sess, err := s.sshSFTPRequireSession(c, user.ID, sessionID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	info, err := sess.sftp.Stat(source)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			abortWithError(c, apperr.NotFound("压缩包不存在"))
			return
		}
		abortWithError(c, err)
		return
	}
	if info.IsDir() || !info.Mode().IsRegular() {
		abortWithError(c, apperr.BadRequest("只能解压文件"))
		return
	}
	var parentDir, folder string
	if dest != nil && strings.TrimSpace(*dest) != "" {
		normalized := sshSFTPNormalizePath(strings.TrimSpace(*dest))
		if normalized == "/" {
			abortWithError(c, apperr.BadRequest("目标路径无效"))
			return
		}
		parentDir = sshSFTPNormalizePath(path.Dir(normalized))
		folder = path.Base(strings.TrimSuffix(normalized, "/"))
		if folder == "" || folder == "." || folder == "/" || folder == ".." {
			abortWithError(c, apperr.BadRequest("目标路径无效"))
			return
		}
	} else {
		parentDir = sshSFTPNormalizePath(path.Dir(source))
		folder = path.Base(source)
		if len(folder) >= 4 && strings.EqualFold(folder[len(folder)-4:], ".zip") {
			folder = folder[:len(folder)-4]
		}
		if folder == "" {
			folder = "解压文件"
		}
	}
	if clean, err := sshSFTPSanitizeName(folder); err != nil || clean != folder {
		abortWithError(c, apperr.BadRequest("目标路径无效"))
		return
	}
	if err := s.sshSFTPValidateTargetDir(sess, parentDir); err != nil {
		abortWithError(c, err)
		return
	}
	task := s.taskStart(user.ID, taskStartOptions{
		App: "ssh", Type: "unzip", Title: "SSH 解压文件", SessionID: sessionID,
	}, func(tctx *taskRunContext) (any, error) {
		return s.sshSFTPUnzipTask(user.ID, sessionID, pathValue, dest, tctx)
	})
	c.JSON(http.StatusAccepted, gin.H{"task": task})
}

func (s *serverState) handleSSHSFTPDownload(c *gin.Context) {
	sessionID, err := sshParseSFTPQuerySessionID(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	rawPath, err := sshParseSFTPQueryPath(c, "path", true, "")
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	mgr := s.sshRuntime().sftp
	sess, err := mgr.get(c.Request.Context(), user.ID, sessionID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	target := sshSFTPNormalizePath(rawPath)
	info, err := sshSFTPStat(sess.sftp, target)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if info.IsDir() {
		abortWithError(c, apperr.BadRequest("目录不能下载"))
		return
	}
	name := path.Base(strings.TrimSuffix(target, "/"))
	if name == "." || name == "/" || name == "" {
		name = "download"
	}
	file, err := sess.sftp.Open(target)
	if err != nil {
		abortWithError(c, err)
		return
	}
	defer file.Close()
	mgr.beginActivity(sess)
	defer mgr.endActivity(sess)
	c.Header("Content-Type", "application/octet-stream")
	c.Header("Content-Disposition", `attachment; filename*=UTF-8''`+url.PathEscape(name))
	c.Header("Content-Length", strconv.FormatInt(info.Size(), 10))
	c.Status(http.StatusOK)
	_, _ = io.Copy(c.Writer, file)
}

func (s *serverState) handleSSHSFTPUpload(c *gin.Context) {
	sessionID, err := sshParseSFTPQuerySessionID(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	rawPath, err := sshParseSFTPQueryPath(c, "path", true, "")
	if err != nil {
		abortWithError(c, err)
		return
	}
	obj := noteQueryObject(c)
	nameRaw, present := obj["name"]
	if !present {
		abortWithError(c, invalidTypeError("name", "string", nil, false))
		return
	}
	name, ok := nameRaw.(string)
	if !ok {
		abortWithError(c, invalidTypeError("name", "string", nameRaw, true))
		return
	}
	if err := checkStringRange(name, "name", 1, 255, "", ""); err != nil {
		abortWithError(c, err)
		return
	}
	conflict := "rename"
	if obj["conflict"] != nil {
		value, ok := obj["conflict"].(string)
		if !ok {
			abortWithError(c, invalidTypeError("conflict", "string", obj["conflict"], true))
			return
		}
		conflict = value
	}
	if conflict != "skip" && conflict != "rename" && conflict != "overwrite" {
		abortWithError(c, fieldError("conflict", `无效选项：期望以下之一 "skip"|"rename"|"overwrite"`))
		return
	}
	user := currentUserFrom(c)
	mgr := s.sshRuntime().sftp
	sess, err := mgr.get(c.Request.Context(), user.ID, sessionID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	target, err := sshSFTPTarget(rawPath, name)
	if err != nil {
		abortWithError(c, err)
		return
	}
	finalName := name
	existing, exists, statErr := sshSFTPLstat(sess.sftp, target)
	if statErr != nil {
		abortWithError(c, statErr)
		return
	}
	targetExists := exists
	if exists {
		switch conflict {
		case "skip":
			c.JSON(http.StatusOK, gin.H{"ok": true, "skipped": true, "name": finalName})
			return
		case "rename":
			target, finalName, err = sshSFTPUniqueTarget(sess.sftp, sshSFTPNormalizePath(rawPath), name)
			if err != nil {
				abortWithError(c, err)
				return
			}
			targetExists = false
		case "overwrite":
			if existing.IsDir() {
				abortWithError(c, apperr.Conflict("同名文件夹已存在，无法覆盖"))
				return
			}
		}
	}
	reader, err := c.Request.MultipartReader()
	if err != nil {
		abortWithError(c, apperr.BadRequest("未接收到文件"))
		return
	}
	mgr.beginActivity(sess)
	defer mgr.endActivity(sess)
	started := false
	tmp := sshSFTPTempPath(target)
	tmpCommitted := false
	defer func() {
		if !tmpCommitted {
			_ = sess.sftp.Remove(tmp)
		}
	}()
	var remote *sftp.File
	closeRemote := func() {
		if remote != nil {
			_ = remote.Close()
			remote = nil
		}
	}
	defer closeRemote()
	for {
		part, nextErr := reader.NextPart()
		if nextErr == io.EOF {
			break
		}
		if nextErr != nil {
			closeRemote()
			if c.Request.Context().Err() != nil {
				abortWithError(c, apperr.BadRequest("客户端已取消上传"))
			} else {
				abortWithError(c, apperr.BadRequest("上传数据格式不正确"))
			}
			return
		}
		if part.FileName() == "" {
			_, _ = io.Copy(io.Discard, part)
			_ = part.Close()
			continue
		}
		if started {
			_, _ = io.Copy(io.Discard, part)
			_ = part.Close()
			continue
		}
		started = true
		file, openErr := sess.sftp.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
		if openErr != nil {
			_ = part.Close()
			abortWithError(c, openErr)
			return
		}
		remote = file
		_, copyErr := io.Copy(remote, part)
		_ = part.Close()
		if copyErr != nil {
			closeRemote()
			if c.Request.Context().Err() != nil {
				abortWithError(c, apperr.BadRequest("客户端已取消上传"))
			} else {
				abortWithError(c, copyErr)
			}
			return
		}
		if closeErr := remote.Close(); closeErr != nil {
			remote = nil
			abortWithError(c, closeErr)
			return
		}
		remote = nil
	}
	if !started {
		abortWithError(c, apperr.BadRequest("未接收到文件"))
		return
	}
	// 保留已有文件权限位（如果覆盖已有文件）
	var oldMode os.FileMode
	var hasMode bool
	if targetExists {
		if prevInfo, statErr := sess.sftp.Stat(target); statErr == nil && !prevInfo.IsDir() {
			oldMode = prevInfo.Mode().Perm()
			hasMode = true
		}
	}
	if hasMode {
		if err := sess.sftp.Chmod(tmp, oldMode); err != nil {
			abortWithError(c, err)
			return
		}
	}
	var renameErr error
	if targetExists {
		renameErr = sshSFTPWithOverwrite(sess.sftp, target, func() error {
			return sshSFTPRenameOverwrite(sess.sftp, tmp, target)
		})
	} else {
		renameErr = sess.sftp.Rename(tmp, target)
	}
	if renameErr != nil {
		abortWithError(c, renameErr)
		return
	}
	tmpCommitted = true
	c.JSON(http.StatusOK, gin.H{"ok": true, "name": finalName})
}

func sshSFTPBodyPaths(s *serverState, obj map[string]any) ([]string, error) {
	arr, err := sshArrayValue(obj, "paths", true)
	if err != nil {
		return nil, err
	}
	if len(arr) < 1 {
		return nil, fieldError("paths", "数值过小：期望 array >=1 项")
	}
	if limit := s.sshBulkLimit(); len(arr) > limit {
		return nil, fieldError("paths", "一次最多操作 "+strconv.Itoa(limit)+" 项")
	}
	paths := make([]string, 0, len(arr))
	for i, item := range arr {
		field := "paths." + strconv.Itoa(i)
		raw, ok := item.(string)
		if !ok {
			return nil, invalidTypeError(field, "string", item, true)
		}
		if err := checkStringRange(raw, field, 1, 4096, "", ""); err != nil {
			return nil, err
		}
		paths = append(paths, raw)
	}
	return paths, nil
}

func (s *serverState) sshSFTPRequireSession(c *gin.Context, userID, sessionID string) (*sftpSession, error) {
	return s.sshRuntime().sftp.get(c.Request.Context(), userID, sessionID)
}

func (s *serverState) sshSFTPValidateSession(c *gin.Context, userID, sessionID string) error {
	_, err := s.sshSFTPRequireSession(c, userID, sessionID)
	return err
}

func sshSFTPRejectRootPaths(paths []string, message string) error {
	for _, raw := range paths {
		if sshSFTPNormalizePath(raw) == "/" {
			return apperr.BadRequest(message)
		}
	}
	return nil
}

func (s *serverState) sshSFTPValidateTargetDir(sess *sftpSession, raw string) error {
	dir := sshSFTPNormalizePath(raw)
	info, err := sess.sftp.Stat(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return apperr.BadRequest("目标目录不存在")
		}
		return err
	}
	if !info.IsDir() {
		return apperr.BadRequest("目标不是目录")
	}
	return nil
}

func (s *serverState) handleSSHSFTPCopy(c *gin.Context) {
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	sessionID, err := sshSFTPBodySessionID(obj)
	if err != nil {
		abortWithError(c, err)
		return
	}
	paths, err := sshSFTPBodyPaths(s, obj)
	if err != nil {
		abortWithError(c, err)
		return
	}
	targetDir, err := sshSFTPBodyString(obj, "targetDir", 4096)
	if err != nil {
		abortWithError(c, err)
		return
	}
	conflict, err := fileBodyConflict(obj, "error")
	if err != nil {
		abortWithError(c, err)
		return
	}
	if err := sshSFTPRejectRootPaths(paths, "不能复制根目录"); err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	sess, err := s.sshSFTPRequireSession(c, user.ID, sessionID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if err := s.sshSFTPValidateTargetDir(sess, targetDir); err != nil {
		abortWithError(c, err)
		return
	}
	task := s.taskStart(user.ID, taskStartOptions{
		App: "ssh", Type: "copy", Title: fmt.Sprintf("SSH 复制 %d 个项目", len(paths)), SessionID: sessionID,
	}, func(tctx *taskRunContext) (any, error) {
		return s.sshSFTPCopyTask(user.ID, sessionID, paths, targetDir, conflict, tctx)
	})
	c.JSON(http.StatusAccepted, gin.H{"task": task})
}

func (s *serverState) handleSSHSFTPMove(c *gin.Context) {
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	sessionID, err := sshSFTPBodySessionID(obj)
	if err != nil {
		abortWithError(c, err)
		return
	}
	paths, err := sshSFTPBodyPaths(s, obj)
	if err != nil {
		abortWithError(c, err)
		return
	}
	targetDir, err := sshSFTPBodyString(obj, "targetDir", 4096)
	if err != nil {
		abortWithError(c, err)
		return
	}
	conflict, err := fileBodyConflict(obj, "error")
	if err != nil {
		abortWithError(c, err)
		return
	}
	if err := sshSFTPRejectRootPaths(paths, "不能移动根目录"); err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	sess, err := s.sshSFTPRequireSession(c, user.ID, sessionID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if err := s.sshSFTPValidateTargetDir(sess, targetDir); err != nil {
		abortWithError(c, err)
		return
	}
	task := s.taskStart(user.ID, taskStartOptions{
		App: "ssh", Type: "move", Title: fmt.Sprintf("SSH 移动 %d 个项目", len(paths)), SessionID: sessionID,
	}, func(tctx *taskRunContext) (any, error) {
		return s.sshSFTPMoveTask(user.ID, sessionID, paths, targetDir, conflict, tctx)
	})
	c.JSON(http.StatusAccepted, gin.H{"task": task})
}

func (s *serverState) handleSSHSFTPMode(c *gin.Context) {
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	sessionID, err := sshSFTPBodySessionID(obj)
	if err != nil {
		abortWithError(c, err)
		return
	}
	paths, err := sshSFTPBodyPaths(s, obj)
	if err != nil {
		abortWithError(c, err)
		return
	}
	modeText, err := sshSFTPBodyString(obj, "mode", 4)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if len(modeText) != 3 {
		abortWithError(c, fieldError("mode", "权限必须是三位八进制数字，例如 644"))
		return
	}
	parsed, parseErr := strconv.ParseUint(modeText, 8, 32)
	if parseErr != nil || parsed > 0o777 {
		abortWithError(c, fieldError("mode", "权限必须是三位八进制数字，例如 644"))
		return
	}
	recursive, err := fileBodyBoolDefault(obj, "recursive", false)
	if err != nil {
		abortWithError(c, err)
		return
	}
	for _, raw := range paths {
		if sshSFTPNormalizePath(raw) == "/" {
			abortWithError(c, apperr.Forbidden("不能修改根目录权限"))
			return
		}
	}
	user := currentUserFrom(c)
	if err := s.sshSFTPValidateSession(c, user.ID, sessionID); err != nil {
		abortWithError(c, err)
		return
	}
	task := s.taskStart(user.ID, taskStartOptions{
		App: "ssh", Type: "mode", Title: fmt.Sprintf("SSH 设置权限（%d 个项目）", len(paths)), SessionID: sessionID,
	}, func(tctx *taskRunContext) (any, error) {
		return s.sshSFTPModeTask(user.ID, sessionID, paths, os.FileMode(parsed), recursive, tctx)
	})
	c.JSON(http.StatusAccepted, gin.H{"task": task})
}

func (s *serverState) handleSSHSFTPChown(c *gin.Context) {
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	sessionID, err := sshSFTPBodySessionID(obj)
	if err != nil {
		abortWithError(c, err)
		return
	}
	paths, err := sshSFTPBodyPaths(s, obj)
	if err != nil {
		abortWithError(c, err)
		return
	}
	uid, err := fileBodyIntValue(obj, "uid", 0, 4294967295, true, 0)
	if err != nil {
		abortWithError(c, err)
		return
	}
	gid, err := fileBodyIntValue(obj, "gid", 0, 4294967295, true, 0)
	if err != nil {
		abortWithError(c, err)
		return
	}
	recursive, err := fileBodyBoolDefault(obj, "recursive", false)
	if err != nil {
		abortWithError(c, err)
		return
	}
	for _, raw := range paths {
		if sshSFTPNormalizePath(raw) == "/" {
			abortWithError(c, apperr.Forbidden("不能修改根目录所属用户"))
			return
		}
	}
	user := currentUserFrom(c)
	if err := s.sshSFTPValidateSession(c, user.ID, sessionID); err != nil {
		abortWithError(c, err)
		return
	}
	task := s.taskStart(user.ID, taskStartOptions{
		App: "ssh", Type: "chown", Title: fmt.Sprintf("SSH 设置所属（%d 个项目）", len(paths)), SessionID: sessionID,
	}, func(tctx *taskRunContext) (any, error) {
		return s.sshSFTPChownTask(user.ID, sessionID, paths, int(uid), int(gid), recursive, tctx)
	})
	c.JSON(http.StatusAccepted, gin.H{"task": task})
}

func (s *serverState) handleSSHSFTPExists(c *gin.Context) {
	obj, err := readObject(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	sessionID, err := sshSFTPBodySessionID(obj)
	if err != nil {
		abortWithError(c, err)
		return
	}
	dirPath, err := sshSFTPBodyString(obj, "path", 4096)
	if err != nil {
		abortWithError(c, err)
		return
	}
	arr, err := sshArrayValue(obj, "names", true)
	if err != nil {
		abortWithError(c, err)
		return
	}
	if len(arr) < 1 {
		abortWithError(c, fieldError("names", "数值过小：期望 array >=1 项"))
		return
	}
	if limit := s.sshBulkLimit(); len(arr) > limit {
		abortWithError(c, fieldError("names", "一次最多操作 "+strconv.Itoa(limit)+" 项"))
		return
	}
	names := make([]string, 0, len(arr))
	for i, item := range arr {
		field := "names." + strconv.Itoa(i)
		raw, ok := item.(string)
		if !ok {
			abortWithError(c, invalidTypeError(field, "string", item, true))
			return
		}
		if err := checkStringRange(raw, field, 1, 255, "", ""); err != nil {
			abortWithError(c, err)
			return
		}
		clean, err := sshSFTPSanitizeName(raw)
		if err != nil {
			abortWithError(c, fieldError(field, err.Error()))
			return
		}
		names = append(names, clean)
	}
	user := currentUserFrom(c)
	sess, err := s.sshRuntime().sftp.get(c.Request.Context(), user.ID, sessionID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	dir := sshSFTPNormalizePath(dirPath)
	existing := make([]string, 0)
	for _, name := range names {
		_, exists, statErr := sshSFTPLstat(sess.sftp, sshSFTPJoinPath(dir, name))
		if statErr != nil {
			abortWithError(c, statErr)
			return
		}
		if exists {
			existing = append(existing, name)
		}
	}
	c.JSON(http.StatusOK, gin.H{"existing": existing})
}
