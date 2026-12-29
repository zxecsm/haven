package httpapi

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/db"
	"github.com/zxecsm/haven/backend/internal/utils/id"
)

const (
	subsonicAPI_VERSION     = "1.16.1"
	subsonicSERVER_TYPE     = "haven"
	subsonicSERVER_VERSION  = "1.0.0"
	subsonicROOT_ID         = "-1"
	subsonicErrorGeneric    = 0
	subsonicErrorMissing    = 10
	subsonicErrorWrongCreds = 40
	subsonicErrorConflict   = 43
	subsonicErrorNotAuth    = 50
	subsonicErrorNotFound   = 70
)

type subsonicError struct {
	code    int
	message string
}

func (e *subsonicError) Error() string { return e.message }

func subsonicNewError(code int, message string) *subsonicError {
	return &subsonicError{code: code, message: message}
}

func subsonicMissingParam(name string) *subsonicError {
	return subsonicNewError(subsonicErrorMissing, "Required parameter is missing: "+name)
}

func subsonicNotFoundErr(message string) *subsonicError {
	return subsonicNewError(subsonicErrorNotFound, message)
}

type subsonicFormat string

const (
	subsonicFormatJSON subsonicFormat = "json"
	subsonicFormatXML  subsonicFormat = "xml"
)

func subsonicParseFormat(value string) subsonicFormat {
	if strings.ToLower(value) == "json" {
		return subsonicFormatJSON
	}
	return subsonicFormatXML
}

func subsonicOKEnvelope(payload map[string]any) map[string]any {
	env := map[string]any{
		"status":        "ok",
		"version":       subsonicAPI_VERSION,
		"type":          subsonicSERVER_TYPE,
		"serverVersion": subsonicSERVER_VERSION,
		"openSubsonic":  true,
	}
	for k, v := range payload {
		env[k] = v
	}
	return env
}

func subsonicFailedEnvelope(code int, message string) map[string]any {
	return map[string]any{
		"status":        "failed",
		"version":       subsonicAPI_VERSION,
		"type":          subsonicSERVER_TYPE,
		"serverVersion": subsonicSERVER_VERSION,
		"openSubsonic":  true,
		"error": map[string]any{
			"code":    code,
			"message": message,
		},
	}
}

func subsonicRender(env map[string]any, format subsonicFormat) (string, string) {
	if format == subsonicFormatJSON {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(map[string]any{"subsonic-response": env})
		body := strings.TrimSuffix(buf.String(), "\n")
		return "application/json; charset=utf-8", body
	}
	return "application/xml; charset=utf-8", subsonicEnvelopeXML(env)
}

func subsonicSendEnvelope(c *gin.Context, env map[string]any, format subsonicFormat) {
	contentType, body := subsonicRender(env, format)
	c.Header("Content-Type", contentType)
	c.Header("Cache-Control", "no-store")
	c.Status(http.StatusOK)
	_, _ = c.Writer.Write([]byte(body))
}

func subsonicErrorPayload(err error) (int, string) {
	var se *subsonicError
	if errors.As(err, &se) {
		return se.code, se.message
	}
	var ae *apperr.Error
	if errors.As(err, &ae) {
		code := subsonicErrorGeneric
		switch ae.Status {
		case http.StatusNotFound:
			code = subsonicErrorNotFound
		case http.StatusForbidden:
			code = subsonicErrorNotAuth
		}
		message := ae.Detail
		if message == "" {
			message = ae.Title
		}
		return code, message
	}
	return subsonicErrorGeneric, "Internal error"
}

/* ---------------------------------- params ---------------------------------- */

type subsonicParams struct {
	values map[string][]string
}

func newSubsonicParams(c *gin.Context) *subsonicParams {
	p := &subsonicParams{values: make(map[string][]string)}
	if c.Request != nil && c.Request.URL != nil {
		p.addURLValues(c.Request.URL.Query())
	}
	p.addSource(parsedBody(c))
	return p
}

func (p *subsonicParams) addURLValues(values url.Values) {
	for key, list := range values {
		if len(list) == 0 {
			continue
		}
		lower := strings.ToLower(key)
		p.values[lower] = append(p.values[lower], list...)
	}
}

func subsonicPlainValue(value any) (string, bool) {
	switch v := value.(type) {
	case string:
		return v, true
	case bool:
		if v {
			return "true", true
		}
		return "false", true
	case json.Number:
		return v.String(), true
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64), true
	case float32:
		return strconv.FormatFloat(float64(v), 'f', -1, 32), true
	case int:
		return strconv.Itoa(v), true
	case int64:
		return strconv.FormatInt(v, 10), true
	case int32:
		return strconv.FormatInt(int64(v), 10), true
	case uint64:
		return strconv.FormatUint(v, 10), true
	}
	return "", false
}

