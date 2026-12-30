package httpapi

import (
	"database/sql"
	"fmt"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/utils/id"
)

/* --------------------------------- 数据行 --------------------------------- */

type sshGroupRow struct {
	ID        string
	UserID    string
	ParentID  sql.NullString
	Name      string
	SortOrder int64
	CreatedAt int64
	UpdatedAt int64
}

type sshHostRow struct {
	ID        string
	UserID    string
	GroupID   sql.NullString
	Title     string
	Host      string
	Port      int
	Username  string
	AuthType  string
	Secret    string
	SortOrder int64
	CreatedAt int64
	UpdatedAt int64
}

type sshKnownHostRow struct {
	UserID      string
	Host        string
	Port        int
	Fingerprint string
	CreatedAt   int64
}

type sshQuickGroupRow struct {
	ID        string
	UserID    string
	Title     string
	SortOrder int64
	IsDefault int
	CreatedAt int64
	UpdatedAt int64
}

type sshQuickCommandRow struct {
	ID        string
	UserID    string
	GroupID   string
	Title     string
	Command   string
	Enter     int
	SortOrder int64
	CreatedAt int64
	UpdatedAt int64
}

type sshHistoryRow struct {
	ID        string
	UserID    string
	Command   string
	CreatedAt int64
}

/* --------------------------------- 响应结构 -------------------------------- */

type sshPublicGroup struct {
	ID        string  `json:"id"`
	ParentID  *string `json:"parentId"`
	Name      string  `json:"name"`
	SortOrder int64   `json:"sortOrder"`
}

type sshPublicHost struct {
	ID        string  `json:"id"`
	GroupID   *string `json:"groupId"`
	Title     string  `json:"title"`
	Host      string  `json:"host"`
	Port      int     `json:"port"`
	Username  string  `json:"username"`
	AuthType  string  `json:"authType"`
	HasSecret bool    `json:"hasSecret"`
	CreatedAt int64   `json:"createdAt"`
	UpdatedAt int64   `json:"updatedAt"`
}

type sshHostDetail struct {
	sshPublicHost
	Password   string `json:"password"`
	PrivateKey string `json:"privateKey"`
	Passphrase string `json:"passphrase"`
}

type sshTreeResponse struct {
	Groups []sshPublicGroup `json:"groups"`
	Hosts  []sshPublicHost  `json:"hosts"`
}

type sshQuickGroupPublic struct {
	ID        string                  `json:"id"`
	Title     string                  `json:"title"`
	IsDefault bool                    `json:"isDefault"`
	SortOrder int64                   `json:"sortOrder"`
	Commands  []sshQuickCommandPublic `json:"commands"`
}

type sshQuickGroupSummary struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	IsDefault bool   `json:"isDefault"`
	SortOrder int64  `json:"sortOrder"`
}

type sshQuickCommandPublic struct {
	ID        string `json:"id"`
	GroupID   string `json:"groupId"`
	Title     string `json:"title"`
	Command   string `json:"command"`
	Enter     bool   `json:"enter"`
	SortOrder int64  `json:"sortOrder"`
}

type sshRemoteItem struct {
	Name           string  `json:"name"`
	Type           string  `json:"type"`
	FileType       string  `json:"fileType"`
	Size           int64   `json:"size"`
	Mtime          int64   `json:"mtime"`
	Mode           string  `json:"mode"`
	ModeText       string  `json:"modeText"`
	UID            int     `json:"uid"`
	GID            int     `json:"gid"`
	Nlink          int     `json:"nlink"`
	HardLink       bool    `json:"hardLink"`
	LinkTarget     *string `json:"linkTarget,omitempty"`
	LinkTargetType string  `json:"linkTargetType,omitempty"`
	LinkBroken     bool    `json:"linkBroken,omitempty"`
}

func sshStringPtr(ns sql.NullString) *string {
	if !ns.Valid {
		return nil
	}
	v := ns.String
	return &v
}

func sshNullStringArg(p *string) any {
	if p == nil {
		return nil
	}
	return *p
}

/* --------------------------------- 加密凭据 -------------------------------- */

