package httpapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/pkg/sftp"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

const (
	sshSFTPIdleTimeout      = 30 * 60 * 1000
	sshSFTPMaxSessionsUser  = 4
	sshSFTPMaxReadBytes     = 1_000_000
	sshSFTPMaxTimerDelayMs  = 2_147_483_647
	sshSFTPConnectTimeout   = 12 * time.Second
	sshSFTPDefaultReadyWait = 9 * time.Second
)

var errSSHFileTooLarge = errors.New("文件过大")

/* ------------------------------ 登录会话截止时间 ----------------------------- */

// sshSessionDeadline 返回会话当前有效截止时间；会话不存在、过期或账号不可用时返回 nil。
func sshSessionDeadline(ctx context.Context, s *serverState, sessionID string) *int64 {
	if s == nil || s.db == nil || sessionID == "" {
		return nil
	}
	now := timeutil.NowMs()
	row, err := s.db.Sessions.FindByID(ctx, sessionID)
	if err != nil || row == nil {
		return nil
	}
	_, maxLifetimeMs, _ := s.session.limits()
	deadline := row.ExpiresAt
	if maxDeadline := row.CreatedAt + maxLifetimeMs; maxDeadline < deadline {
		deadline = maxDeadline
	}
	if deadline <= now {
		return nil
	}
	user, err := s.db.Users.FindByID(ctx, row.UserID)
	if err != nil || user == nil || user.Status != "active" {
		return nil
	}
	return &deadline
}

/* --------------------------------- 会话管理 -------------------------------- */

type sftpManager struct {
	state           *serverState
	mu              sync.Mutex
	sessions        map[string]*sftpSession
	userCount       map[string]int
	hostGenerations map[string]uint64
}

func sshSFTPHostKey(userID, hostID string) string {
	return userID + "\x00" + hostID
}

func (m *sftpManager) hostGeneration(userID, hostID string) uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.hostGenerations[sshSFTPHostKey(userID, hostID)]
}

func (m *sftpManager) registerSession(sess *sftpSession, generation uint64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.hostGenerations[sshSFTPHostKey(sess.userID, sess.hostID)] != generation {
		return false
	}
	m.sessions[sess.id] = sess
	return true
}

type sftpSession struct {
	id        string
	userID    string
	sessionID string
	hostID    string
	conn      *sshConnection
	sftp      *sftp.Client

	// 以下字段由 manager.mu 保护
	closed      bool
	idleTimer   *time.Timer
	expiryTimer *time.Timer
	lastUsedAt  int64
	activeOps   int
}

func newSFTPManager(s *serverState) *sftpManager {
	return &sftpManager{
		state:           s,
		sessions:        make(map[string]*sftpSession),
		userCount:       make(map[string]int),
		hostGenerations: make(map[string]uint64),
	}
}

func (m *sftpManager) cleanup(sess *sftpSession) {
	if sess == nil {
		return
	}
	m.mu.Lock()
	if sess.closed {
		m.mu.Unlock()
		return
	}
	sess.closed = true
	delete(m.sessions, sess.id)
	if count := m.userCount[sess.userID]; count <= 1 {
		delete(m.userCount, sess.userID)
	} else {
		m.userCount[sess.userID] = count - 1
	}
	idle := sess.idleTimer
	expiry := sess.expiryTimer
	sess.idleTimer = nil
	sess.expiryTimer = nil
	m.mu.Unlock()
	if idle != nil {
		idle.Stop()
	}
	if expiry != nil {
		expiry.Stop()
	}
	if m.state != nil {
		if tm := m.state.taskManager(); tm != nil {
			tm.cancelSessionTasks(sess.id)
			// 等待任务执行器清理未完成的复制目标后再断开 SFTP 连接，避免留下半截文件。
			tm.waitSessionTasks(sess.id, 5*time.Second)
		}
	}
	if sess.sftp != nil {
		_ = sess.sftp.Close()
	}
	if sess.conn != nil {
		sess.conn.Close()
	}
}

func (m *sftpManager) closeSession(idValue string) {
	m.mu.Lock()
	sess := m.sessions[idValue]
	m.mu.Unlock()
	if sess != nil {
		m.cleanup(sess)
	}
}

