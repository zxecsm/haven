package httpapi

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/config"
	"github.com/zxecsm/haven/backend/internal/utils/batch"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/secret"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

/* ------------------------------- 每实例运行时 ------------------------------ */

type sshRuntimeState struct {
	testLimiter *memoryRateLimiter
	terminal    *terminalManager
	sftp        *sftpManager
}

var sshRuntimeStore sync.Map // *serverState -> *sshRuntimeState

func (s *serverState) sshRuntime() *sshRuntimeState {
	if v, ok := sshRuntimeStore.Load(s); ok {
		return v.(*sshRuntimeState)
	}
	rt := &sshRuntimeState{}
	rt.testLimiter = newMemoryRateLimiter(func() rateLimitConfig {
		cfg := s.config.Get()
		return rateLimitConfig{
			limit:    cfg.RateLimits.SSHTestPerMinute,
			windowMs: 60_000,
			detail:   fmt.Sprintf("SSH 测试每分钟最多 %d 次，请稍后再试", cfg.RateLimits.SSHTestPerMinute),
		}
	}, func(c *gin.Context) string {
		if user := currentUserFrom(c); user != nil {
			return user.ID
		}
		return requestClientIP(c)
	}, false)
	rt.terminal = newTerminalManager(s)
	rt.sftp = newSFTPManager(s)
	actual, _ := sshRuntimeStore.LoadOrStore(s, rt)
	return actual.(*sshRuntimeState)
}

func (s *serverState) sshLimits() config.LimitsSSH {
	if s == nil || s.config == nil {
		return config.LimitsSSH{
			Hosts: 1000, Groups: 200, GroupDepth: 4, QuickGroups: 100,
			QuickCommandsPerGroup: 200, QuickCommandsTotal: 2000,
		}
	}
	return s.config.Get().Limits.SSH
}

func (s *serverState) sshBulkAssert(count int) error {
	return batch.AssertBulkSize(count, "项")
}

/* --------------------------------- 加密凭据 -------------------------------- */

func sshNormalizeSecret(sec sshSecret) sshSecret {
	out := sshSecret{}
	if sec.Password != "" {
		out.Password = sec.Password
	}
	if sec.PrivateKey != "" {
		out.PrivateKey = sec.PrivateKey
	}
	if sec.Passphrase != "" {
		out.Passphrase = sec.Passphrase
	}
	return out
}

func sshAssertActiveCredential(authType string, sec sshSecret) error {
	if authType == "password" {
		if sec.Password == "" {
			return apperr.BadRequest("请输入密码")
		}
		return nil
	}
	if sec.PrivateKey == "" {
		return apperr.BadRequest("请粘贴私钥")
	}
	return nil
}

func (s *serverState) sshEncryptSecretValue(sec sshSecret) (string, error) {
	cfg := s.config.Get()
	normalized := sshNormalizeSecret(sec)
	payload, err := secret.Encrypt(normalized, cfg.SecretKeys.Current, cfg.SecretKeys.Keys)
	if err != nil {
		return "", apperr.New("INTERNAL_ERROR", "服务器内部错误", 500, "SSH 凭据加密失败")
	}
	return payload, nil
}

func (s *serverState) sshDecryptSecretValue(payload string) (sshSecret, error) {
	cfg := s.config.Get()
	sec, err := secret.Decrypt[sshSecret](payload, cfg.SecretKeys.Keys)
	if err != nil {
		return sshSecret{}, apperr.BadRequest("SSH 凭据解密失败，请重新保存")
	}
	return sshNormalizeSecret(sec), nil
}

func (s *serverState) sshBuildSecret(authType string, sec sshSecret) (string, error) {
	normalized := sshNormalizeSecret(sec)
	if err := sshAssertActiveCredential(authType, normalized); err != nil {
		return "", err
	}
	return s.sshEncryptSecretValue(normalized)
}

/* -------------------------------- 输出映射 -------------------------------- */

func sshToPublicGroup(row *sshGroupRow) sshPublicGroup {
	return sshPublicGroup{
		ID:        row.ID,
		ParentID:  sshStringPtr(row.ParentID),
		Name:      row.Name,
		SortOrder: row.SortOrder,
	}
}

func sshToPublicHost(row *sshHostRow) sshPublicHost {
	return sshPublicHost{
		ID:        row.ID,
		GroupID:   sshStringPtr(row.GroupID),
		Title:     row.Title,
		Host:      row.Host,
		Port:      row.Port,
		Username:  row.Username,
		AuthType:  row.AuthType,
		HasSecret: len(row.Secret) > 0,
		CreatedAt: row.CreatedAt,
		UpdatedAt: row.UpdatedAt,
	}
}

/* ------------------------------- 主机字段校验 ------------------------------ */

type sshHostFields struct {
	Title    string
	Host     string
	Port     int
	Username string
	AuthType string
}

func sshValidateHostFields(titleRaw, hostRaw string, port int, usernameRaw, authType string) (sshHostFields, error) {
	title := truncateString(noteTrimSpace(titleRaw), 100)
	host := noteTrimSpace(hostRaw)
	username := noteTrimSpace(usernameRaw)
	if title == "" {
		return sshHostFields{}, apperr.BadRequest("名称不能为空")
	}
	if host == "" || strings.IndexFunc(host, unicode.IsSpace) >= 0 || jsLength(host) > 255 {
		return sshHostFields{}, apperr.BadRequest("主机地址不合法")
	}
	if username == "" || jsLength(username) > 100 {
		return sshHostFields{}, apperr.BadRequest("用户名不合法")
	}
	if port < 1 || port > 65535 {
		return sshHostFields{}, apperr.BadRequest("端口不合法")
	}
	if authType != "password" && authType != "key" {
		return sshHostFields{}, apperr.BadRequest("认证方式不支持")
	}
	return sshHostFields{Title: title, Host: host, Port: port, Username: username, AuthType: authType}, nil
}

