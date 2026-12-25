package httpapi

import (
	"context"
	"database/sql"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/library"
)

const bmkMaxImportBytes int64 = 20 * 1024 * 1024

var (
	bmkLineBreakRe = regexp.MustCompile(`\r?\n`)
	bmkHeadingRe   = regexp.MustCompile(`(?i)<H3\b[^>]*>([\s\S]*?)</H3>`)
	bmkLinkRe      = regexp.MustCompile(`(?i)<A\b([^>]*)>([\s\S]*?)</A>`)
	bmkDescRe      = regexp.MustCompile(`(?i)<DD\b[^>]*>([\s\S]*?)(<|$)`)
	bmkDLOpenRe    = regexp.MustCompile(`(?i)<DL\b`)
	bmkDLCloseRe   = regexp.MustCompile(`(?i)</DL>`)
	bmkHTTPURLRe   = regexp.MustCompile(`(?i)^https?://`)
	bmkTagRe       = regexp.MustCompile(`<[^>]*>`)
	bmkHexEntityRe = regexp.MustCompile(`(?i)&#x([0-9a-f]+);`)
	bmkDecEntityRe = regexp.MustCompile(`&#(\d+);`)
	bmkDataURIRe   = regexp.MustCompile(`(?i)^data:([^;,]+)(;base64)?,(.*)$`)
)

var bmkHTMLEscaper = strings.NewReplacer(
	"&", "&amp;",
	"<", "&lt;",
	">", "&gt;",
	`"`, "&quot;",
	"'", "&#39;",
)

func bmkHTMLEscape(value string) string {
	return bmkHTMLEscaper.Replace(value)
}

func bmkAddDate(ms int64) string {
	if ms < 0 {
		ms = 0
	}
	return strconv.FormatInt(ms/1000, 10)
}

func (s *serverState) bmkExportIcon(ctx context.Context, file string) string {
	if file == "" || !library.IsBlobHash(file) {
		return ""
	}
	data, err := readFileBytes(s.paths.BlobPath(file))
	if err != nil || len(data) > bmkMaxExportIcon {
		return ""
	}
	mime := s.bmkBlobMimeOrPNG(ctx, file)
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)
}

func (s *serverState) bmkBlobMimeOrPNG(ctx context.Context, hash string) string {
	mime := "application/octet-stream"
	var rowMime string
	err := s.db.SQL.QueryRowContext(ctx, "SELECT mime FROM library_blob WHERE hash = ?", hash).Scan(&rowMime)
	if err == nil {
		mime = rowMime
	}
	if mime == "" {
		mime = "image/png"
	}
	return mime
}

func readFileBytes(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(file)
}

func (s *serverState) bmkExportBookmarks(ctx context.Context, userID string) (string, error) {
	q := s.db.SQL
	groupRows, err := bmkGroupListByUser(ctx, q, userID)
	if err != nil {
		return "", err
	}
	bookmarkRows, err := bmkBookmarkListByUser(ctx, q, userID)
	if err != nil {
		return "", err
	}
	lines := []string{
		"<!DOCTYPE NETSCAPE-Bookmark-file-1>",
		"<!-- This is an automatically generated file. -->",
		`<META HTTP-EQUIV="Content-Type" CONTENT="text/html; charset=UTF-8">`,
		"<TITLE>Bookmarks</TITLE>",
		"<H1>Bookmarks</H1>",
		"<DL><p>",
	}
	iconCache := make(map[string]string)
	iconFor := func(file string) string {
		if file == "" {
			return ""
		}
		if value, ok := iconCache[file]; ok {
			return value
		}
		value := s.bmkExportIcon(ctx, file)
		iconCache[file] = value
		return value
	}
	renderBookmarks := func(groupID *string, depth int) {
		pad := strings.Repeat("    ", depth)
		for _, bookmark := range bookmarkRows {
			if !bmkNullStringEqual(bookmark.GroupID, groupID) {
				continue
			}
			icon := iconFor(bookmark.Icon)
			iconAttr := ""
			if icon != "" {
				iconAttr = ` ICON="` + bmkHTMLEscape(icon) + `"`
			}
			lines = append(lines, fmt.Sprintf(
				`%s<DT><A HREF="%s" ADD_DATE="%s"%s>%s</A>`,
				pad, bmkHTMLEscape(bookmark.URL), bmkAddDate(bookmark.CreatedAt), iconAttr, bmkHTMLEscape(bookmark.Title),
			))
			if bookmark.Description != "" {
				lines = append(lines, pad+"<DD>"+bmkHTMLEscape(bookmark.Description))
			}
		}
	}
	var renderGroups func(parentID *string, depth int)
	renderGroups = func(parentID *string, depth int) {
		pad := strings.Repeat("    ", depth)
		for _, group := range groupRows {
			if !bmkNullStringEqual(group.ParentID, parentID) {
				continue
			}
			lines = append(lines, fmt.Sprintf(
				`%s<DT><H3 ADD_DATE="%s" LAST_MODIFIED="%s">%s</H3>`,
				pad, bmkAddDate(group.CreatedAt), bmkAddDate(group.UpdatedAt), bmkHTMLEscape(group.Name),
			))
			lines = append(lines, pad+"<DL><p>")
			groupID := group.ID
			renderBookmarks(&groupID, depth+1)
			renderGroups(&groupID, depth+1)
			lines = append(lines, pad+"</DL><p>")
		}
	}
	renderBookmarks(nil, 1)
	renderGroups(nil, 1)
	lines = append(lines, "</DL><p>", "")
	return strings.Join(lines, "\n"), nil
}