func (m *sftpManager) idleTimeoutMs() int64 {
	minutes := 30
	if m != nil && m.state != nil {
		minutes = m.state.sshSettings().SFTPIdleTimeoutMinutes
	}
	if minutes <= 0 {
		minutes = 30
	}
	return int64(minutes) * 60_000
}

func (m *sftpManager) maxSessionsPerUser() int {
	limit := sshSFTPMaxSessionsUser
	if m != nil && m.state != nil {
		limit = m.state.sshSettings().MaxSFTPSessionsPerUser
	}
	if limit <= 0 {
		limit = sshSFTPMaxSessionsUser
	}
	return limit
}

func (m *sftpManager) touch(sess *sftpSession) {
	m.mu.Lock()
	if sess.closed {
		m.mu.Unlock()
		return
	}
	sess.lastUsedAt = timeutil.NowMs()
	if sess.idleTimer != nil {
		sess.idleTimer.Stop()
	}
	timeout := m.idleTimeoutMs()
	sess.idleTimer = time.AfterFunc(time.Duration(timeout)*time.Millisecond, func() {
		m.idleExpired(sess)
	})
	m.mu.Unlock()
}

// idleExpired 在空闲到期时回收会话；仍有传输在进行则重新计时，避免大文件传输被误杀。
func (m *sftpManager) idleExpired(sess *sftpSession) {
	m.mu.Lock()
	if sess.closed {
		m.mu.Unlock()
		return
	}
	if sess.activeOps > 0 {
		if sess.idleTimer != nil {
			sess.idleTimer.Stop()
		}
		timeout := m.idleTimeoutMs()
		sess.idleTimer = time.AfterFunc(time.Duration(timeout)*time.Millisecond, func() {
			m.idleExpired(sess)
		})
		m.mu.Unlock()
		return
	}
	m.mu.Unlock()
	m.closeSession(sess.id)
}

func (m *sftpManager) beginActivity(sess *sftpSession) bool {
	if sess == nil {
		return false
	}
	m.mu.Lock()
	ok := false
	if !sess.closed {
		sess.activeOps++
		ok = true
	}
	m.mu.Unlock()
	return ok
}

// markClosed 在不关闭连接的情况下标记会话正在关闭，避免新任务继续占用。
func (m *sftpManager) isClosed(sess *sftpSession) bool {
	if sess == nil {
		return true
	}
	m.mu.Lock()
	closed := sess.closed
	m.mu.Unlock()
	return closed
}

func (m *sftpManager) endActivity(sess *sftpSession) {
	if sess == nil {
		return
	}
	m.mu.Lock()
	if sess.activeOps > 0 {
		sess.activeOps--
	}
	m.mu.Unlock()
	m.touch(sess)
}

func (m *sftpManager) scheduleExpiry(sess *sftpSession) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	deadline := sshSessionDeadline(ctx, m.state, sess.sessionID)
	cancel()

	m.mu.Lock()
	if sess.closed {
		m.mu.Unlock()
		return
	}
	if sess.expiryTimer != nil {
		sess.expiryTimer.Stop()
		sess.expiryTimer = nil
	}
	if deadline == nil {
		m.mu.Unlock()
		m.cleanup(sess)
		return
	}
	remaining := *deadline - timeutil.NowMs()
	if remaining <= 0 {
		m.mu.Unlock()
		m.cleanup(sess)
		return
	}
	if remaining > sshSFTPMaxTimerDelayMs {
		remaining = sshSFTPMaxTimerDelayMs
	}
	sess.expiryTimer = time.AfterFunc(time.Duration(remaining)*time.Millisecond, func() {
		m.mu.Lock()
		sess.expiryTimer = nil
		closed := sess.closed
		m.mu.Unlock()
		if !closed {
			m.scheduleExpiry(sess)
		}
	})
	m.mu.Unlock()
}

func (m *sftpManager) get(ctx context.Context, userID, idValue string) (*sftpSession, error) {
	m.mu.Lock()
	sess := m.sessions[idValue]
	m.mu.Unlock()
	if sess == nil || sess.userID != userID {
		return nil, apperr.NotFound("SFTP 会话不存在或已过期")
	}
	if sshSessionDeadline(ctx, m.state, sess.sessionID) == nil {
		m.cleanup(sess)
		return nil, apperr.Unauthorized("登录状态已失效，请重新登录")
	}
	m.touch(sess)
	return sess, nil
}