func sshNullStringEqual(ns sql.NullString, ptr *string) bool {
	if !ns.Valid {
		return ptr == nil
	}
	return ptr != nil && ns.String == *ptr
}

func sshPathKey(path []string) string {
	return strings.Join(path, "\x00")
}

func sshBuildGroupPathMap(groups []*sshGroupRow) map[string][]string {
	byID := make(map[string]*sshGroupRow, len(groups))
	for _, group := range groups {
		byID[group.ID] = group
	}
	paths := make(map[string][]string, len(groups))
	var resolve func(id string, seen map[string]bool) []string
	resolve = func(id string, seen map[string]bool) []string {
		if existing, ok := paths[id]; ok {
			return existing
		}
		group := byID[id]
		if group == nil || seen[id] {
			return nil
		}
		seen[id] = true
		var parent []string
		if group.ParentID.Valid && group.ParentID.String != "" {
			parent = resolve(group.ParentID.String, seen)
		}
		path := make([]string, 0, len(parent)+1)
		path = append(path, parent...)
		path = append(path, group.Name)
		paths[id] = path
		return path
	}
	for _, group := range groups {
		resolve(group.ID, make(map[string]bool))
	}
	return paths
}

/* ------------------------------ 分组层级校验 ------------------------------ */

func sshGroupParentPtr(ns sql.NullString) *string {
	if !ns.Valid {
		return nil
	}
	v := ns.String
	return &v
}

func (s *serverState) sshAssertGroup(ctx context.Context, q sshSQL, userID string, groupID *string) error {
	if groupID == nil {
		return nil
	}
	row, err := sshGroupFindOwned(ctx, q, userID, *groupID)
	if err != nil {
		return err
	}
	if row == nil {
		return apperr.BadRequest("分组不存在")
	}
	return nil
}

func (s *serverState) sshAssertGroupDepth(ctx context.Context, q sshSQL, userID string, parentID *string) error {
	limit := s.sshLimits().GroupDepth
	depth := 0
	cursor := parentID
	for cursor != nil {
		depth++
		if depth >= limit {
			return apperr.BadRequest(fmt.Sprintf("分组最多嵌套 %d 层", limit))
		}
		row, err := sshGroupFindOwned(ctx, q, userID, *cursor)
		if err != nil {
			return err
		}
		if row == nil {
			return apperr.BadRequest("父分组不存在")
		}
		cursor = sshGroupParentPtr(row.ParentID)
	}
	return nil
}

func (s *serverState) sshGroupDepth(ctx context.Context, q sshSQL, userID string, parentID *string) (int, error) {
	depth := 0
	cursor := parentID
	for cursor != nil {
		depth++
		row, err := sshGroupFindOwned(ctx, q, userID, *cursor)
		if err != nil {
			return 0, err
		}
		if row == nil {
			return 0, apperr.BadRequest("父分组不存在")
		}
		cursor = sshGroupParentPtr(row.ParentID)
	}
	return depth, nil
}

func (s *serverState) sshAssertGroupParent(ctx context.Context, q sshSQL, userID, idValue, parentID string) error {
	if parentID == idValue {
		return apperr.BadRequest("不能把分组移动到自身")
	}
	seen := map[string]struct{}{idValue: {}}
	cursor := parentID
	for cursor != "" {
		if _, ok := seen[cursor]; ok {
			return apperr.BadRequest("不能把分组移动到自己的子分组")
		}
		seen[cursor] = struct{}{}
		row, err := sshGroupFindOwned(ctx, q, userID, cursor)
		if err != nil {
			return err
		}
		if row == nil {
			return apperr.BadRequest("父分组不存在")
		}
		if row.ParentID.Valid {
			cursor = row.ParentID.String
		} else {
			cursor = ""
		}
	}
	return nil
}

func sshGroupSubtreeHeight(idValue string, children map[string][]*sshGroupRow, seen map[string]bool) int {
	if seen[idValue] {
		return 1
	}
	seen[idValue] = true
	defer delete(seen, idValue)
	list := children[idValue]
	if len(list) == 0 {
		return 1
	}
	maxHeight := 0
	for _, child := range list {
		if h := sshGroupSubtreeHeight(child.ID, children, seen); h > maxHeight {
			maxHeight = h
		}
	}
	return maxHeight + 1
}

func (s *serverState) sshAssertGroupMoveDepth(ctx context.Context, q sshSQL, userID string, ids []string, parentID *string, all []*sshGroupRow) error {
	limit := s.sshLimits().GroupDepth
	depth, err := s.sshGroupDepth(ctx, q, userID, parentID)
	if err != nil {
		return err
	}
	children := make(map[string][]*sshGroupRow)
	for _, group := range all {
		key := ""
		if group.ParentID.Valid {
			key = group.ParentID.String
		}
		children[key] = append(children[key], group)
	}
	for _, idValue := range ids {
		if depth+sshGroupSubtreeHeight(idValue, children, map[string]bool{}) > limit {
			return apperr.BadRequest(fmt.Sprintf("分组最多嵌套 %d 层", limit))
		}
	}
	return nil
}

