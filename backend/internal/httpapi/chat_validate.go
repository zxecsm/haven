package httpapi

import (
	"fmt"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/utils/id"
)

type chatGroupUserQuery struct {
	Q      string
	Page   int
	Limit  int
	Cursor string
}

func chatParseParamULID(c *gin.Context, param string) (string, error) {
	value := c.Param(param)
	if !id.IsUlid(value) {
		return "", fieldError("", "ID 格式不正确")
	}
	return value, nil
}

func chatBodyULID(obj map[string]any, field string) (string, error) {
	raw, present := obj[field]
	if !present {
		return "", invalidTypeError(field, "string", nil, false)
	}
	value, ok := raw.(string)
	if !ok {
		return "", invalidTypeError(field, "string", raw, true)
	}
	if !id.IsUlid(value) {
		return "", fieldError(field, "ID 格式不正确")
	}
	return value, nil
}

func chatBodyRequiredString(obj map[string]any, field string, trim bool, min, max int) (string, error) {
	raw, _, err := zString(obj, field, true)
	if err != nil {
		return "", err
	}
	value := raw
	if trim {
		value = noteTrimSpace(value)
	}
	if err := checkStringRange(value, field, min, max, "", ""); err != nil {
		return "", err
	}
	return value, nil
}

func chatBodyOptionalString(obj map[string]any, field string, trim bool, max int) (*string, error) {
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
	if err := checkStringRange(value, field, 0, max, "", ""); err != nil {
		return nil, err
	}
	return &value, nil
}

func chatBodyRequiredBool(obj map[string]any, field string) (bool, error) {
	raw, present := obj[field]
	if !present {
		return false, invalidTypeError(field, "boolean", nil, false)
	}
	value, ok := raw.(bool)
	if !ok {
		return false, invalidTypeError(field, "boolean", raw, true)
	}
	return value, nil
}

func chatBodyOptionalArray(obj map[string]any, field string) ([]any, bool, error) {
	raw, present := obj[field]
	if !present {
		return nil, false, nil
	}
	arr, ok := raw.([]any)
	if !ok {
		return nil, true, invalidTypeError(field, "数组", raw, true)
	}
	return arr, true, nil
}

func chatParseIDArrayValue(arr []any, field string, minLen, maxLen int) ([]string, error) {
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
	if minLen > 0 && len(arr) < minLen {
		return nil, fieldError(field, fmt.Sprintf("数值过小：期望 array >=%d 项", minLen))
	}
	if maxLen > 0 && len(arr) > maxLen {
		return nil, fieldError(field, fmt.Sprintf("数值过大：期望 array <=%d 项", maxLen))
	}
	return out, nil
}

func chatBodyIDArray(obj map[string]any, field string, minLen, maxLen int) ([]string, error) {
	raw, present := obj[field]
	if !present {
		return nil, invalidTypeError(field, "数组", nil, false)
	}
	arr, ok := raw.([]any)
	if !ok {
		return nil, invalidTypeError(field, "数组", raw, true)
	}
	return chatParseIDArrayValue(arr, field, minLen, maxLen)
}

func chatBodyOptionalIDArray(obj map[string]any, field string, maxLen int) ([]string, error) {
	arr, present, err := chatBodyOptionalArray(obj, field)
	if err != nil || !present {
		return nil, err
	}
	return chatParseIDArrayValue(arr, field, 0, maxLen)
}

func chatQueryObject(c *gin.Context) map[string]any {
	return noteQueryObject(c)
}

func chatQueryTrimmedDefault(obj map[string]any, field string, max int, def string) (string, error) {
	raw, present, err := zString(obj, field, false)
	if err != nil {
		return "", err
	}
	if !present {
		return def, nil
	}
	value := noteTrimSpace(raw)
	if err := checkStringRange(value, field, 0, max, "", ""); err != nil {
		return "", err
	}
	return value, nil
}

func chatQueryOptionalStringRaw(obj map[string]any, field string, max int) (string, bool, error) {
	raw, present, err := zString(obj, field, false)
	if err != nil {
		return "", false, err
	}
	if !present {
		return "", false, nil
	}
	if err := checkStringRange(raw, field, 0, max, "", ""); err != nil {
		return "", true, err
	}
	return raw, true, nil
}