func (m *sftpManager) createSession(ctx context.Context, userID, hostID, loginSessionID string) (string, error) {
	m.mu.Lock()
	var evict *sftpSession
	if m.userCount[userID] >= m.maxSessionsPerUser() {
		// 页面异常关闭/网络中断可能遗留旧会话，淘汰空闲超过一段时间的会话，
		// 避免同一用户在多端场景下被旧会话长期锁死；仍在活跃使用的会话不抢占。
		now := timeutil.NowMs()
		const staleGraceMs = 60_000
		for _, item := range m.sessions {
			if item.userID != userID {
				continue
			}
			if now-item.lastUsedAt < staleGraceMs {
				continue
			}
			if evict == nil || item.lastUsedAt < evict.lastUsedAt {
				evict = item
			}
		}
	}
	m.mu.Unlock()
	if evict != nil {
		m.cleanup(evict)
	}
	m.mu.Lock()
	if m.userCount[userID] >= m.maxSessionsPerUser() {
		m.mu.Unlock()
		return "", apperr.BadRequest("SFTP 会话过多，请先关闭旧文件管理器")
	}
	m.userCount[userID]++
	m.mu.Unlock()
	reserved := true
	releaseSlot := func() {
		m.mu.Lock()
		if count := m.userCount[userID]; count <= 1 {
			delete(m.userCount, userID)
		} else {
			m.userCount[userID] = count - 1
		}
		m.mu.Unlock()
	}
	defer func() {
		if reserved {
			releaseSlot()
		}
	}()
	generation := m.hostGeneration(userID, hostID)

	cfg, err := m.state.sshResolveConnectConfig(ctx, userID, hostID)
	if err != nil {
		return "", err
	}
	if sshSessionDeadline(ctx, m.state, loginSessionID) == nil {
		return "", apperr.Unauthorized("登录状态已失效，请重新登录")
	}

	sshCfg := m.state.sshSettings()
	connectTimeout := time.Duration(sshCfg.ConnectTimeoutSeconds) * time.Second
	connectCtx, cancel := context.WithTimeout(ctx, connectTimeout+3*time.Second)
	defer cancel()
	conn, err := m.state.sshDial(connectCtx, cfg, connectTimeout)
	if err != nil {
		return "", sshWrapConnectError(err)
	}

	type sftpResult struct {
		client *sftp.Client
		err    error
	}
	ch := make(chan sftpResult, 1)
	go func() {
		sc, err := sftp.NewClient(conn.client)
		ch <- sftpResult{client: sc, err: err}
	}()
	var client *sftp.Client
	select {
	case result := <-ch:
		if result.err != nil {
			conn.Close()
			return "", apperr.BadRequest("SFTP 连接失败：" + result.err.Error())
		}
		client = result.client
	case <-connectCtx.Done():
		conn.Close()
		if errors.Is(connectCtx.Err(), context.DeadlineExceeded) {
			return "", apperr.BadRequest("SFTP 连接超时")
		}
		return "", apperr.BadRequest("SFTP 连接已取消")
	}

	sess := &sftpSession{
		id: id.New(), userID: userID, sessionID: loginSessionID, hostID: hostID,
		conn: conn, sftp: client,
	}
	if !m.registerSession(sess, generation) {
		_ = client.Close()
		conn.Close()
		return "", apperr.BadRequest("SSH 配置已变更，请重新打开 SFTP")
	}
	reserved = false
	m.touch(sess)
	m.scheduleExpiry(sess)

	go func() {
		_ = client.Wait()
		m.cleanup(sess)
	}()
	go func() {
		_ = conn.client.Wait()
		m.cleanup(sess)
	}()
	return sess.id, nil
}

func sshWrapConnectError(err error) error {
	var appErr *apperr.Error
	if errors.As(err, &appErr) {
		return appErr
	}
	if mapped := bmkMapNetworkError(err); mapped != nil {
		if m, ok := mapped.(*apperr.Error); ok {
			return m
		}
	}
	return apperr.BadRequest("连接失败：" + err.Error())
}

func (m *sftpManager) closeAll() {
	m.mu.Lock()
	list := make([]*sftpSession, 0, len(m.sessions))
	for _, sess := range m.sessions {
		list = append(list, sess)
	}
	m.mu.Unlock()
	for _, sess := range list {
		m.cleanup(sess)
	}
}