/* ---------------------------------- 主机树 --------------------------------- */

func (s *serverState) sshTree(ctx context.Context, userID string) (*sshTreeResponse, error) {
	q := s.db.SQL
	groups, err := sshGroupListByUser(ctx, q, userID)
	if err != nil {
		return nil, err
	}
	hosts, err := sshHostListByUser(ctx, q, userID)
	if err != nil {
		return nil, err
	}
	out := &sshTreeResponse{
		Groups: make([]sshPublicGroup, 0, len(groups)),
		Hosts:  make([]sshPublicHost, 0, len(hosts)),
	}
	for _, row := range groups {
		out.Groups = append(out.Groups, sshToPublicGroup(row))
	}
	for _, row := range hosts {
		out.Hosts = append(out.Hosts, sshToPublicHost(row))
	}
	return out, nil
}

func (s *serverState) sshGetHost(ctx context.Context, userID, idValue string) (*sshHostDetail, error) {
	row, err := sshHostFindOwned(ctx, s.db.SQL, userID, idValue)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, apperr.NotFound("SSH 配置不存在")
	}
	sec, err := s.sshDecryptSecretValue(row.Secret)
	if err != nil {
		return nil, err
	}
	return &sshHostDetail{
		sshPublicHost: sshToPublicHost(row),
		Password:      sec.Password,
		PrivateKey:    sec.PrivateKey,
		Passphrase:    sec.Passphrase,
	}, nil
}

func (s *serverState) sshParseHostFieldsFromPayload(p *sshHostPayload, forCreate bool) (sshHostFields, sshSecret, error) {
	fields := sshHostFields{}
	if p.Title != nil {
		fields.Title = *p.Title
	}
	if p.Host != nil {
		fields.Host = *p.Host
	}
	if p.Port != nil {
		fields.Port = *p.Port
	} else if forCreate {
		fields.Port = 22
	}
	if p.Username != nil {
		fields.Username = *p.Username
	}
	if p.AuthType != nil {
		fields.AuthType = *p.AuthType
	}
	validated, err := sshValidateHostFields(fields.Title, fields.Host, fields.Port, fields.Username, fields.AuthType)
	if err != nil {
		return sshHostFields{}, sshSecret{}, err
	}
	sec := sshSecret{}
	if p.Password != nil {
		sec.Password = *p.Password
	}
	if p.PrivateKey != nil {
		sec.PrivateKey = *p.PrivateKey
	}
	if p.Passphrase != nil {
		sec.Passphrase = *p.Passphrase
	}
	return validated, sec, nil
}

func (s *serverState) sshCreateHost(ctx context.Context, userID string, p *sshHostPayload) (*sshPublicHost, error) {
	fields, sec, err := s.sshParseHostFieldsFromPayload(p, true)
	if err != nil {
		return nil, err
	}
	if err := s.sshAssertGroup(ctx, s.db.SQL, userID, p.GroupID.Value); err != nil {
		return nil, err
	}
	limit := s.sshLimits().Hosts
	count, err := sshHostCountByUser(ctx, s.db.SQL, userID)
	if err != nil {
		return nil, err
	}
	if count >= limit {
		return nil, apperr.BadRequest(fmt.Sprintf("终端最多保存 %d 个", limit))
	}
	secretValue, err := s.sshBuildSecret(fields.AuthType, sec)
	if err != nil {
		return nil, err
	}
	now := timeutil.NowMs()
	sortOrder, err := sshHostNextSortOrder(ctx, s.db.SQL, userID, p.GroupID.Value)
	if err != nil {
		return nil, err
	}
	row := &sshHostRow{
		ID: id.New(), UserID: userID, GroupID: sql.NullString{}, Title: fields.Title,
		Host: fields.Host, Port: fields.Port, Username: fields.Username, AuthType: fields.AuthType,
		Secret: secretValue, SortOrder: sortOrder, CreatedAt: now, UpdatedAt: now,
	}
	if p.GroupID.Value != nil {
		row.GroupID = sql.NullString{String: *p.GroupID.Value, Valid: true}
	}
	created, err := sshHostCreate(ctx, s.db.SQL, row)
	if err != nil {
		return nil, err
	}
	public := sshToPublicHost(created)
	return &public, nil
}