func (p *subsonicParams) addSource(source any) {
	if source == nil {
		return
	}
	switch src := source.(type) {
	case map[string]any:
		for rawKey, rawValue := range src {
			key := strings.ToLower(rawKey)
			existing := p.values[key]
			list := append([]string(nil), existing...)
			switch arr := rawValue.(type) {
			case []any:
				for _, item := range arr {
					if s, ok := subsonicPlainValue(item); ok {
						list = append(list, s)
					}
				}
			default:
				if s, ok := subsonicPlainValue(rawValue); ok {
					list = append(list, s)
				}
			}
			if len(list) > 0 {
				p.values[key] = list
			}
		}
	case map[string]string:
		for rawKey, rawValue := range src {
			key := strings.ToLower(rawKey)
			p.values[key] = append(p.values[key], rawValue)
		}
	case map[string][]string:
		for rawKey, rawValue := range src {
			key := strings.ToLower(rawKey)
			p.values[key] = append(p.values[key], rawValue...)
		}
	}
}

func (p *subsonicParams) get(name string) (string, bool) {
	list := p.values[strings.ToLower(name)]
	if len(list) == 0 {
		return "", false
	}
	return list[len(list)-1], true
}

func (p *subsonicParams) getOrEmpty(name string) string {
	v, _ := p.get(name)
	return v
}

func (p *subsonicParams) getAll(name string) []string {
	list := p.values[strings.ToLower(name)]
	if len(list) == 0 {
		return nil
	}
	out := make([]string, len(list))
	copy(out, list)
	return out
}

func (p *subsonicParams) has(name string) bool {
	_, ok := p.values[strings.ToLower(name)]
	return ok
}

func (p *subsonicParams) intValue(name string, fallback, min, max int) int {
	raw, ok := p.get(name)
	if !ok || strings.TrimSpace(raw) == "" {
		return fallback
	}
	value, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil {
		return fallback
	}
	n := int(value) // truncates toward zero like JS Math.trunc
	if n < min {
		n = min
	}
	if n > max {
		n = max
	}
	return n
}

func (p *subsonicParams) boolValue(name string, fallback bool) bool {
	raw, ok := p.get(name)
	if !ok {
		return fallback
	}
	return raw == "1" || strings.EqualFold(raw, "true") || strings.EqualFold(raw, "yes")
}

/* ------------------------------------ ids ----------------------------------- */

func subsonicTrackID(ulid string) string { return "tr-" + ulid }

func subsonicParseTrackID(raw string) (string, bool) {
	if !strings.HasPrefix(raw, "tr-") {
		return "", false
	}
	value := raw[3:]
	if !id.IsUlid(value) {
		return "", false
	}
	return value, true
}

func subsonicPlaylistID(ulid string) string { return "pl-" + ulid }

func subsonicParsePlaylistID(raw string) (string, bool) {
	if !strings.HasPrefix(raw, "pl-") {
		return "", false
	}
	value := raw[3:]
	if !id.IsUlid(value) {
		return "", false
	}
	return value, true
}

func subsonicHexEncode(value string) string {
	return hex.EncodeToString([]byte(value))
}

func subsonicHexDecode(value string) (string, bool) {
	if len(value)%2 != 0 {
		return "", false
	}
	for i := 0; i < len(value); i++ {
		ch := value[i]
		if (ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F') {
			continue
		}
		return "", false
	}
	decoded, err := hex.DecodeString(value)
	if err != nil {
		return "", false
	}
	return strings.ToValidUTF8(string(decoded), "\uFFFD"), true
}

func subsonicArtistID(artist string) string {
	return "ar-" + subsonicHexEncode(artist)
}

func subsonicParseArtistID(raw string) (string, bool) {
	if !strings.HasPrefix(raw, "ar-") {
		return "", false
	}
	return subsonicHexDecode(raw[3:])
}

func subsonicAlbumID(artist, album string) string {
	return "al-" + subsonicHexEncode(artist) + "-" + subsonicHexEncode(album)
}

type subsonicAlbumRef struct {
	artist string
	album  string
}

func subsonicParseAlbumID(raw string) (subsonicAlbumRef, bool) {
	if !strings.HasPrefix(raw, "al-") {
		return subsonicAlbumRef{}, false
	}
	rest := raw[3:]
	split := strings.IndexByte(rest, '-')
	if split < 0 {
		return subsonicAlbumRef{}, false
	}
	artist, okArtist := subsonicHexDecode(rest[:split])
	album, okAlbum := subsonicHexDecode(rest[split+1:])
	if !okArtist || !okAlbum {
		return subsonicAlbumRef{}, false
	}
	return subsonicAlbumRef{artist: artist, album: album}, true
}