type sshSecret struct {
	Password   string `json:"password,omitempty"`
	PrivateKey string `json:"privateKey,omitempty"`
	Passphrase string `json:"passphrase,omitempty"`
}

/* --------------------------------- 输入模型 -------------------------------- */

type sshHostPayload struct {
	Title             *string
	Host              *string
	Port              *int
	Username          *string
	AuthType          *string
	Password          *string
	PrivateKey        *string
	Passphrase        *string
	GroupID           triString
	ExpectedUpdatedAt *int64
}

type sshGroupPayload struct {
	Name     *string
	ParentID triString
}

type sshPositionPayload struct {
	IDs      []string
	BeforeID *string
	AfterID  *string
	GroupID  *string
	ParentID *string
}

type sshImportGroup struct {
	Name      string
	Path      []string
	SortOrder *int64
}

type sshImportHost struct {
	Title      string
	Host       string
	Port       *int
	Username   string
	AuthType   string
	Password   *string
	PrivateKey *string
	Passphrase *string
	GroupPath  []string
	SortOrder  *int64
}

type sshImportHosts struct {
	Groups []sshImportGroup
	Items  []sshImportHost
}

type sshImportQuickCommand struct {
	Title     string
	Command   string
	Enter     *bool
	SortOrder *int64
}

type sshImportQuickGroup struct {
	Title     string
	SortOrder *int64
	Commands  []sshImportQuickCommand
}

type sshImportQuick struct {
	Groups []sshImportQuickGroup
}

type sshImportConfig struct {
	Format        string
	Version       int64
	ExportedAt    *string
	Hosts         *sshImportHosts
	QuickCommands *sshImportQuick
}

type sshExportGroup struct {
	Name      string   `json:"name"`
	Path      []string `json:"path"`
	SortOrder int64    `json:"sortOrder"`
}

type sshExportHost struct {
	Title      string   `json:"title"`
	Host       string   `json:"host"`
	Port       int      `json:"port"`
	Username   string   `json:"username"`
	AuthType   string   `json:"authType"`
	Password   string   `json:"password,omitempty"`
	PrivateKey string   `json:"privateKey,omitempty"`
	Passphrase string   `json:"passphrase,omitempty"`
	GroupPath  []string `json:"groupPath"`
	SortOrder  int64    `json:"sortOrder"`
}

type sshExportQuickCommand struct {
	Title     string `json:"title"`
	Command   string `json:"command"`
	Enter     bool   `json:"enter"`
	SortOrder int64  `json:"sortOrder"`
}

type sshExportQuickGroup struct {
	Title     string                  `json:"title"`
	IsDefault bool                    `json:"isDefault"`
	SortOrder int64                   `json:"sortOrder"`
	Commands  []sshExportQuickCommand `json:"commands"`
}

type sshExportConfig struct {
	Format     string `json:"format"`
	Version    int64  `json:"version"`
	ExportedAt string `json:"exportedAt"`
	Hosts      *struct {
		Groups []sshExportGroup `json:"groups"`
		Items  []sshExportHost  `json:"items"`
	} `json:"hosts,omitempty"`
	QuickCommands *struct {
		Groups []sshExportQuickGroup `json:"groups"`
	} `json:"quickCommands,omitempty"`
}

type sshImportResult struct {
	GroupsCreated      int `json:"groupsCreated"`
	HostsImported      int `json:"hostsImported"`
	HostsSkipped       int `json:"hostsSkipped"`
	QuickGroupsCreated int `json:"quickGroupsCreated"`
	CommandsImported   int `json:"commandsImported"`
	CommandsSkipped    int `json:"commandsSkipped"`
}

/* --------------------------------- 解析工具 -------------------------------- */

func (s *serverState) sshBulkLimit() int {
	if s != nil && s.config != nil {
		if limit := s.config.Get().Limits.Bulk; limit > 0 {
			return limit
		}
	}
	return 5000
}

func sshHasKey(obj map[string]any, key string) bool {
	_, ok := obj[key]
	return ok
}