func (s *serverState) sshUpdateHost(ctx context.Context, userID, idValue string, p *sshHostPayload) (*sshPublicHost, error) {
	q := s.db.SQL
	existing, err := sshHostFindOwned(ctx, q, userID, idValue)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, apperr.NotFound("SSH 配置不存在")
	}
	nextAuth := existing.AuthType
	if p.AuthType != nil {
		nextAuth = *p.AuthType
	}
	nextTitle := existing.Title
	if p.Title != nil {
		nextTitle = *p.Title
	}
	nextHost := existing.Host
	if p.Host != nil {
		nextHost = *p.Host
	}
	nextPort := existing.Port
	if p.Port != nil {
		nextPort = *p.Port
	}
	nextUsername := existing.Username
	if p.Username != nil {
		nextUsername = *p.Username
	}
	fields, err := sshValidateHostFields(nextTitle, nextHost, nextPort, nextUsername, nextAuth)
	if err != nil {
		return nil, err
	}
	if err := s.sshAssertGroup(ctx, q, userID, p.GroupID.Value); err != nil {
		return nil, err
	}
	if p.ExpectedUpdatedAt != nil && existing.UpdatedAt != *p.ExpectedUpdatedAt {
		return nil, apperr.Conflict("主机已被其他设备修改，请刷新后重试")
	}
	secretValue := existing.Secret
	secretChanged := false
	if p.Password != nil || p.PrivateKey != nil || p.Passphrase != nil || p.AuthType != nil {
		current, err := s.sshDecryptSecretValue(existing.Secret)
		if err != nil {
			return nil, err
		}
		nextSecret := sshSecret{Password: current.Password, PrivateKey: current.PrivateKey, Passphrase: current.Passphrase}
		if p.Password != nil {
			nextSecret.Password = *p.Password
		}
		if p.PrivateKey != nil {
			nextSecret.PrivateKey = *p.PrivateKey
		}
		if p.Passphrase != nil {
			nextSecret.Passphrase = *p.Passphrase
		}
		if nextSecret.Password != current.Password || nextSecret.PrivateKey != current.PrivateKey || nextSecret.Passphrase != current.Passphrase {
			secretChanged = true
		}
		secretValue, err = s.sshBuildSecret(fields.AuthType, nextSecret)
		if err != nil {
			return nil, err
		}
	}
	patch := sshHostPatch{
		Title: &fields.Title, Host: &fields.Host, Port: &fields.Port,
		Username: &fields.Username, AuthType: &fields.AuthType, Secret: &secretValue,
		ExpectedUpdatedAt: p.ExpectedUpdatedAt,
	}
	if p.GroupID.Present {
		patch.GroupIDSet = true
		patch.GroupID = p.GroupID.Value
	}
	now := timeutil.NowMs()
	if now <= existing.UpdatedAt {
		now = existing.UpdatedAt + 1
	}
	row, err := sshHostUpdate(ctx, q, userID, idValue, patch, now)
	if err != nil {
		return nil, err
	}
	oldHostKey := strings.ToLower(noteTrimSpace(existing.Host))
	hostChanged := oldHostKey != strings.ToLower(noteTrimSpace(fields.Host)) || existing.Port != fields.Port
	connectionChanged := hostChanged || existing.Username != fields.Username ||
		existing.AuthType != fields.AuthType || secretChanged
	if hostChanged {
		other, err := sshHostCountUsingTarget(ctx, q, userID, oldHostKey, existing.Port, idValue)
		if err != nil {
			return nil, err
		}
		if other == 0 {
			if err := sshKnownHostRemoveHost(ctx, q, userID, oldHostKey, existing.Port); err != nil {
				return nil, err
			}
		}
	}
	if connectionChanged {
		s.closeSSHHostConnections(userID, idValue, "host updated")
	}
	public := sshToPublicHost(row)
	return &public, nil
}

func (s *serverState) sshRemoveHost(ctx context.Context, userID, idValue string) error {
	existing, err := sshHostFindOwned(ctx, s.db.SQL, userID, idValue)
	if err != nil {
		return err
	}
	if existing == nil {
		return apperr.NotFound("SSH 配置不存在")
	}
	if _, err := sshHostRemove(ctx, s.db.SQL, userID, idValue); err != nil {
		return err
	}
	hostKey := strings.ToLower(noteTrimSpace(existing.Host))
	if err := s.sshKnownHostRemoveIfUnused(ctx, s.db.SQL, userID, hostKey, existing.Port); err != nil {
		return err
	}
	s.closeSSHHostConnections(userID, idValue, "host deleted")
	return nil
}

func (s *serverState) sshRemoveHosts(ctx context.Context, userID string, ids []string) (int, error) {
	unique := sshUniqueStrings(ids)
	if err := s.sshBulkAssert(len(unique)); err != nil {
		return 0, err
	}
	removed := 0
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		existing := make([]*sshHostRow, 0, len(unique))
		for _, idValue := range unique {
			row, err := sshHostFindOwned(ctx, tx, userID, idValue)
			if err != nil {
				return err
			}
			if row == nil {
				return apperr.NotFound("SSH 配置不存在")
			}
			existing = append(existing, row)
		}
		for _, idValue := range unique {
			if _, err := sshHostRemove(ctx, tx, userID, idValue); err != nil {
				return err
			}
		}
		for _, row := range existing {
			hostKey := strings.ToLower(noteTrimSpace(row.Host))
			if err := s.sshKnownHostRemoveIfUnused(ctx, tx, userID, hostKey, row.Port); err != nil {
				return err
			}
		}
		removed = len(unique)
		return nil
	})
	if err != nil {
		return 0, err
	}
	for _, idValue := range unique {
		s.closeSSHHostConnections(userID, idValue, "host deleted")
	}
	return removed, nil
}