func chatQueryOptionalTrimmedString(obj map[string]any, field string, max int) (string, bool, error) {
	raw, present, err := zString(obj, field, false)
	if err != nil {
		return "", false, err
	}
	if !present {
		return "", false, nil
	}
	value := noteTrimSpace(raw)
	if err := checkStringRange(value, field, 0, max, "", ""); err != nil {
		return "", true, err
	}
	return value, true, nil
}

func chatQueryCoercedInt(obj map[string]any, field string, def int, hasDefault bool, min int, minInclusive bool, max int, hasMax bool) (int, bool, error) {
	raw, present := obj[field]
	if !present {
		if hasDefault {
			return def, false, nil
		}
		return 0, false, nil
	}
	minVal := float64(min)
	var maxPtr *float64
	if hasMax {
		v := float64(max)
		maxPtr = &v
	}
	n, err := noteParseCoercedNumber(field, raw, true, &minVal, minInclusive, maxPtr)
	if err != nil {
		return 0, true, err
	}
	return int(n), true, nil
}

func parseChatConversationsQuery(c *gin.Context) (chatConversationQuery, error) {
	obj := chatQueryObject(c)
	page, _, err := chatQueryCoercedInt(obj, "page", 1, true, 1, true, 0, false)
	if err != nil {
		return chatConversationQuery{}, err
	}
	pageSize, _, err := chatQueryCoercedInt(obj, "pageSize", 200, true, 1, true, 200, true)
	if err != nil {
		return chatConversationQuery{}, err
	}
	limit, hasLimit, err := chatQueryCoercedInt(obj, "limit", 0, false, 1, true, 200, true)
	if err != nil {
		return chatConversationQuery{}, err
	}
	if hasLimit {
		pageSize = limit
	}
	cursorRaw, _, err := chatQueryOptionalStringRaw(obj, "cursor", 4096)
	if err != nil {
		return chatConversationQuery{}, err
	}
	q, err := chatQueryTrimmedDefault(obj, "q", 64, "")
	if err != nil {
		return chatConversationQuery{}, err
	}
	return chatConversationQuery{Page: page, PageSize: pageSize, Q: q, Cursor: cursorRaw}, nil
}

func parseChatMessagesQuery(c *gin.Context) (chatMessageQuery, error) {
	obj := chatQueryObject(c)
	out := chatMessageQuery{Limit: 50}
	parsePositive := func(field string) (*int64, error) {
		raw, present := obj[field]
		if !present {
			return nil, nil
		}
		zero := float64(0)
		n, err := noteParseCoercedNumber(field, raw, true, &zero, false, nil)
		if err != nil {
			return nil, err
		}
		v := n
		return &v, nil
	}
	var err error
	if out.Before, err = parsePositive("before"); err != nil {
		return out, err
	}
	if out.After, err = parsePositive("after"); err != nil {
		return out, err
	}
	if out.From, err = parsePositive("from"); err != nil {
		return out, err
	}
	if out.To, err = parsePositive("to"); err != nil {
		return out, err
	}
	if v, _, err := chatQueryOptionalStringRaw(obj, "beforeId", 64); err != nil {
		return out, err
	} else {
		out.BeforeID = v
	}
	if v, _, err := chatQueryOptionalStringRaw(obj, "afterId", 64); err != nil {
		return out, err
	} else {
		out.AfterID = v
	}
	limit, _, err := chatQueryCoercedInt(obj, "limit", 50, true, 1, true, 200, true)
	if err != nil {
		return out, err
	}
	out.Limit = limit
	if v, present, err := chatQueryOptionalTrimmedString(obj, "q", 200); err != nil {
		return out, err
	} else if present {
		out.Q = v
	}
	return out, nil
}