func (m *sftpManager) closeUser(userID string) {
	m.mu.Lock()
	list := make([]*sftpSession, 0)
	for _, sess := range m.sessions {
		if sess.userID == userID {
			list = append(list, sess)
		}
	}
	m.mu.Unlock()
	for _, sess := range list {
		m.cleanup(sess)
	}
}

func (m *sftpManager) closeLoginSession(sessionID string) {
	m.mu.Lock()
	list := make([]*sftpSession, 0)
	for _, sess := range m.sessions {
		if sess.sessionID == sessionID {
			list = append(list, sess)
		}
	}
	m.mu.Unlock()
	for _, sess := range list {
		m.cleanup(sess)
	}
}

func (m *sftpManager) closeHost(userID, hostID string) {
	if hostID == "" {
		return
	}
	m.mu.Lock()
	m.hostGenerations[sshSFTPHostKey(userID, hostID)]++
	list := make([]*sftpSession, 0)
	for _, sess := range m.sessions {
		if sess.userID == userID && sess.hostID == hostID {
			list = append(list, sess)
		}
	}
	m.mu.Unlock()
	for _, sess := range list {
		m.cleanup(sess)
	}
}

func (m *sftpManager) closeOtherSessions(userID, keepSessionID string) {
	m.mu.Lock()
	list := make([]*sftpSession, 0)
	for _, sess := range m.sessions {
		if sess.userID == userID && sess.sessionID != keepSessionID {
			list = append(list, sess)
		}
	}
	m.mu.Unlock()
	for _, sess := range list {
		m.cleanup(sess)
	}
}

/* ------------------------------- 路径与文件工具 ----------------------------- */

// sshSFTPNormalizePath 对齐 Node path.posix.normalize 的绝对路径规范化行为，
// 并统一去除尾部斜杠（根目录除外），避免同一个路径因尾斜杠出现不同比较结果。
func sshSFTPNormalizePath(input string) string {
	value := noteTrimSpace(input)
	if value == "" {
		value = "/"
	}
	if !strings.HasPrefix(value, "/") {
		value = "/" + value
	}
	cleaned := path.Clean(value)
	if cleaned == "." || cleaned == "" {
		cleaned = "/"
	}
	return cleaned
}

// sshSFTPIsInternalArtifactName 识别 SFTP 上 Haven 自己产生的隐藏临时/备份产物。
func sshSFTPIsInternalArtifactName(name string) bool {
	if strings.HasPrefix(name, ".haven-ow-") {
		return true
	}
	return strings.HasPrefix(name, ".haven-") && strings.HasSuffix(name, ".tmp")
}

// sshSFTPPathWithin 判断 candidate 是否等于 ancestor 或位于其目录树内（参数应为规范化路径）。
func sshSFTPPathWithin(ancestor, candidate string) bool {
	a := sshSFTPNormalizePath(ancestor)
	c := sshSFTPNormalizePath(candidate)
	if a == "/" {
		return true
	}
	if a == c {
		return true
	}
	return len(c) > len(a) && strings.HasPrefix(c, a) && c[len(a)] == '/'
}

// sshSFTPCanonicalPath 解析父目录中的符号链接，得到用于目录项身份比较的规范路径；
// 叶子节点保留原名，因为符号链接本身与其指向的目标是不同目录项。
func sshSFTPCanonicalPath(sftpClient *sftp.Client, target string) string {
	normalized := sshSFTPNormalizePath(target)
	if normalized == "/" || sftpClient == nil {
		return normalized
	}
	parent := sshSFTPNormalizePath(path.Dir(normalized))
	base := path.Base(normalized)
	if parent == "/" {
		return sshSFTPJoinPath("/", base)
	}
	return sshSFTPJoinPath(sshSFTPCanonicalPathFull(sftpClient, parent), base)
}

// sshSFTPCanonicalPathFull 逐段解析路径中的所有符号链接（包括叶子节点）。
func sshSFTPCanonicalPathFull(sftpClient *sftp.Client, target string) string {
	normalized := sshSFTPNormalizePath(target)
	if normalized == "/" || sftpClient == nil {
		return normalized
	}
	return sshSFTPCanonicalPathResolve(sftpClient, normalized, 0)
}