func (s *serverState) handleBmkExport(c *gin.Context) {
	user := currentUserFrom(c)
	html, err := s.bmkExportBookmarks(c.Request.Context(), user.ID)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.Header("Content-Disposition", `attachment; filename="bookmarks.html"`)
	c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(html))
}

/* --------------------------------- 浏览器格式导入 ------------------------------ */

type bmkImportedBookmark struct {
	Title       string
	URL         string
	Description string
	Icon        string
}

type bmkImportedGroup struct {
	Name      string
	Bookmarks []*bmkImportedBookmark
	Groups    []*bmkImportedGroup
}

type bmkImportedRoot struct {
	Bookmarks []*bmkImportedBookmark
	Groups    []*bmkImportedGroup
}

func bmkDecodeCodePoint(raw string, radix int) string {
	var code int64
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		var digit int
		switch {
		case ch >= '0' && ch <= '9':
			digit = int(ch - '0')
		case ch >= 'a' && ch <= 'f':
			digit = int(ch-'a') + 10
		case ch >= 'A' && ch <= 'F':
			digit = int(ch-'A') + 10
		default:
			return "\uFFFD"
		}
		if digit >= radix {
			return "\uFFFD"
		}
		code = code*int64(radix) + int64(digit)
		if code > 0x10ffff {
			return "\uFFFD"
		}
	}
	if code < 0 || code > 0x10ffff || (code >= 0xd800 && code <= 0xdfff) {
		return "\uFFFD"
	}
	return string(rune(code))
}

func bmkDecodeEntities(value string) string {
	value = bmkHexEntityRe.ReplaceAllStringFunc(value, func(match string) string {
		sub := bmkHexEntityRe.FindStringSubmatch(match)
		if len(sub) < 2 {
			return "\uFFFD"
		}
		return bmkDecodeCodePoint(sub[1], 16)
	})
	value = bmkDecEntityRe.ReplaceAllStringFunc(value, func(match string) string {
		sub := bmkDecEntityRe.FindStringSubmatch(match)
		if len(sub) < 2 {
			return "\uFFFD"
		}
		return bmkDecodeCodePoint(sub[1], 10)
	})
	value = strings.ReplaceAll(value, "&nbsp;", " ")
	value = strings.ReplaceAll(value, "&quot;", `"`)
	value = strings.ReplaceAll(value, "&#39;", "'")
	value = strings.ReplaceAll(value, "&lt;", "<")
	value = strings.ReplaceAll(value, "&gt;", ">")
	value = strings.ReplaceAll(value, "&amp;", "&")
	return value
}

func bmkStrippedText(value string) string {
	withoutTags := bmkTagRe.ReplaceAllString(value, " ")
	decoded := bmkDecodeEntities(withoutTags)
	return strings.Join(strings.Fields(decoded), " ")
}

func bmkReadAttribute(attributes, name string) string {
	pattern := regexp.MustCompile(`(?i)` + regexp.QuoteMeta(name) + `\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))`)
	match := pattern.FindStringSubmatch(attributes)
	if match == nil {
		return ""
	}
	value := ""
	if match[1] != "" {
		value = match[1]
	} else if match[2] != "" {
		value = match[2]
	} else if match[3] != "" {
		value = match[3]
	}
	return strings.TrimSpace(bmkDecodeEntities(value))
}