func sshParseIDParam(c *gin.Context) (string, error) {
	value := c.Param("id")
	if !id.IsUlid(value) {
		return "", fieldError("id", "ID 格式不正确")
	}
	return value, nil
}

func sshParseRequiredStringField(obj map[string]any, field string, minLen, maxLen int, trim bool) (string, error) {
	raw, _, err := zString(obj, field, true)
	if err != nil {
		return "", err
	}
	value := raw
	if trim {
		value = noteTrimSpace(value)
	}
	if err := checkStringRange(value, field, minLen, maxLen, "", ""); err != nil {
		return "", err
	}
	return value, nil
}

func sshParseOptionalStringField(obj map[string]any, field string, minLen, maxLen int, trim bool) (*string, error) {
	raw, present, err := zString(obj, field, false)
	if err != nil {
		return nil, err
	}
	if !present {
		return nil, nil
	}
	value := raw
	if trim {
		value = noteTrimSpace(value)
	}
	if err := checkStringRange(value, field, minLen, maxLen, "", ""); err != nil {
		return nil, err
	}
	return &value, nil
}

func sshParseIntField(obj map[string]any, field string, required bool, def int64, min, max int64) (*int64, error) {
	raw, present := obj[field]
	if !present {
		if required {
			return nil, invalidTypeError(field, "数字", nil, false)
		}
		if def >= 0 {
			v := def
			return &v, nil
		}
		return nil, nil
	}
	minF := float64(min)
	maxF := float64(max)
	n, err := noteParseStrictInt(field, raw, &minF, true, &maxF)
	if err != nil {
		return nil, err
	}
	return &n, nil
}

func sshParseOptionalAnyIntField(obj map[string]any, field string) (*int64, error) {
	raw, present := obj[field]
	if !present {
		return nil, nil
	}
	n, err := noteParseStrictInt(field, raw, nil, true, nil)
	if err != nil {
		return nil, err
	}
	return &n, nil
}

func sshParseBoolField(obj map[string]any, field string) (*bool, error) {
	value, present, err := zBool(obj, field)
	if err != nil {
		return nil, err
	}
	if !present {
		return nil, nil
	}
	return &value, nil
}

func sshParseEnumField(obj map[string]any, field string, required bool, allowed ...string) (*string, error) {
	raw, present, err := zString(obj, field, required)
	if err != nil {
		return nil, err
	}
	if !present {
		return nil, nil
	}
	for _, item := range allowed {
		if raw == item {
			v := raw
			return &v, nil
		}
	}
	quoted := make([]string, len(allowed))
	for i, item := range allowed {
		quoted[i] = `"` + item + `"`
	}
	return nil, fieldError(field, "无效选项：期望以下之一 "+strings.Join(quoted, "|"))
}

func sshArrayValue(obj map[string]any, field string, required bool) ([]any, error) {
	raw, present := obj[field]
	if !present {
		if required {
			return nil, invalidTypeError(field, "数组", nil, false)
		}
		return nil, nil
	}
	arr, ok := raw.([]any)
	if !ok {
		return nil, invalidTypeError(field, "数组", raw, true)
	}
	return arr, nil
}

func (s *serverState) sshParseULIDArray(obj map[string]any, field string, minItems int) ([]string, error) {
	arr, err := sshArrayValue(obj, field, true)
	if err != nil {
		return nil, err
	}
	if len(arr) < minItems {
		return nil, fieldError(field, fmt.Sprintf("数值过小：期望 array >=%d 项", minItems))
	}
	if limit := s.sshBulkLimit(); len(arr) > limit {
		return nil, fieldError(field, fmt.Sprintf("一次最多操作 %d 项", limit))
	}
	out := make([]string, 0, len(arr))
	for i, item := range arr {
		f := fmt.Sprintf("%s.%d", field, i)
		raw, ok := item.(string)
		if !ok {
			return nil, invalidTypeError(f, "string", item, true)
		}
		if !id.IsUlid(raw) {
			return nil, fieldError(f, "ID 格式不正确")
		}
		out = append(out, raw)
	}
	return out, nil
}