func parseChatGroupUserQuery(c *gin.Context) (chatGroupUserQuery, error) {
	obj := chatQueryObject(c)
	q, err := chatQueryTrimmedDefault(obj, "q", 32, "")
	if err != nil {
		return chatGroupUserQuery{}, err
	}
	page, _, err := chatQueryCoercedInt(obj, "page", 1, true, 1, true, 100000, true)
	if err != nil {
		return chatGroupUserQuery{}, err
	}
	limit, _, err := chatQueryCoercedInt(obj, "limit", 20, true, 1, true, 50, true)
	if err != nil {
		return chatGroupUserQuery{}, err
	}
	cursorRaw, _, err := chatQueryOptionalStringRaw(obj, "cursor", 4096)
	if err != nil {
		return chatGroupUserQuery{}, err
	}
	return chatGroupUserQuery{Q: q, Page: page, Limit: limit, Cursor: cursorRaw}, nil
}

func parseChatGroupMembersQuery(c *gin.Context) (string, error) {
	obj := chatQueryObject(c)
	return chatQueryTrimmedDefault(obj, "q", 32, "")
}

func parseChatSendInput(c *gin.Context) (chatSendInput, error) {
	obj, err := readObject(c)
	if err != nil {
		return chatSendInput{}, err
	}
	msgType, err := uploadParseRequiredEnum(obj, "type", "text", "image", "file", "voice")
	if err != nil {
		return chatSendInput{}, err
	}
	out := chatSendInput{Type: msgType}
	if rawID, present, err := chatBodyOptionalStringRaw(obj, "id", 0); err != nil {
		return out, err
	} else if present && rawID != "" {
		if !id.IsUlid(rawID) {
			return out, fieldError("id", "ID 格式不正确")
		}
		out.ID = rawID
	}
	if text, present, err := chatBodyOptionalStringRaw(obj, "text", 4000); err != nil {
		return out, err
	} else if present {
		out.Text = text
		out.HasText = true
	}
	if key, present, err := chatBodyOptionalStringRaw(obj, "key", 100); err != nil {
		return out, err
	} else if present {
		out.Key = key
		out.HasKey = true
	}
	if name, present, err := chatBodyOptionalStringRaw(obj, "name", 200); err != nil {
		return out, err
	} else if present {
		out.Name = name
		out.HasName = true
	}
	if raw, present := obj["duration"]; present {
		n, err := noteParseStrictNumber("duration", raw)
		if err != nil {
			return out, err
		}
		minVal, maxVal := noteNumberBounds(0, 3600)
		if err := noteValidateZodNumber("duration", n, false, minVal, true, maxVal); err != nil {
			return out, err
		}
		out.Duration = &n
	}
	if replyTo, present, err := chatBodyOptionalStringRaw(obj, "replyToId", 0); err != nil {
		return out, err
	} else if present {
		if !id.IsUlid(replyTo) {
			return out, fieldError("replyToId", "ID 格式不正确")
		}
		out.ReplyToID = replyTo
	}
	return out, nil
}

func chatBodyOptionalStringRaw(obj map[string]any, field string, max int) (string, bool, error) {
	raw, present, err := zString(obj, field, false)
	if err != nil {
		return "", false, err
	}
	if !present {
		return "", false, nil
	}
	if max > 0 {
		if err := checkStringRange(raw, field, 0, max, "", ""); err != nil {
			return "", true, err
		}
	}
	return raw, true, nil
}

func parseChatGroupCreateInput(c *gin.Context) (chatGroupCreateInput, error) {
	obj, err := readObject(c)
	if err != nil {
		return chatGroupCreateInput{}, err
	}
	name, err := chatBodyRequiredString(obj, "name", true, 1, 30)
	if err != nil {
		return chatGroupCreateInput{}, err
	}
	memberIDs, err := chatBodyOptionalIDArray(obj, "memberIds", 10000)
	if err != nil {
		return chatGroupCreateInput{}, err
	}
	avatarPtr, err := chatBodyOptionalString(obj, "avatar", false, 100)
	if err != nil {
		return chatGroupCreateInput{}, err
	}
	avatar := ""
	if avatarPtr != nil {
		avatar = *avatarPtr
	}
	return chatGroupCreateInput{Name: name, MemberIDs: memberIDs, Avatar: avatar}, nil
}