func (s *serverState) sshPositionHosts(ctx context.Context, userID string, ids []string, groupID *string, beforeID, afterID *string) error {
	unique := sshUniqueStrings(ids)
	if err := s.sshBulkAssert(len(unique)); err != nil {
		return err
	}
	q := s.db.SQL
	if err := s.sshAssertGroup(ctx, q, userID, groupID); err != nil {
		return err
	}
	selected := make(map[string]struct{}, len(unique))
	for _, idValue := range unique {
		selected[idValue] = struct{}{}
	}
	all, err := sshHostListByUser(ctx, q, userID)
	if err != nil {
		return err
	}
	byID := make(map[string]*sshHostRow, len(all))
	for _, row := range all {
		byID[row.ID] = row
	}
	moving := make([]*sshHostRow, 0, len(unique))
	for _, idValue := range unique {
		row := byID[idValue]
		if row == nil {
			return apperr.NotFound("SSH 配置不存在")
		}
		moving = append(moving, row)
	}
	target := make([]*sshHostRow, 0, len(all))
	for _, row := range all {
		if _, skip := selected[row.ID]; skip {
			continue
		}
		if sshNullStringEqual(row.GroupID, groupID) {
			target = append(target, row)
		}
	}
	var anchorID *string
	if beforeID != nil {
		anchorID = beforeID
	} else if afterID != nil {
		anchorID = afterID
	}
	if anchorID != nil {
		if _, ok := selected[*anchorID]; ok {
			return nil
		}
	}
	index := len(target)
	if anchorID != nil {
		index = -1
		for i, row := range target {
			if row.ID == *anchorID {
				index = i
				break
			}
		}
		if index < 0 {
			return apperr.BadRequest("目标主机不在同一分组")
		}
		if afterID != nil {
			index++
		}
	}
	merged := make([]*sshHostRow, 0, len(target)+len(moving))
	merged = append(merged, target[:index]...)
	merged = append(merged, moving...)
	merged = append(merged, target[index:]...)
	now := timeutil.NowMs()
	return s.db.WithTx(ctx, func(tx *sql.Tx) error {
		for sortOrder, row := range merged {
			if !sshNullStringEqual(row.GroupID, groupID) || row.SortOrder != int64(sortOrder) {
				so := int64(sortOrder)
				if _, err := sshHostUpdate(ctx, tx, userID, row.ID, sshHostPatch{
					GroupIDSet: true, GroupID: groupID, SortOrder: &so,
				}, now); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

/* ---------------------------------- 分组 ---------------------------------- */

func (s *serverState) sshCreateGroup(ctx context.Context, userID, name string, parentID *string) (*sshPublicGroup, error) {
	trimmed := truncateString(noteTrimSpace(name), 64)
	if trimmed == "" {
		return nil, apperr.BadRequest("分组名称不能为空")
	}
	limit := s.sshLimits().Groups
	count, err := sshGroupCountByUser(ctx, s.db.SQL, userID)
	if err != nil {
		return nil, err
	}
	if count >= limit {
		return nil, apperr.BadRequest(fmt.Sprintf("分组最多 %d 个", limit))
	}
	if parentID != nil {
		parent, err := sshGroupFindOwned(ctx, s.db.SQL, userID, *parentID)
		if err != nil {
			return nil, err
		}
		if parent == nil {
			return nil, apperr.BadRequest("父分组不存在")
		}
	}
	if err := s.sshAssertGroupDepth(ctx, s.db.SQL, userID, parentID); err != nil {
		return nil, err
	}
	now := timeutil.NowMs()
	sortOrder, err := sshGroupNextSortOrder(ctx, s.db.SQL, userID, parentID)
	if err != nil {
		return nil, err
	}
	row, err := sshGroupCreate(ctx, s.db.SQL, id.New(), userID, parentID, trimmed, sortOrder, now)
	if err != nil {
		return nil, err
	}
	public := sshToPublicGroup(row)
	return &public, nil
}

func (s *serverState) sshUpdateGroup(ctx context.Context, userID, idValue string, p *sshGroupPayload) (*sshPublicGroup, error) {
	q := s.db.SQL
	existing, err := sshGroupFindOwned(ctx, q, userID, idValue)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, apperr.NotFound("分组不存在")
	}
	if p.ParentID.Present {
		if p.ParentID.Value != nil {
			if err := s.sshAssertGroupParent(ctx, q, userID, idValue, *p.ParentID.Value); err != nil {
				return nil, err
			}
		}
		all, err := sshGroupListByUser(ctx, q, userID)
		if err != nil {
			return nil, err
		}
		if err := s.sshAssertGroupMoveDepth(ctx, q, userID, []string{idValue}, p.ParentID.Value, all); err != nil {
			return nil, err
		}
	}
	var namePtr *string
	if p.Name != nil {
		trimmed := truncateString(noteTrimSpace(*p.Name), 64)
		if trimmed == "" {
			return nil, apperr.BadRequest("分组名称不能为空")
		}
		namePtr = &trimmed
	}
	patch := sshGroupPatch{Name: namePtr, ParentIDSet: p.ParentID.Present, ParentID: p.ParentID.Value}
	row, err := sshGroupUpdate(ctx, q, userID, idValue, patch, timeutil.NowMs())
	if err != nil {
		return nil, err
	}
	public := sshToPublicGroup(row)
	return &public, nil
}

func (s *serverState) sshRemoveGroup(ctx context.Context, userID, idValue string) error {
	existing, err := sshGroupFindOwned(ctx, s.db.SQL, userID, idValue)
	if err != nil {
		return err
	}
	if existing == nil {
		return apperr.NotFound("分组不存在")
	}
	_, err = sshGroupRemove(ctx, s.db.SQL, userID, idValue)
	return err
}

func (s *serverState) sshRemoveGroups(ctx context.Context, userID string, ids []string) (int, error) {
	unique := sshUniqueStrings(ids)
	if err := s.sshBulkAssert(len(unique)); err != nil {
		return 0, err
	}
	removed := 0
	err := s.db.WithTx(ctx, func(tx *sql.Tx) error {
		for _, idValue := range unique {
			row, err := sshGroupFindOwned(ctx, tx, userID, idValue)
			if err != nil {
				return err
			}
			if row == nil {
				return apperr.NotFound("分组不存在")
			}
		}
		for _, idValue := range unique {
			if _, err := sshGroupRemove(ctx, tx, userID, idValue); err != nil {
				return err
			}
		}
		removed = len(unique)
		return nil
	})
	return removed, err
}

func (s *serverState) sshPositionGroups(ctx context.Context, userID string, ids []string, parentID *string, beforeID, afterID *string) error {
	unique := sshUniqueStrings(ids)
	if err := s.sshBulkAssert(len(unique)); err != nil {
		return err
	}
	q := s.db.SQL
	all, err := sshGroupListByUser(ctx, q, userID)
	if err != nil {
		return err
	}
	selected := make(map[string]struct{}, len(unique))
	for _, idValue := range unique {
		selected[idValue] = struct{}{}
	}
	byID := make(map[string]*sshGroupRow, len(all))
	for _, row := range all {
		byID[row.ID] = row
	}
	for _, idValue := range unique {
		if byID[idValue] == nil {
			return apperr.NotFound("分组不存在")
		}
	}
	if parentID != nil {
		if _, ok := selected[*parentID]; ok {
			return nil
		}
		if err := s.sshAssertGroup(ctx, q, userID, parentID); err != nil {
			return err
		}
		for _, idValue := range unique {
			if err := s.sshAssertGroupParent(ctx, q, userID, idValue, *parentID); err != nil {
				return err
			}
		}
	}
	if err := s.sshAssertGroupMoveDepth(ctx, q, userID, unique, parentID, all); err != nil {
		return err
	}
	moving := make([]*sshGroupRow, 0, len(unique))
	for _, idValue := range unique {
		moving = append(moving, byID[idValue])
	}
	target := make([]*sshGroupRow, 0, len(all))
	for _, row := range all {
		if _, skip := selected[row.ID]; skip {
			continue
		}
		if sshNullStringEqual(row.ParentID, parentID) {
			target = append(target, row)
		}
	}
	var anchorID *string
	if beforeID != nil {
		anchorID = beforeID
	} else if afterID != nil {
		anchorID = afterID
	}
	if anchorID != nil {
		if _, ok := selected[*anchorID]; ok {
			return nil
		}
	}
	index := len(target)
	if anchorID != nil {
		index = -1
		for i, row := range target {
			if row.ID == *anchorID {
				index = i
				break
			}
		}
		if index < 0 {
			return apperr.BadRequest("目标分组不在同一层级")
		}
		if afterID != nil {
			index++
		}
	}
	merged := make([]*sshGroupRow, 0, len(target)+len(moving))
	merged = append(merged, target[:index]...)
	merged = append(merged, moving...)
	merged = append(merged, target[index:]...)
	now := timeutil.NowMs()
	return s.db.WithTx(ctx, func(tx *sql.Tx) error {
		for sortOrder, row := range merged {
			if !sshNullStringEqual(row.ParentID, parentID) || row.SortOrder != int64(sortOrder) {
				so := int64(sortOrder)
				if _, err := sshGroupUpdate(ctx, tx, userID, row.ID, sshGroupPatch{
					ParentIDSet: true, ParentID: parentID, SortOrder: &so,
				}, now); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

/* --------------------------------- 导出导入 -------------------------------- */

func (s *serverState) sshExportConfig(ctx context.Context, userID, scope string, includeSecrets bool) (*sshExportConfig, error) {
	q := s.db.SQL
	cfg := &sshExportConfig{
		Format:     "haven-ssh",
		Version:    1,
		ExportedAt: time.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
	}
	if scope == "hosts" || scope == "all" {
		groups, err := sshGroupListByUser(ctx, q, userID)
		if err != nil {
			return nil, err
		}
		hosts, err := sshHostListByUser(ctx, q, userID)
		if err != nil {
			return nil, err
		}
		paths := sshBuildGroupPathMap(groups)
		hostsSection := &struct {
			Groups []sshExportGroup `json:"groups"`
			Items  []sshExportHost  `json:"items"`
		}{
			Groups: make([]sshExportGroup, 0, len(groups)),
			Items:  make([]sshExportHost, 0, len(hosts)),
		}
		for _, group := range groups {
			path := paths[group.ID]
			if path == nil {
				path = []string{group.Name}
			}
			hostsSection.Groups = append(hostsSection.Groups, sshExportGroup{
				Name: group.Name, Path: path, SortOrder: group.SortOrder,
			})
		}
		for _, row := range hosts {
			sec := sshSecret{}
			if includeSecrets {
				if decoded, err := s.sshDecryptSecretValue(row.Secret); err == nil {
					sec = decoded
				}
			}
			groupPath := make([]string, 0)
			if row.GroupID.Valid {
				if path, ok := paths[row.GroupID.String]; ok && path != nil {
					groupPath = append(groupPath, path...)
				}
			}
			hostsSection.Items = append(hostsSection.Items, sshExportHost{
				Title: row.Title, Host: row.Host, Port: row.Port, Username: row.Username,
				AuthType: row.AuthType, Password: sec.Password, PrivateKey: sec.PrivateKey,
				Passphrase: sec.Passphrase, GroupPath: groupPath, SortOrder: row.SortOrder,
			})
		}
		cfg.Hosts = hostsSection
	}
	if scope == "quick" || scope == "all" {
		quickGroups, err := sshQuickGroupListByUser(ctx, q, userID)
		if err != nil {
			return nil, err
		}
		commands, err := sshQuickCommandListByUser(ctx, q, userID)
		if err != nil {
			return nil, err
		}
		quickSection := &struct {
			Groups []sshExportQuickGroup `json:"groups"`
		}{Groups: make([]sshExportQuickGroup, 0, len(quickGroups))}
		for _, group := range quickGroups {
			exported := sshExportQuickGroup{
				Title: group.Title, IsDefault: group.IsDefault == 1, SortOrder: group.SortOrder,
				Commands: make([]sshExportQuickCommand, 0),
			}
			for _, cmd := range commands {
				if cmd.GroupID != group.ID {
					continue
				}
				exported.Commands = append(exported.Commands, sshExportQuickCommand{
					Title: cmd.Title, Command: cmd.Command, Enter: cmd.Enter == 1, SortOrder: cmd.SortOrder,
				})
			}
			quickSection.Groups = append(quickSection.Groups, exported)
		}
		cfg.QuickCommands = quickSection
	}
	return cfg, nil
}

func sshHostIdentity(title, host string, port int, username string) string {
	return fmt.Sprintf("%s\x00%s\x00%d\x00%s", title, host, port, username)
}

func sshCommandIdentity(groupID, title, command string) string {
	return groupID + "\x00" + title + "\x00" + command
}

func (s *serverState) sshImportConfig(ctx context.Context, userID string, input *sshImportConfig) (*sshImportResult, error) {
	limits := s.sshLimits()
	result := &sshImportResult{}
	now := timeutil.NowMs()
	q := s.db.SQL

	existingGroups, err := sshGroupListByUser(ctx, q, userID)
	if err != nil {
		return nil, err
	}
	existingPaths := sshBuildGroupPathMap(existingGroups)
	groupByPath := make(map[string]*sshGroupRow, len(existingGroups))
	for _, group := range existingGroups {
		path := existingPaths[group.ID]
		if path == nil {
			path = []string{group.Name}
		}
		groupByPath[sshPathKey(path)] = group
	}
	existingHosts, err := sshHostListByUser(ctx, q, userID)
	if err != nil {
		return nil, err
	}
	hostKeys := make(map[string]struct{}, len(existingHosts))
	for _, row := range existingHosts {
		hostKeys[sshHostIdentity(row.Title, row.Host, row.Port, row.Username)] = struct{}{}
	}
	quickGroups, err := sshQuickGroupListByUser(ctx, q, userID)
	if err != nil {
		return nil, err
	}
	quickByTitle := make(map[string]*sshQuickGroupRow, len(quickGroups))
	for _, group := range quickGroups {
		quickByTitle[group.Title] = group
	}
	existingCommands, err := sshQuickCommandListByUser(ctx, q, userID)
	if err != nil {
		return nil, err
	}
	commandKeys := make(map[string]struct{}, len(existingCommands))
	commandCounts := make(map[string]int)
	for _, cmd := range existingCommands {
		commandKeys[sshCommandIdentity(cmd.GroupID, cmd.Title, cmd.Command)] = struct{}{}
		commandCounts[cmd.GroupID]++
	}

	groupCount := len(existingGroups)
	hostCount := len(existingHosts)
	commandCount := len(existingCommands)

	paths := make(map[string][]string)
	pathOrder := make([]string, 0)
	registerPath := func(path []string, fallbackName string) error {
		var names []string
		if len(path) > 0 {
			names = path
		} else if fallbackName != "" {
			names = []string{fallbackName}
		}
		cleaned := make([]string, 0, len(names))
		for _, name := range names {
			trimmed := noteTrimSpace(name)
			if trimmed != "" {
				cleaned = append(cleaned, trimmed)
			}
		}
		if len(cleaned) == 0 {
			return nil
		}
		if len(cleaned) > limits.GroupDepth {
			return apperr.BadRequest(fmt.Sprintf("分组最多嵌套 %d 层", limits.GroupDepth))
		}
		key := sshPathKey(cleaned)
		if _, exists := paths[key]; !exists {
			pathOrder = append(pathOrder, key)
		}
		paths[key] = cleaned
		return nil
	}

	if input.Hosts != nil {
		for _, group := range input.Hosts.Groups {
			if err := registerPath(group.Path, group.Name); err != nil {
				return nil, err
			}
		}
		for _, host := range input.Hosts.Items {
			if host.GroupPath != nil {
				if err := registerPath(host.GroupPath, ""); err != nil {
					return nil, err
				}
			}
		}
	}
	orderedPaths := make([][]string, 0, len(paths))
	for _, key := range pathOrder {
		orderedPaths = append(orderedPaths, paths[key])
	}
	sort.SliceStable(orderedPaths, func(i, j int) bool {
		return len(orderedPaths[i]) < len(orderedPaths[j])
	})

	err = s.db.WithTx(ctx, func(tx *sql.Tx) error {
		// 分组
		for _, path := range orderedPaths {
			var parentID *string
			for index := range path {
				prefix := path[:index+1]
				key := sshPathKey(prefix)
				group := groupByPath[key]
				if group == nil {
					if groupCount >= limits.Groups {
						return apperr.BadRequest(fmt.Sprintf("分组最多 %d 个", limits.Groups))
					}
					sortOrder, err := sshGroupNextSortOrder(ctx, tx, userID, parentID)
					if err != nil {
						return err
					}
					group, err = sshGroupCreate(ctx, tx, id.New(), userID, parentID, truncateString(prefix[index], 64), sortOrder, now)
					if err != nil {
						return err
					}
					groupCount++
					result.GroupsCreated++
					groupByPath[key] = group
				}
				pid := group.ID
				parentID = &pid
			}
		}

		// 主机
		if input.Hosts != nil {
			for _, host := range input.Hosts.Items {
				var secretPresent bool
				if host.AuthType == "password" {
					secretPresent = host.Password != nil && *host.Password != ""
				} else {
					secretPresent = host.PrivateKey != nil && *host.PrivateKey != ""
				}
				if !secretPresent {
					result.HostsSkipped++
					continue
				}
				port := 22
				if host.Port != nil {
					port = *host.Port
				}
				base, err := sshValidateHostFields(host.Title, host.Host, port, host.Username, host.AuthType)
				if err != nil {
					return err
				}
				key := sshHostIdentity(base.Title, base.Host, base.Port, base.Username)
				if _, exists := hostKeys[key]; exists {
					result.HostsSkipped++
					continue
				}
				if hostCount >= limits.Hosts {
					return apperr.BadRequest(fmt.Sprintf("终端最多保存 %d 台", limits.Hosts))
				}
				var groupID *string
				if len(host.GroupPath) > 0 {
					trimmedPath := make([]string, len(host.GroupPath))
					for i, name := range host.GroupPath {
						trimmedPath[i] = noteTrimSpace(name)
					}
					if group := groupByPath[sshPathKey(trimmedPath)]; group != nil {
						gid := group.ID
						groupID = &gid
					}
				}
				secInput := sshSecret{}
				if host.Password != nil {
					secInput.Password = *host.Password
				}
				if host.PrivateKey != nil {
					secInput.PrivateKey = *host.PrivateKey
				}
				if host.Passphrase != nil {
					secInput.Passphrase = *host.Passphrase
				}
				secretValue, err := s.sshBuildSecret(base.AuthType, secInput)
				if err != nil {
					return err
				}
				sortOrder, err := sshHostNextSortOrder(ctx, tx, userID, groupID)
				if err != nil {
					return err
				}
				row := &sshHostRow{
					ID: id.New(), UserID: userID, Title: base.Title, Host: base.Host, Port: base.Port,
					Username: base.Username, AuthType: base.AuthType, Secret: secretValue,
					SortOrder: sortOrder, CreatedAt: now, UpdatedAt: now,
				}
				if groupID != nil {
					row.GroupID = sql.NullString{String: *groupID, Valid: true}
				}
				created, err := sshHostCreate(ctx, tx, row)
				if err != nil {
					return err
				}
				hostKeys[sshHostIdentity(created.Title, created.Host, created.Port, created.Username)] = struct{}{}
				hostCount++
				result.HostsImported++
			}
		}

		// 快捷命令
		if input.QuickCommands != nil {
			for _, groupInput := range input.QuickCommands.Groups {
				title := truncateString(noteTrimSpace(groupInput.Title), 64)
				if title == "" {
					return apperr.BadRequest("快捷命令分组名称不能为空")
				}
				group := quickByTitle[title]
				if group == nil {
					if len(quickGroups) >= limits.QuickGroups {
						return apperr.BadRequest(fmt.Sprintf("快捷命令分组最多 %d 个", limits.QuickGroups))
					}
					sortOrder, err := sshQuickGroupNextSortOrder(ctx, tx, userID)
					if err != nil {
						return err
					}
					group, err = sshQuickGroupCreate(ctx, tx, id.New(), userID, title, sortOrder, false, now)
					if err != nil {
						return err
					}
					quickGroups = append(quickGroups, group)
					quickByTitle[title] = group
					result.QuickGroupsCreated++
				}
				for _, commandInput := range groupInput.Commands {
					commandTitle := truncateString(noteTrimSpace(commandInput.Title), 64)
					command := commandInput.Command
					if commandTitle == "" || command == "" {
						return apperr.BadRequest("快捷命令标题和内容不能为空")
					}
					key := sshCommandIdentity(group.ID, commandTitle, command)
					if _, exists := commandKeys[key]; exists {
						result.CommandsSkipped++
						continue
					}
					if commandCount >= limits.QuickCommandsTotal {
						return apperr.BadRequest(fmt.Sprintf("快捷命令总数最多 %d 条", limits.QuickCommandsTotal))
					}
					if commandCounts[group.ID] >= limits.QuickCommandsPerGroup {
						return apperr.BadRequest(fmt.Sprintf("每个分组最多 %d 条命令", limits.QuickCommandsPerGroup))
					}
					sortOrder, err := sshQuickCommandNextSortOrder(ctx, tx, group.ID)
					if err != nil {
						return err
					}
					enter := 0
					if commandInput.Enter != nil && *commandInput.Enter {
						enter = 1
					}
					if _, err := sshQuickCommandCreate(ctx, tx, &sshQuickCommandRow{
						ID: id.New(), UserID: userID, GroupID: group.ID, Title: commandTitle,
						Command: command, Enter: enter, SortOrder: sortOrder, CreatedAt: now, UpdatedAt: now,
					}); err != nil {
						return err
					}
					commandKeys[key] = struct{}{}
					commandCounts[group.ID]++
					commandCount++
					result.CommandsImported++
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