func sshParsePositionAnchors(obj map[string]any) (beforeID, afterID *string, err error) {
	before, err := noteNullishUlid(obj, "beforeId")
	if err != nil {
		return nil, nil, err
	}
	after, err := noteNullishUlid(obj, "afterId")
	if err != nil {
		return nil, nil, err
	}
	if before.Value != nil && after.Value != nil {
		return nil, nil, fieldError("", "不能同时指定前后锚点")
	}
	return before.Value, after.Value, nil
}

func sshParseHostPayload(c *gin.Context, partial bool) (*sshHostPayload, error) {
	obj, err := readObject(c)
	if err != nil {
		return nil, err
	}
	out := &sshHostPayload{}

	if partial {
		recognized := []string{"title", "host", "port", "username", "authType", "password", "privateKey", "passphrase", "groupId", "expectedUpdatedAt"}
		hasAny := false
		for _, key := range recognized {
			if sshHasKey(obj, key) {
				hasAny = true
				break
			}
		}
		if !hasAny {
			return nil, fieldError("", "至少提供一个字段")
		}

		if sshHasKey(obj, "title") {
			v, err := sshParseRequiredStringField(obj, "title", 1, 100, true)
			if err != nil {
				return nil, err
			}
			out.Title = &v
		}
		if sshHasKey(obj, "host") {
			v, err := sshParseRequiredStringField(obj, "host", 1, 255, true)
			if err != nil {
				return nil, err
			}
			out.Host = &v
		}
		if sshHasKey(obj, "port") {
			v, err := sshParseIntField(obj, "port", true, -1, 1, 65535)
			if err != nil {
				return nil, err
			}
			p := int(*v)
			out.Port = &p
		}
		if sshHasKey(obj, "username") {
			v, err := sshParseRequiredStringField(obj, "username", 1, 100, true)
			if err != nil {
				return nil, err
			}
			out.Username = &v
		}
		if sshHasKey(obj, "authType") {
			v, err := sshParseEnumField(obj, "authType", true, "password", "key")
			if err != nil {
				return nil, err
			}
			out.AuthType = v
		}
	} else {
		title, err := sshParseRequiredStringField(obj, "title", 1, 100, true)
		if err != nil {
			return nil, err
		}
		out.Title = &title
		host, err := sshParseRequiredStringField(obj, "host", 1, 255, true)
		if err != nil {
			return nil, err
		}
		out.Host = &host
		port, err := sshParseIntField(obj, "port", false, 22, 1, 65535)
		if err != nil {
			return nil, err
		}
		p := int(*port)
		out.Port = &p
		username, err := sshParseRequiredStringField(obj, "username", 1, 100, true)
		if err != nil {
			return nil, err
		}
		out.Username = &username
		authType, err := sshParseEnumField(obj, "authType", true, "password", "key")
		if err != nil {
			return nil, err
		}
		out.AuthType = authType
	}

	if v, err := sshParseOptionalStringField(obj, "password", 0, 10000, false); err != nil {
		return nil, err
	} else {
		out.Password = v
	}
	if v, err := sshParseOptionalStringField(obj, "privateKey", 0, 50000, false); err != nil {
		return nil, err
	} else {
		out.PrivateKey = v
	}
	if v, err := sshParseOptionalStringField(obj, "passphrase", 0, 10000, false); err != nil {
		return nil, err
	} else {
		out.Passphrase = v
	}
	groupID, err := noteNullishUlid(obj, "groupId")
	if err != nil {
		return nil, err
	}
	out.GroupID = groupID
	expected, err := sshParseOptionalAnyIntField(obj, "expectedUpdatedAt")
	if err != nil {
		return nil, err
	}
	if expected != nil && *expected <= 0 {
		return nil, fieldError("expectedUpdatedAt", "数值不合法")
	}
	out.ExpectedUpdatedAt = expected
	return out, nil
}