func sshSFTPCanonicalPathResolve(sftpClient *sftp.Client, target string, depth int) string {
	if target == "/" || depth > 16 {
		return target
	}
	segments := strings.Split(strings.TrimPrefix(target, "/"), "/")
	resolved := "/"
	for i, seg := range segments {
		if seg == "" || seg == "." {
			continue
		}
		candidate := sshSFTPJoinPath(resolved, seg)
		info, err := sftpClient.Lstat(candidate)
		if err != nil {
			rest := strings.Join(segments[i:], "/")
			if rest == "" {
				return resolved
			}
			return sshSFTPJoinPath(resolved, rest)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			link, err := sftpClient.ReadLink(candidate)
			if err == nil && strings.TrimSpace(link) != "" {
				var next string
				if strings.HasPrefix(link, "/") {
					next = sshSFTPNormalizePath(link)
				} else {
					next = sshSFTPNormalizePath(path.Join(resolved, link))
				}
				if i+1 < len(segments) {
					next = sshSFTPNormalizePath(path.Join(next, strings.Join(segments[i+1:], "/")))
				}
				return sshSFTPCanonicalPathResolve(sftpClient, next, depth+1)
			}
		}
		resolved = candidate
	}
	return resolved
}

func sshSFTPPathSame(sftpClient *sftp.Client, a, b string) bool {
	na, nb := sshSFTPNormalizePath(a), sshSFTPNormalizePath(b)
	if na == nb {
		return true
	}
	return sshSFTPCanonicalPath(sftpClient, na) == sshSFTPCanonicalPath(sftpClient, nb)
}

// sshSFTPPathContains 判断 ancestor 是否等于或包含 candidate（同时比较完整解析符号链接后的路径）。
func sshSFTPPathContains(sftpClient *sftp.Client, ancestor, candidate string) bool {
	if sshSFTPPathWithin(ancestor, candidate) {
		return true
	}
	return sshSFTPPathWithin(
		sshSFTPCanonicalPathFull(sftpClient, ancestor),
		sshSFTPCanonicalPathFull(sftpClient, candidate),
	)
}

// sshSFTPNormalizeBatchPaths 对批量路径去重并折叠父子重叠项，保持首次出现顺序。
func sshSFTPNormalizeBatchPaths(paths []string) []string {
	unique := make([]string, 0, len(paths))
	seen := make(map[string]struct{}, len(paths))
	for _, raw := range paths {
		target := sshSFTPNormalizePath(raw)
		if _, ok := seen[target]; ok {
			continue
		}
		seen[target] = struct{}{}
		unique = append(unique, target)
	}
	out := make([]string, 0, len(unique))
	for i, target := range unique {
		contained := false
		for j, other := range unique {
			if i == j {
				continue
			}
			if sshSFTPPathWithin(other, target) {
				contained = true
				break
			}
		}
		if !contained {
			out = append(out, target)
		}
	}
	return out
}

// sshSFTPJoinPath 对齐旧 joinPath(base, name)。
func sshSFTPJoinPath(base, name string) string {
	return sshSFTPNormalizePath(path.Join(sshSFTPNormalizePath(base), name))
}

func sshSFTPSanitizeName(name string) (string, error) {
	value := noteTrimSpace(name)
	if value == "" || value == "." || value == ".." ||
		strings.ContainsAny(value, "/\\\x00") || jsLength(value) > 255 || len(value) > 255 ||
		sshSFTPIsInternalArtifactName(value) {
		return "", apperr.BadRequest("名称不合法")
	}
	return value, nil
}

func sshSFTPIsProbablyText(buffer []byte) bool {
	if len(buffer) == 0 {
		return true
	}
	sample := buffer
	if len(sample) > 8192 {
		sample = sample[:8192]
	}
	control := 0
	for _, b := range sample {
		if b == 0 {
			return false
		}
		// 允许常见文本控制符（制表、换行、回车、换页、退格、ESC、BEL）
		if b < 0x20 && b != '\t' && b != '\n' && b != '\r' && b != '\f' && b != '\b' && b != 0x1b && b != 0x07 {
			control++
		}
	}
	// 大量不可见控制字符通常意味着二进制文件
	return control*20 <= len(sample)
}