func bmkParseImportHTML(html string) *bmkImportedRoot {
	root := &bmkImportedRoot{
		Bookmarks: make([]*bmkImportedBookmark, 0),
		Groups:    make([]*bmkImportedGroup, 0),
	}
	stack := make([]*bmkImportedGroup, 0)
	var pendingGroup *bmkImportedGroup
	var lastBookmark *bmkImportedBookmark

	for _, rawLine := range bmkLineBreakRe.Split(html, -1) {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		heading := bmkHeadingRe.FindStringSubmatch(line)
		link := bmkLinkRe.FindStringSubmatch(line)
		description := bmkDescRe.FindStringSubmatch(line)

		if heading != nil {
			name := bmkStrippedText(heading[1])
			if name == "" {
				name = "未命名分组"
			}
			group := &bmkImportedGroup{
				Name:      name,
				Bookmarks: make([]*bmkImportedBookmark, 0),
				Groups:    make([]*bmkImportedGroup, 0),
			}
			var parent *bmkImportedGroup
			if len(stack) > 0 {
				parent = stack[len(stack)-1]
			}
			if parent != nil {
				parent.Groups = append(parent.Groups, group)
			} else {
				root.Groups = append(root.Groups, group)
			}
			pendingGroup = group
			lastBookmark = nil
		}

		if link != nil {
			pendingGroup = nil
			linkURL := bmkReadAttribute(link[1], "href")
			if bmkHTTPURLRe.MatchString(linkURL) {
				bookmark := &bmkImportedBookmark{
					Title:       bmkStrippedText(link[2]),
					URL:         linkURL,
					Description: "",
					Icon:        bmkReadAttribute(link[1], "icon"),
				}
				var parent *bmkImportedGroup
				if len(stack) > 0 {
					parent = stack[len(stack)-1]
				}
				if parent != nil {
					parent.Bookmarks = append(parent.Bookmarks, bookmark)
				} else {
					root.Bookmarks = append(root.Bookmarks, bookmark)
				}
				lastBookmark = bookmark
			}
		} else if description != nil && lastBookmark != nil {
			lastBookmark.Description = bmkStrippedText(description[1])
		}

		if bmkDLOpenRe.MatchString(line) {
			var entry *bmkImportedGroup
			if pendingGroup != nil {
				entry = pendingGroup
			} else if len(stack) > 0 {
				entry = stack[len(stack)-1]
			}
			stack = append(stack, entry)
			pendingGroup = nil
			lastBookmark = nil
		}
		if bmkDLCloseRe.MatchString(line) {
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
			pendingGroup = nil
			lastBookmark = nil
		}
	}
	return root
}

func bmkFlattenImported(root *bmkImportedRoot, depthLimit int) *bmkImportedRoot {
	var collect func(group *bmkImportedGroup, out *[]*bmkImportedBookmark)
	collect = func(group *bmkImportedGroup, out *[]*bmkImportedBookmark) {
		*out = append(*out, group.Bookmarks...)
		for _, child := range group.Groups {
			collect(child, out)
		}
	}
	var walk func(group *bmkImportedGroup, depth int, out *bmkImportedGroup)
	walk = func(group *bmkImportedGroup, depth int, out *bmkImportedGroup) {
		out.Bookmarks = append(out.Bookmarks, group.Bookmarks...)
		for _, child := range group.Groups {
			if depth >= depthLimit {
				collect(child, &out.Bookmarks)
				continue
			}
			copyGroup := &bmkImportedGroup{Name: child.Name}
			out.Groups = append(out.Groups, copyGroup)
			walk(child, depth+1, copyGroup)
		}
	}
	result := &bmkImportedRoot{Bookmarks: append([]*bmkImportedBookmark{}, root.Bookmarks...)}
	for _, group := range root.Groups {
		copyGroup := &bmkImportedGroup{Name: group.Name}
		result.Groups = append(result.Groups, copyGroup)
		walk(group, 1, copyGroup)
	}
	return result
}

type bmkPlannedGroup struct {
	Key       string
	Name      string
	ParentKey string
}

type bmkPlannedBookmark struct {
	GroupKey    string
	Title       string
	URL         string
	Description string
	Icon        string
}

type bmkImportResult struct {
	Groups    int `json:"groups"`
	Bookmarks int `json:"bookmarks"`
	Skipped   int `json:"skipped"`
}