func sshParseGroupPayload(c *gin.Context, partial bool) (*sshGroupPayload, error) {
	obj, err := readObject(c)
	if err != nil {
		return nil, err
	}
	out := &sshGroupPayload{}
	if partial {
		hasAny := sshHasKey(obj, "name") || sshHasKey(obj, "parentId")
		if !hasAny {
			return nil, fieldError("", "至少提供一个字段")
		}
		if sshHasKey(obj, "name") {
			v, err := sshParseRequiredStringField(obj, "name", 1, 64, true)
			if err != nil {
				return nil, err
			}
			out.Name = &v
		}
	} else {
		name, err := sshParseRequiredStringField(obj, "name", 1, 64, true)
		if err != nil {
			return nil, err
		}
		out.Name = &name
	}
	parentID, err := noteNullishUlid(obj, "parentId")
	if err != nil {
		return nil, err
	}
	out.ParentID = parentID
	return out, nil
}

func (s *serverState) sshParseIDsBody(c *gin.Context) ([]string, error) {
	obj, err := readObject(c)
	if err != nil {
		return nil, err
	}
	return s.sshParseULIDArray(obj, "ids", 1)
}

func sshUniqueStrings(ids []string) []string {
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for _, v := range ids {
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}

func sshParseImportStringArray(obj map[string]any, field string, maxItems int) ([]string, error) {
	arr, err := sshArrayValue(obj, field, false)
	if err != nil || arr == nil {
		return nil, err
	}
	if maxItems > 0 && len(arr) > maxItems {
		return nil, fieldError(field, fmt.Sprintf("数值过大：期望 array <=%d 项", maxItems))
	}
	out := make([]string, 0, len(arr))
	for i, item := range arr {
		f := fmt.Sprintf("%s.%d", field, i)
		raw, ok := item.(string)
		if !ok {
			return nil, invalidTypeError(f, "string", item, true)
		}
		value := noteTrimSpace(raw)
		if err := checkStringRange(value, f, 1, 64, "", ""); err != nil {
			return nil, err
		}
		out = append(out, value)
	}
	return out, nil
}

func (s *serverState) sshParseImportConfig(c *gin.Context) (*sshImportConfig, error) {
	obj, err := readObject(c)
	if err != nil {
		return nil, err
	}
	out := &sshImportConfig{}
	format, _, err := zString(obj, "format", true)
	if err != nil {
		return nil, err
	}
	if format != "haven-ssh" {
		return nil, fieldError("format", `无效选项：期望以下之一 "haven-ssh"`)
	}
	out.Format = format

	versionRaw, present := obj["version"]
	if !present {
		return nil, invalidTypeError("version", "数字", nil, false)
	}
	version, err := noteParseStrictInt("version", versionRaw, nil, true, nil)
	if err != nil {
		return nil, err
	}
	if version != 1 {
		return nil, fieldError("version", "无效选项：期望 1")
	}
	out.Version = version

	if v, present, err := zString(obj, "exportedAt", false); err != nil {
		return nil, err
	} else if present {
		out.ExportedAt = &v
	}

	if raw, present := obj["hosts"]; present {
		hostsObj, ok := raw.(map[string]any)
		if !ok {
			return nil, invalidTypeError("hosts", "object", raw, true)
		}
		hosts := &sshImportHosts{}
		if arr, err := sshArrayValue(hostsObj, "groups", false); err != nil {
			return nil, err
		} else if arr != nil {
			if limit := s.sshBulkLimit(); len(arr) > limit {
				return nil, fieldError("hosts.groups", fmt.Sprintf("一次最多操作 %d 项", limit))
			}
			hosts.Groups = make([]sshImportGroup, 0, len(arr))
			for i, item := range arr {
				prefix := fmt.Sprintf("hosts.groups.%d", i)
				entry, ok := item.(map[string]any)
				if !ok {
					return nil, invalidTypeError(prefix, "object", item, true)
				}
				group := sshImportGroup{}
				name, err := sshParseRequiredStringField(entry, "name", 1, 64, true)
				if err != nil {
					return nil, sshPrefixFieldErr(err, prefix)
				}
				group.Name = name
				if path, err := sshParseImportStringArray(entry, "path", s.sshLimits().GroupDepth); err != nil {
					return nil, sshPrefixFieldErr(err, prefix)
				} else {
					group.Path = path
				}
				if order, err := sshParseOptionalAnyIntField(entry, "sortOrder"); err != nil {
					return nil, sshPrefixFieldErr(err, prefix)
				} else {
					group.SortOrder = order
				}
				hosts.Groups = append(hosts.Groups, group)
			}
		}
		if arr, err := sshArrayValue(hostsObj, "items", false); err != nil {
			return nil, err
		} else if arr != nil {
			if limit := s.sshBulkLimit(); len(arr) > limit {
				return nil, fieldError("hosts.items", fmt.Sprintf("一次最多操作 %d 项", limit))
			}
			hosts.Items = make([]sshImportHost, 0, len(arr))
			for i, item := range arr {
				prefix := fmt.Sprintf("hosts.items.%d", i)
				entry, ok := item.(map[string]any)
				if !ok {
					return nil, invalidTypeError(prefix, "object", item, true)
				}
				host, err := sshParseImportHost(entry, s.sshLimits().GroupDepth)
				if err != nil {
					return nil, sshPrefixFieldErr(err, prefix)
				}
				hosts.Items = append(hosts.Items, host)
			}
		}
		out.Hosts = hosts
	}

	if raw, present := obj["quickCommands"]; present {
		quickObj, ok := raw.(map[string]any)
		if !ok {
			return nil, invalidTypeError("quickCommands", "object", raw, true)
		}
		quick := &sshImportQuick{}
		if arr, err := sshArrayValue(quickObj, "groups", false); err != nil {
			return nil, err
		} else if arr != nil {
			if limit := s.sshBulkLimit(); len(arr) > limit {
				return nil, fieldError("quickCommands.groups", fmt.Sprintf("一次最多操作 %d 项", limit))
			}
			quick.Groups = make([]sshImportQuickGroup, 0, len(arr))
			for i, item := range arr {
				prefix := fmt.Sprintf("quickCommands.groups.%d", i)
				entry, ok := item.(map[string]any)
				if !ok {
					return nil, invalidTypeError(prefix, "object", item, true)
				}
				group := sshImportQuickGroup{}
				title, err := sshParseRequiredStringField(entry, "title", 1, 64, true)
				if err != nil {
					return nil, sshPrefixFieldErr(err, prefix)
				}
				group.Title = title
				if order, err := sshParseOptionalAnyIntField(entry, "sortOrder"); err != nil {
					return nil, sshPrefixFieldErr(err, prefix)
				} else {
					group.SortOrder = order
				}
				if commands, err := sshArrayValue(entry, "commands", false); err != nil {
					return nil, sshPrefixFieldErr(err, prefix)
				} else if commands != nil {
					if limit := s.sshBulkLimit(); len(commands) > limit {
						return nil, fieldError(prefix+".commands", fmt.Sprintf("一次最多操作 %d 项", limit))
					}
					group.Commands = make([]sshImportQuickCommand, 0, len(commands))
					for j, commandItem := range commands {
						cprefix := fmt.Sprintf("%s.commands.%d", prefix, j)
						centry, ok := commandItem.(map[string]any)
						if !ok {
							return nil, invalidTypeError(cprefix, "object", commandItem, true)
						}
						cmd := sshImportQuickCommand{}
						ctitle, err := sshParseRequiredStringField(centry, "title", 1, 64, true)
						if err != nil {
							return nil, sshPrefixFieldErr(err, cprefix)
						}
						cmd.Title = ctitle
						command, _, err := zString(centry, "command", true)
						if err != nil {
							return nil, sshPrefixFieldErr(err, cprefix)
						}
						if err := checkStringRange(command, "command", 1, 10000, "", ""); err != nil {
							return nil, sshPrefixFieldErr(err, cprefix)
						}
						cleaned, err := sshCleanQuickCommand(command)
						if err != nil {
							return nil, sshPrefixFieldErr(err, cprefix)
						}
						cmd.Command = cleaned
						if v, err := sshParseBoolField(centry, "enter"); err != nil {
							return nil, sshPrefixFieldErr(err, cprefix)
						} else {
							cmd.Enter = v
						}
						if v, err := sshParseOptionalAnyIntField(centry, "sortOrder"); err != nil {
							return nil, sshPrefixFieldErr(err, cprefix)
						} else {
							cmd.SortOrder = v
						}
						group.Commands = append(group.Commands, cmd)
					}
				}
				quick.Groups = append(quick.Groups, group)
			}
		}
		out.QuickCommands = quick
	}
	return out, nil
}

func sshPrefixFieldErr(err error, prefix string) error {
	if appErr, ok := err.(*AppError); ok {
		if appErr.Code == "VALIDATION_FAILED" {
			return appErr
		}
	}
	msg := err.Error()
	if idx := strings.Index(msg, "："); idx >= 0 {
		return fieldError(prefix+"."+msg[:idx], msg[idx+len("："):])
	}
	return err
}

func sshParseImportHost(entry map[string]any, maxPathDepth int) (sshImportHost, error) {
	out := sshImportHost{}
	title, err := sshParseRequiredStringField(entry, "title", 1, 100, true)
	if err != nil {
		return out, err
	}
	out.Title = title
	host, err := sshParseRequiredStringField(entry, "host", 1, 255, true)
	if err != nil {
		return out, err
	}
	out.Host = host
	if port, err := sshParseIntField(entry, "port", false, -1, 1, 65535); err != nil {
		return out, err
	} else if port != nil {
		p := int(*port)
		out.Port = &p
	}
	username, err := sshParseRequiredStringField(entry, "username", 1, 100, true)
	if err != nil {
		return out, err
	}
	out.Username = username
	authType, err := sshParseEnumField(entry, "authType", true, "password", "key")
	if err != nil {
		return out, err
	}
	out.AuthType = *authType
	if v, err := sshParseOptionalStringField(entry, "password", 0, 10000, false); err != nil {
		return out, err
	} else {
		out.Password = v
	}
	if v, err := sshParseOptionalStringField(entry, "privateKey", 0, 50000, false); err != nil {
		return out, err
	} else {
		out.PrivateKey = v
	}
	if v, err := sshParseOptionalStringField(entry, "passphrase", 0, 10000, false); err != nil {
		return out, err
	} else {
		out.Passphrase = v
	}
	if path, err := sshParseImportStringArray(entry, "groupPath", maxPathDepth); err != nil {
		return out, err
	} else {
		out.GroupPath = path
	}
	if order, err := sshParseOptionalAnyIntField(entry, "sortOrder"); err != nil {
		return out, err
	} else {
		out.SortOrder = order
	}
	return out, nil
}

func sshParseExportQuery(c *gin.Context) (scope string, includeSecrets bool, err error) {
	obj := noteQueryObject(c)
	scope = "all"
	if raw, present := obj["scope"]; present {
		s, ok := raw.(string)
		if !ok {
			return "", false, invalidTypeError("scope", "string", raw, true)
		}
		switch s {
		case "hosts", "quick", "all":
			scope = s
		default:
			return "", false, fieldError("scope", `无效选项：期望以下之一 "hosts"|"quick"|"all"`)
		}
	}
	includeRaw := "false"
	if raw, present := obj["includeSecrets"]; present {
		s, ok := raw.(string)
		if !ok {
			return "", false, invalidTypeError("includeSecrets", "string", raw, true)
		}
		switch s {
		case "true", "false":
			includeRaw = s
		default:
			return "", false, fieldError("includeSecrets", `无效选项：期望以下之一 "true"|"false"`)
		}
	}
	return scope, includeRaw == "true", nil
}

func sshParseSFTPQueryPath(c *gin.Context, field string, required bool, def string) (string, error) {
	obj := noteQueryObject(c)
	raw, present := obj[field]
	if !present {
		if required {
			return "", invalidTypeError(field, "string", nil, false)
		}
		return def, nil
	}
	value, ok := raw.(string)
	if !ok {
		return "", invalidTypeError(field, "string", raw, true)
	}
	if err := checkStringRange(value, field, 1, 4096, "", ""); err != nil {
		return "", err
	}
	return value, nil
}

func sshParseSFTPQuerySessionID(c *gin.Context) (string, error) {
	obj := noteQueryObject(c)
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