func sshSFTPPermissionText(mode os.FileMode) string {
	bits := []struct {
		bit  os.FileMode
		char byte
	}{
		{0o400, 'r'}, {0o200, 'w'}, {0o100, 'x'},
		{0o040, 'r'}, {0o020, 'w'}, {0o010, 'x'},
		{0o004, 'r'}, {0o002, 'w'}, {0o001, 'x'},
	}
	out := make([]byte, 0, 9)
	for _, item := range bits {
		if mode&item.bit != 0 {
			out = append(out, item.char)
		} else {
			out = append(out, '-')
		}
	}
	return string(out)
}

func sshSFTPStat(sftpClient *sftp.Client, target string) (os.FileInfo, error) {
	return sftpClient.Stat(sshSFTPNormalizePath(target))
}

func sshSFTPReadFile(sftpClient *sftp.Client, target string, maxBytes int64) ([]byte, error) {
	file, err := sftpClient.Open(sshSFTPNormalizePath(target))
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return nil, apperr.BadRequest("目录不能读取为文件")
	}
	if info.Size() > maxBytes {
		return nil, errSSHFileTooLarge
	}
	chunks := make([][]byte, 0)
	var total int64
	buf := make([]byte, 64*1024)
	for {
		size := maxBytes - total + 1
		if size <= 0 {
			return nil, errSSHFileTooLarge
		}
		n := len(buf)
		if int64(n) > size {
			n = int(size)
		}
		read, readErr := file.Read(buf[:n])
		if read > 0 {
			total += int64(read)
			if total > maxBytes {
				return nil, errSSHFileTooLarge
			}
			chunk := make([]byte, read)
			copy(chunk, buf[:read])
			chunks = append(chunks, chunk)
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return nil, readErr
		}
		if read == 0 {
			break
		}
	}
	out := make([]byte, 0, total)
	for _, chunk := range chunks {
		out = append(out, chunk...)
	}
	return out, nil
}

func sshSFTPWriteFile(sftpClient *sftp.Client, target string, data []byte) error {
	file, err := sftpClient.OpenFile(sshSFTPNormalizePath(target), os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return err
	}
	written := 0
	for written < len(data) {
		n, err := file.Write(data[written:])
		if err != nil {
			_ = file.Close()
			return err
		}
		if n <= 0 {
			_ = file.Close()
			return io.ErrShortWrite
		}
		written += n
	}
	return file.Close()
}

func sshSFTPTempPath(target string) string {
	normalized := sshSFTPNormalizePath(target)
	dir := path.Dir(normalized)
	return path.Join(dir, ".haven-"+id.New()+".tmp")
}

// sshSFTPRenameOverwrite 优先使用 POSIX rename 覆盖目标；服务端不支持时退回普通 rename。
func sshSFTPRenameOverwrite(sftpClient *sftp.Client, from, to string) error {
	from = sshSFTPNormalizePath(from)
	to = sshSFTPNormalizePath(to)
	if err := sftpClient.PosixRename(from, to); err == nil {
		return nil
	}
	return sftpClient.Rename(from, to)
}

// sshSFTPWithOverwrite 在覆盖已有目标前先将其改名到同目录隐藏备份目录，
// 操作成功后清理备份，失败时删除新目标并恢复旧目标，避免覆盖失败丢失原数据。
func sshSFTPWithOverwrite(sftpClient *sftp.Client, target string, action func() error) error {
	target = sshSFTPNormalizePath(target)
	if _, exists, err := sshSFTPLstat(sftpClient, target); err != nil {
		return err
	} else if !exists {
		return action()
	}
	backupDir := path.Join(path.Dir(target), ".haven-ow-"+id.New())
	backupItem := path.Join(backupDir, "item")
	metaPath := path.Join(backupDir, "meta")
	if err := sftpClient.Mkdir(backupDir); err != nil {
		return err
	}
	_ = sftpClient.Chmod(backupDir, 0o700)
	if err := sshSFTPWriteFile(sftpClient, metaPath, []byte(path.Base(target))); err != nil {
		_ = sshSFTPRemovePath(sftpClient, backupDir)
		return err
	}
	if err := sftpClient.Rename(target, backupItem); err != nil {
		_ = sshSFTPRemovePath(sftpClient, backupDir)
		return err
	}
	actionErr := action()
	if actionErr == nil {
		_ = sshSFTPRemovePath(sftpClient, backupDir)
		return nil
	}
	var partial interface{ PartialSuccess() bool }
	if errors.As(actionErr, &partial) && partial.PartialSuccess() {
		// 新目标已完整写入（例如移动时复制成功但清理源失败），保留新目标作为数据副本。
		_ = sshSFTPRemovePath(sftpClient, backupDir)
		return actionErr
	}
	rollbackErrs := []error{actionErr}
	if _, exists, statErr := sshSFTPLstat(sftpClient, target); statErr != nil {
		rollbackErrs = append(rollbackErrs, statErr)
	} else if exists {
		if rmErr := sshSFTPRemovePath(sftpClient, target); rmErr != nil {
			rollbackErrs = append(rollbackErrs, rmErr)
		}
	}
	if restoreErr := sftpClient.Rename(backupItem, target); restoreErr != nil {
		rollbackErrs = append(rollbackErrs, fmt.Errorf("覆盖失败且回滚不完整，原目标已保留在隐藏备份目录 %s: %w", path.Base(backupDir), restoreErr))
		return errors.Join(rollbackErrs...)
	}
	_ = sshSFTPRemovePath(sftpClient, backupDir)
	return actionErr
}