func (s *serverState) bmkImportBookmarks(ctx context.Context, userID, html string) (*bmkImportResult, error) {
	_, _, depthLimit := s.bmkLimits()
	parsed := bmkFlattenImported(bmkParseImportHTML(html), depthLimit)
	q := s.db.SQL

	const rootKey = "root"
	existingKey := func(idValue string) string { return "existing:" + idValue }
	existingGroups, err := bmkGroupListByUser(ctx, q, userID)
	if err != nil {
		return nil, err
	}
	groupCache := make(map[string]string)
	for _, group := range existingGroups {
		parentKey := rootKey
		if group.ParentID.Valid {
			parentKey = existingKey(group.ParentID.String)
		}
		groupCache[parentKey+"\x00"+group.Name] = existingKey(group.ID)
	}
	activeKeys, err := bmkBookmarkListActiveKeys(ctx, q, userID)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, len(activeKeys))
	for _, item := range activeKeys {
		groupKey := rootKey
		if item.GroupID != nil {
			groupKey = existingKey(*item.GroupID)
		}
		seen[groupKey+"\x00"+item.URL] = struct{}{}
	}
	plannedGroups := make([]bmkPlannedGroup, 0)
	plannedBookmarks := make([]bmkPlannedBookmark, 0)
	skipped := 0

	resolveGroup := func(group *bmkImportedGroup, parentKey string) string {
		cacheKey := parentKey + "\x00" + group.Name
		if cached, ok := groupCache[cacheKey]; ok {
			return cached
		}
		key := fmt.Sprintf("new:%d", len(plannedGroups))
		groupCache[cacheKey] = key
		plannedGroups = append(plannedGroups, bmkPlannedGroup{Key: key, Name: group.Name, ParentKey: parentKey})
		return key
	}
	planBookmark := func(item *bmkImportedBookmark, groupKey string) {
		normalized, err := bmkNormalizeURL(item.URL)
		if err != nil {
			skipped++
			return
		}
		dedupeKey := groupKey + "\x00" + normalized
		if _, ok := seen[dedupeKey]; ok {
			skipped++
			return
		}
		seen[dedupeKey] = struct{}{}
		plannedBookmarks = append(plannedBookmarks, bmkPlannedBookmark{
			GroupKey:    groupKey,
			Title:       item.Title,
			URL:         normalized,
			Description: item.Description,
			Icon:        item.Icon,
		})
	}
	var planGroups func(list []*bmkImportedGroup, parentKey string)
	planGroups = func(list []*bmkImportedGroup, parentKey string) {
		for _, group := range list {
			groupKey := resolveGroup(group, parentKey)
			for _, bookmark := range group.Bookmarks {
				planBookmark(bookmark, groupKey)
			}
			planGroups(group.Groups, groupKey)
		}
	}
	for _, bookmark := range parsed.Bookmarks {
		planBookmark(bookmark, rootKey)
	}
	planGroups(parsed.Groups, rootKey)

	if err := s.bmkAssertCanImportBookmarks(ctx, q, userID, len(plannedBookmarks), len(plannedGroups)); err != nil {
		return nil, err
	}

	maxIconDataLength := (bmkMaxIconBytes*4+2)/3 + 256
	iconCache := make(map[string]string)
	resolveIcon := func(raw string) string {
		if raw == "" {
			return ""
		}
		if cached, ok := iconCache[raw]; ok {
			return cached
		}
		if jsLength(raw) > maxIconDataLength {
			iconCache[raw] = ""
			return ""
		}
		trimmed := strings.TrimSpace(raw)
		match := bmkDataURIRe.FindStringSubmatch(trimmed)
		if match == nil || match[1] == "" || match[2] == "" || match[3] == "" {
			iconCache[raw] = ""
			return ""
		}
		if jsLength(match[3]) > maxIconDataLength {
			iconCache[raw] = ""
			return ""
		}
		decoded, err := bmkDecodeBase64(match[3])
		file := ""
		if err == nil && len(decoded) > 0 && len(decoded) <= bmkMaxIconBytes {
			if hash, saveErr := s.bmkSaveIconBuffer(ctx, decoded, match[1]); saveErr == nil {
				file = hash
			}
		}
		iconCache[raw] = file
		return file
	}
	for i := range plannedBookmarks {
		plannedBookmarks[i].Icon = resolveIcon(plannedBookmarks[i].Icon)
	}

	now := bmkNow()
	createdGroupIDs := make([]string, 0, len(plannedGroups))
	createdBookmarkIDs := make([]string, 0, len(plannedBookmarks))
	iconRefs := make([]struct {
		ID   string
		Icon string
	}, 0)
	cleanup := func() {
		for _, ref := range iconRefs {
			_ = s.lib.RemoveRef(ctx, bmkIconOwnerType, ref.ID)
		}
		for _, idValue := range createdBookmarkIDs {
			_, _ = bmkBookmarkDeleteRow(ctx, s.db.SQL, userID, idValue)
		}
		for i := len(createdGroupIDs) - 1; i >= 0; i-- {
			_, _ = bmkGroupRemove(ctx, s.db.SQL, userID, createdGroupIDs[i])
		}
	}

	err = s.db.WithTx(ctx, func(tx *sql.Tx) error {
		if err := s.bmkAssertCanImportBookmarks(ctx, tx, userID, len(plannedBookmarks), len(plannedGroups)); err != nil {
			return err
		}
		groupIDs := make(map[string]string)
		resolveTarget := func(key string) *string {
			if key == rootKey {
				return nil
			}
			if strings.HasPrefix(key, "existing:") {
				value := strings.TrimPrefix(key, "existing:")
				return &value
			}
			if value, ok := groupIDs[key]; ok {
				return &value
			}
			return nil
		}
		for index, group := range plannedGroups {
			row, err := bmkGroupCreate(ctx, tx, bmkNewID(), userID, resolveTarget(group.ParentKey), group.Name, now+int64(index), now+int64(index))
			if err != nil {
				return err
			}
			groupIDs[group.Key] = row.ID
			createdGroupIDs = append(createdGroupIDs, row.ID)
		}
		for index, item := range plannedBookmarks {
			title := bmkSliceJS(strings.TrimSpace(item.Title), 200)
			if title == "" {
				title = bmkFallbackTitle(item.URL)
			}
			description := bmkSliceJS(strings.TrimSpace(item.Description), 2000)
			row, err := bmkBookmarkCreate(ctx, tx, bmkCreateRowInput{
				ID:          bmkNewID(),
				UserID:      userID,
				GroupID:     resolveTarget(item.GroupKey),
				Title:       title,
				URL:         item.URL,
				Icon:        item.Icon,
				Description: description,
				TagsText:    "",
				Pinned:      false,
				SortOrder:   now + int64(index),
				Now:         now + int64(index),
			})
			if err != nil {
				return err
			}
			createdBookmarkIDs = append(createdBookmarkIDs, row.ID)
			if row.Icon != "" {
				iconRefs = append(iconRefs, struct {
					ID   string
					Icon string
				}{ID: row.ID, Icon: row.Icon})
			}
		}
		return nil
	})
	if err != nil {
		cleanup()
		return nil, err
	}
	for _, ref := range iconRefs {
		if err := s.lib.SetRef(ctx, bmkIconOwnerType, ref.ID, userID, ref.Icon); err != nil {
			cleanup()
			return nil, err
		}
	}
	s.bmkEmit(userID, map[string]any{
		"kind":      "bookmarks-imported",
		"groups":    len(plannedGroups),
		"bookmarks": len(plannedBookmarks),
		"skipped":   skipped,
	})
	return &bmkImportResult{
		Groups:    len(plannedGroups),
		Bookmarks: len(plannedBookmarks),
		Skipped:   skipped,
	}, nil
}

func (s *serverState) handleBmkImport(c *gin.Context) {
	var html string
	if text, ok := parsedBody(c).(string); ok {
		html = text
	} else if contentMediaType(c.Request) == "text/html" {
		if c.Request.ContentLength > bmkMaxImportBytes {
			c.Error(&statusError{status: http.StatusRequestEntityTooLarge})
			return
		}
		data, err := io.ReadAll(io.LimitReader(c.Request.Body, bmkMaxImportBytes+1))
		if err != nil {
			c.Error(err)
			return
		}
		if int64(len(data)) > bmkMaxImportBytes {
			c.Error(&statusError{status: http.StatusRequestEntityTooLarge})
			return
		}
		html = string(data)
	}
	if strings.TrimSpace(html) == "" {
		abortWithError(c, apperr.BadRequest("导入内容为空"))
		return
	}
	user := currentUserFrom(c)
	result, err := s.bmkImportBookmarks(c.Request.Context(), user.ID, html)
	if err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}