func subsonicIso(value int64) string {
	if value == 0 {
		return ""
	}
	return time.UnixMilli(value).UTC().Format("2006-01-02T15:04:05.000Z")
}

/* ---------------------------------- router ---------------------------------- */

var subsonicBinaryMethods = map[string]bool{
	"stream":      true,
	"download":    true,
	"getcoverart": true,
	"getavatar":   true,
}

func (s *serverState) registerSubsonicRoutes(engine *gin.Engine) {
	if engine == nil {
		return
	}
	group := engine.Group("/rest")
	group.Use(func(c *gin.Context) {
		s.subsonicSetCORS(c)
		if c.Request != nil && c.Request.Method == http.MethodOptions {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
		c.Next()
	})
	group.Use(s.subsonicIPLimitMiddleware(), s.subsonicAnonCoverLimitMiddleware())
	group.Any("/:method", s.handleSubsonic)
}

func (s *serverState) subsonicSetCORS(c *gin.Context) {
	h := c.Writer.Header()
	h.Set("Access-Control-Allow-Origin", "*")
	h.Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
	h.Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
	h.Set("Access-Control-Expose-Headers", "Content-Range, Content-Length, Accept-Ranges, Content-Disposition")
	h.Set("Cross-Origin-Resource-Policy", "cross-origin")
	h.Set("X-Robots-Tag", "noindex")
	h.Set("Referrer-Policy", "no-referrer")
}

func subsonicNormalizeMethod(raw string) string {
	lower := strings.ToLower(raw)
	if strings.HasSuffix(lower, ".view") {
		return lower[:len(lower)-len(".view")]
	}
	return lower
}

func (s *serverState) subsonicContext() context.Context {
	return context.Background()
}

func (s *serverState) handleSubsonic(c *gin.Context) {
	rawMethod := c.Param("method")
	method := subsonicNormalizeMethod(rawMethod)
	params := newSubsonicParams(c)
	format := subsonicParseFormat(params.getOrEmpty("f"))

	if subsonicBinaryMethods[method] {
		s.subsonicHandleBinary(c, method, params)
		return
	}

	session, err := s.subsonicAuthenticate(c, params)
	if err != nil {
		code, message := subsonicErrorPayload(err)
		subsonicSendEnvelope(c, subsonicFailedEnvelope(code, message), format)
		return
	}
	if !s.subsonicApplyUserLimit(c, session) {
		s.subsonicRejectUserLimit(c, false)
		return
	}

	payload, err := s.subsonicDispatch(c, session, method, rawMethod, params)
	if err != nil {
		if _, ok := err.(*subsonicError); !ok {
			var ae *apperr.Error
			if !errors.As(err, &ae) {
				s.logger.Warn("subsonic 请求失败", zap.Error(err))
			}
		}
		code, message := subsonicErrorPayload(err)
		subsonicSendEnvelope(c, subsonicFailedEnvelope(code, message), format)
		return
	}
	subsonicSendEnvelope(c, subsonicOKEnvelope(payload), format)
}

/* ------------------------------- binary serving ----------------------------- */

func (s *serverState) subsonicBinaryError(c *gin.Context, err error) {
	var se *subsonicError
	if errors.As(err, &se) {
		status := http.StatusBadRequest
		switch se.code {
		case subsonicErrorWrongCreds:
			status = http.StatusUnauthorized
		case subsonicErrorNotFound:
			status = http.StatusNotFound
		}
		c.String(status, se.message)
		return
	}
	var ae *apperr.Error
	if errors.As(err, &ae) {
		status := http.StatusInternalServerError
		if ae.Status >= 400 && ae.Status < 600 {
			status = ae.Status
		}
		message := ae.Detail
		if message == "" {
			message = ae.Title
		}
		c.String(status, message)
		return
	}
	c.String(http.StatusInternalServerError, "Internal error")
}

type subsonicFile struct {
	path         string
	mime         string
	downloadName string
}

func (s *serverState) subsonicSendFile(c *gin.Context, file subsonicFile, attachment bool) {
	h := c.Writer.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Accept-Ranges", "bytes")
	h.Set("Cache-Control", "private, max-age=31536000, immutable")
	if file.mime != "" {
		h.Set("Content-Type", file.mime)
	}
	if attachment && file.downloadName != "" {
		h.Set("Content-Disposition", "attachment; filename*=UTF-8''"+fileEncodeURIComponent(file.downloadName))
	}
	f, err := openFileForServing(file.path)
	if err != nil {
		if isNotFoundFileError(err) {
			c.Status(http.StatusNotFound)
			return
		}
		s.logger.Warn("Subsonic 媒体发送失败", zap.Error(err))
		c.Status(http.StatusInternalServerError)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		if isNotFoundFileError(err) {
			c.Status(http.StatusNotFound)
			return
		}
		c.Status(http.StatusInternalServerError)
		return
	}
	http.ServeContent(c.Writer, c.Request, file.downloadName, info.ModTime(), f)
}

func (s *serverState) subsonicHandleBinary(c *gin.Context, method string, params *subsonicParams) {
	// Image loaders often omit auth; covers allow anonymous access to public tracks only.
	if method == "getcoverart" && !params.has("p") && !params.has("t") {
		rawID, ok := params.get("id")
		if !ok || rawID == "" {
			s.subsonicBinaryError(c, subsonicMissingParam("id"))
			return
		}
		file, err := s.subsonicCoverFileAnon(c, rawID)
		if err != nil {
			s.subsonicBinaryError(c, err)
			return
		}
		s.subsonicSendFile(c, file, false)
		return
	}

	session, err := s.subsonicAuthenticate(c, params)
	if err != nil {
		s.subsonicBinaryError(c, err)
		return
	}
	if !s.subsonicApplyUserLimit(c, session) {
		s.subsonicRejectUserLimit(c, true)
		return
	}
	if method == "stream" || method == "download" {
		release, ok := s.subsonicAcquireStream(c, session)
		if !ok {
			c.String(http.StatusTooManyRequests, "Too many concurrent streams")
			return
		}
		defer release()
	}

	if method == "getavatar" {
		username := session.username
		if raw, ok := params.get("username"); ok {
			username = raw
		}
		if !strings.EqualFold(username, session.username) {
			s.subsonicBinaryError(c, subsonicNotFoundErr("User not found"))
			return
		}
		row, err := s.db.Users.FindByID(c.Request.Context(), session.userId)
		if err != nil {
			s.subsonicBinaryError(c, err)
			return
		}
		if row == nil {
			s.subsonicBinaryError(c, subsonicNotFoundErr("User not found"))
			return
		}
		file, err := s.subsonicAvatarFile(c, row)
		if err != nil {
			s.subsonicBinaryError(c, err)
			return
		}
		s.subsonicSendFile(c, file, false)
		return
	}

	rawID, ok := params.get("id")
	if !ok || rawID == "" {
		s.subsonicBinaryError(c, subsonicMissingParam("id"))
		return
	}
	if method == "getcoverart" {
		file, err := s.subsonicCoverFile(c, session, rawID)
		if err != nil {
			s.subsonicBinaryError(c, err)
			return
		}
		s.subsonicSendFile(c, file, false)
		return
	}
	file, err := s.subsonicStreamFile(c, session, rawID)
	if err != nil {
		s.subsonicBinaryError(c, err)
		return
	}
	s.subsonicSendFile(c, file, method == "download")
}

func (s *serverState) subsonicAvatarFile(c *gin.Context, row *db.UserRow) (subsonicFile, error) {
	if row == nil || row.Avatar == "" || !subsonicIsBlobHash(row.Avatar) {
		return subsonicFile{}, apperr.NotFound("头像不存在")
	}
	return subsonicFile{
		path: s.paths.BlobPath(row.Avatar),
		mime: s.lib.BlobMime(c.Request.Context(), row.Avatar),
	}, nil
}

/* -------------------------------- small utils ------------------------------- */

func subsonicSuffixOf(mime string) string {
	value := mime
	if i := strings.IndexByte(value, ';'); i >= 0 {
		value = value[:i]
	}
	value = strings.ToLower(strings.TrimSpace(value))
	switch value {
	case "audio/mpeg", "audio/mp3":
		return "mp3"
	case "audio/flac", "audio/x-flac":
		return "flac"
	case "audio/wav", "audio/x-wav":
		return "wav"
	case "audio/ogg":
		return "ogg"
	case "audio/mp4":
		return "m4a"
	case "audio/aac":
		return "aac"
	case "audio/webm":
		return "webm"
	case "audio/opus":
		return "opus"
	}
	return "mp3"
}

func subsonicFormatAny(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case bool:
		if v {
			return "true"
		}
		return "false"
	case int:
		return strconv.Itoa(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case json.Number:
		return v.String()
	default:
		return fmt.Sprint(v)
	}
}