// sshSFTPFollowSymlink 解析目标文件自身可能是符号链接的情况，写入其真实目标而不是替换链接本身。
func sshSFTPFollowSymlink(sftpClient *sftp.Client, target string) (string, error) {
	current := sshSFTPNormalizePath(target)
	for depth := 0; depth < 16; depth++ {
		info, err := sftpClient.Lstat(current)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return current, nil
			}
			return "", err
		}
		if info.Mode()&os.ModeSymlink == 0 {
			return current, nil
		}
		link, err := sftpClient.ReadLink(current)
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(link) == "" {
			return "", apperr.BadRequest("符号链接目标无效")
		}
		if strings.HasPrefix(link, "/") {
			current = sshSFTPNormalizePath(link)
		} else {
			current = sshSFTPNormalizePath(path.Join(path.Dir(current), link))
		}
	}
	return "", apperr.BadRequest("符号链接层级过深")
}

// sshSFTPWriteFileAtomic 先写同目录临时文件再原子替换，失败时保留原文件并清理临时文件。
func sshSFTPWriteFileAtomic(sftpClient *sftp.Client, target string, data []byte) error {
	normalized, err := sshSFTPFollowSymlink(sftpClient, target)
	if err != nil {
		return err
	}
	var oldMode os.FileMode
	var hasMode bool
	if info, statErr := sftpClient.Stat(normalized); statErr == nil {
		if info.IsDir() {
			return apperr.BadRequest("目录不能作为文件保存")
		}
		oldMode = info.Mode().Perm()
		hasMode = true
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return statErr
	}
	tmp := sshSFTPTempPath(normalized)
	if err := sshSFTPWriteFile(sftpClient, tmp, data); err != nil {
		_ = sftpClient.Remove(tmp)
		return err
	}
	if hasMode {
		if err := sftpClient.Chmod(tmp, oldMode); err != nil {
			_ = sftpClient.Remove(tmp)
			return err
		}
	}
	if err := sshSFTPWithOverwrite(sftpClient, normalized, func() error {
		return sshSFTPRenameOverwrite(sftpClient, tmp, normalized)
	}); err != nil {
		_ = sftpClient.Remove(tmp)
		return err
	}
	return nil
}

func sshSFTPRename(sftpClient *sftp.Client, from, to string) error {
	return sshSFTPRenameOverwrite(sftpClient, from, to)
}

func sshSFTPRemovePath(sftpClient *sftp.Client, target string) error {
	target = sshSFTPNormalizePath(target)
	info, err := sftpClient.Lstat(target)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return sftpClient.Remove(target)
	}
	entries, err := sftpClient.ReadDir(target)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if name == "." || name == ".." {
			continue
		}
		if err := sshSFTPRemovePath(sftpClient, sshSFTPJoinPath(target, name)); err != nil {
			return err
		}
	}
	return sftpClient.RemoveDirectory(target)
}