func parseChatGroupUpdateInput(c *gin.Context) (chatGroupUpdateInput, error) {
	obj, err := readObject(c)
	if err != nil {
		return chatGroupUpdateInput{}, err
	}
	out := chatGroupUpdateInput{}
	hasAny := false
	if raw, present := obj["name"]; present {
		hasAny = true
		value, ok := raw.(string)
		if !ok {
			return out, invalidTypeError("name", "string", raw, true)
		}
		value = noteTrimSpace(value)
		if err := checkStringRange(value, "name", 1, 30, "", ""); err != nil {
			return out, err
		}
		out.Name = &value
	}
	if raw, present := obj["announcement"]; present {
		hasAny = true
		value, ok := raw.(string)
		if !ok {
			return out, invalidTypeError("announcement", "string", raw, true)
		}
		if err := checkStringRange(value, "announcement", 0, 500, "", ""); err != nil {
			return out, err
		}
		out.Announcement = &value
	}
	if raw, present := obj["avatar"]; present {
		hasAny = true
		value, ok := raw.(string)
		if !ok {
			return out, invalidTypeError("avatar", "string", raw, true)
		}
		if err := checkStringRange(value, "avatar", 0, 100, "", ""); err != nil {
			return out, err
		}
		out.Avatar = &value
	}
	if !hasAny {
		return out, fieldError("", "至少提供一个字段")
	}
	return out, nil
}

func parseChatGroupNicknameInput(c *gin.Context) (string, error) {
	obj, err := readObject(c)
	if err != nil {
		return "", err
	}
	return chatBodyRequiredString(obj, "nickname", true, 0, 32)
}

func parseChatBoolField(c *gin.Context, field string) (bool, error) {
	obj, err := readObject(c)
	if err != nil {
		return false, err
	}
	return chatBodyRequiredBool(obj, field)
}

func parseChatDraftInput(c *gin.Context) (string, error) {
	obj, err := readObject(c)
	if err != nil {
		return "", err
	}
	content, _, err := zString(obj, "content", true)
	if err != nil {
		return "", err
	}
	if err := checkStringRange(content, "content", 0, 4000, "", ""); err != nil {
		return "", err
	}
	return content, nil
}

func parseChatRemarkInput(c *gin.Context) (string, error) {
	obj, err := readObject(c)
	if err != nil {
		return "", err
	}
	return chatBodyRequiredString(obj, "remark", true, 0, 32)
}

func parseChatFriendRequestCreate(c *gin.Context) (string, error) {
	obj, err := readObject(c)
	if err != nil {
		return "", err
	}
	return chatBodyULID(obj, "userId")
}

func parseChatForwardInput(c *gin.Context, s *serverState) (string, []string, error) {
	obj, err := readObject(c)
	if err != nil {
		return "", nil, err
	}
	toConvID, err := chatBodyULID(obj, "toConversationId")
	if err != nil {
		return "", nil, err
	}
	ids, err := s.noteParseBulkIDList(obj, "ids")
	if err != nil {
		return "", nil, err
	}
	return toConvID, ids, nil
}

func parseChatBatchIDs(c *gin.Context, s *serverState, field string) ([]string, error) {
	obj, err := readObject(c)
	if err != nil {
		return nil, err
	}
	return s.noteParseBulkIDList(obj, field)
}

func parseChatBatchBoolIDs(c *gin.Context, s *serverState, field, boolField string) ([]string, bool, error) {
	obj, err := readObject(c)
	if err != nil {
		return nil, false, err
	}
	ids, err := s.noteParseBulkIDList(obj, field)
	if err != nil {
		return nil, false, err
	}
	flag, err := chatBodyRequiredBool(obj, boolField)
	if err != nil {
		return nil, false, err
	}
	return ids, flag, nil
}

func parseChatGroupAddMembersInput(c *gin.Context) ([]string, error) {
	obj, err := readObject(c)
	if err != nil {
		return nil, err
	}
	return chatBodyIDArray(obj, "userIds", 1, 10000)
}

func parseChatGroupTransferInput(c *gin.Context) (string, error) {
	obj, err := readObject(c)
	if err != nil {
		return "", err
	}
	return chatBodyULID(obj, "userId")
}