func sshSFTPResolveSymlink(sftpClient *sftp.Client, dir string, item *sshRemoteItem) {
	linkPath := sshSFTPJoinPath(dir, item.Name)
	target, err := sftpClient.ReadLink(linkPath)
	if err != nil {
		item.LinkBroken = true
		item.LinkTargetType = "unknown"
		return
	}
	item.LinkTarget = &target
	if target == "" {
		item.LinkBroken = true
		item.LinkTargetType = "unknown"
		return
	}
	var resolved string
	if strings.HasPrefix(target, "/") {
		resolved = sshSFTPNormalizePath(target)
	} else {
		resolved = sshSFTPNormalizePath(path.Join(path.Dir(linkPath), target))
	}
	info, err := sftpClient.Stat(resolved)
	if err != nil {
		item.Type = "file"
		item.LinkTargetType = "unknown"
		item.LinkBroken = true
		return
	}
	if info.IsDir() {
		item.Type = "dir"
		item.LinkTargetType = "dir"
		item.Size = 0
	} else if info.Mode().IsRegular() {
		item.Type = "file"
		item.LinkTargetType = "file"
		item.Size = info.Size()
	} else {
		item.Type = "file"
		item.LinkTargetType = "unknown"
		item.LinkBroken = true
	}
	if mtime := info.ModTime().Unix() * 1000; mtime > 0 {
		item.Mtime = mtime
	}
}

func sshSFTPListDir(sftpClient *sftp.Client, target string) ([]sshRemoteItem, error) {
	target = sshSFTPNormalizePath(target)
	list, err := sftpClient.ReadDir(target)
	if err != nil {
		return nil, err
	}
	items := make([]sshRemoteItem, 0, len(list))
	for _, info := range list {
		name := info.Name()
		if name == "." || name == ".." || sshSFTPIsInternalArtifactName(name) {
			continue
		}
		isDir := info.IsDir()
		mode := info.Mode()
		isSymlink := mode&os.ModeSymlink != 0
		perm := mode.Perm()
		uid, gid := 0, 0
		if stat, ok := info.Sys().(*sftp.FileStat); ok && stat != nil {
			uid = int(stat.UID)
			gid = int(stat.GID)
		}
		size := info.Size()
		if isDir || isSymlink {
			size = 0
		}
		fileType := "file"
		if isSymlink {
			fileType = "symlink"
		} else if isDir {
			fileType = "dir"
		}
		typ := "file"
		if isDir {
			typ = "dir"
		}
		mtime := info.ModTime().Unix() * 1000
		nlink := 1
		items = append(items, sshRemoteItem{
			Name:     name,
			Type:     typ,
			FileType: fileType,
			Size:     size,
			Mtime:    mtime,
			Mode:     fmt.Sprintf("%03o", uint32(perm)),
			ModeText: sshSFTPPermissionText(perm),
			UID:      uid,
			GID:      gid,
			Nlink:    nlink,
			HardLink: false,
		})
	}
	linkIndexes := make([]int, 0)
	for i := range items {
		if items[i].FileType == "symlink" {
			linkIndexes = append(linkIndexes, i)
			if len(linkIndexes) >= 200 {
				break
			}
		}
	}
	if len(linkIndexes) > 0 {
		// 符号链接解析是逐条 RTT，并发处理以降低高延迟链路下的列表耗时。
		const maxConcurrent = 8
		sem := make(chan struct{}, maxConcurrent)
		var wg sync.WaitGroup
		for _, index := range linkIndexes {
			wg.Add(1)
			sem <- struct{}{}
			go func(i int) {
				defer wg.Done()
				defer func() { <-sem }()
				sshSFTPResolveSymlink(sftpClient, target, &items[i])
			}(index)
		}
		wg.Wait()
	}
	return items, nil
}

/* -------------------------- UTF-8 增量解码（终端用） ------------------------- */

/* -------------------------- UTF-8 增量解码（终端用） ------------------------- */

type sshUTF8Decoder struct {
	buf []byte
}

func (d *sshUTF8Decoder) Write(p []byte) string {
	if len(p) == 0 {
		return ""
	}
	d.buf = append(d.buf, p...)
	var out strings.Builder
	for len(d.buf) > 0 {
		if !utf8.FullRune(d.buf) {
			break
		}
		r, size := utf8.DecodeRune(d.buf)
		out.WriteRune(r)
		d.buf = d.buf[size:]
	}
	return out.String()
}

func (d *sshUTF8Decoder) End() string {
	if len(d.buf) == 0 {
		return ""
	}
	rest := d.buf
	d.buf = nil
	var out strings.Builder
	for len(rest) > 0 {
		r, size := utf8.DecodeRune(rest)
		out.WriteRune(r)
		rest = rest[size:]
	}
	return out.String()
}
