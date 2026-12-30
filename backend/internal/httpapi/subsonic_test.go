package httpapi

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/zxecsm/haven/backend/internal/config"
	"github.com/zxecsm/haven/backend/internal/db"
	"github.com/zxecsm/haven/backend/internal/library"
	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/password"
	"github.com/zxecsm/haven/backend/internal/utils/secret"
)

const (
	subsonicTestAdminPassword  = "subsonic-admin-pass"
	subsonicTestAdminLoginPass = "admin-login-pass-123"
	subsonicTestPNGBase64      = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="
)

type subsonicTestEnv struct {
	t       *testing.T
	dir     string
	paths   config.Paths
	store   *config.Store
	db      *db.DB
	lib     *library.Service
	state   *serverState
	engine  *gin.Engine
	adminID string
	pass    string
}

type subsonicTestResp struct {
	code   int
	header http.Header
	body   []byte
}

func subsonicTestWAV(seconds int) []byte {
	sampleRate := 8000
	samples := sampleRate * seconds
	dataSize := samples * 2
	buf := make([]byte, 44+dataSize)
	copy(buf[0:4], "RIFF")
	putLE32(buf[4:8], uint32(36+dataSize))
	copy(buf[8:12], "WAVE")
	copy(buf[12:16], "fmt ")
	putLE32(buf[16:20], 16)
	putLE16(buf[20:22], 1)
	putLE16(buf[22:24], 1)
	putLE32(buf[24:28], uint32(sampleRate))
	putLE32(buf[28:32], uint32(sampleRate*2))
	putLE16(buf[32:34], 2)
	putLE16(buf[34:36], 16)
	copy(buf[36:40], "data")
	putLE32(buf[40:44], uint32(dataSize))
	return buf
}

func putLE16(dst []byte, v uint16) {
	dst[0] = byte(v)
	dst[1] = byte(v >> 8)
}

func putLE32(dst []byte, v uint32) {
	dst[0] = byte(v)
	dst[1] = byte(v >> 8)
	dst[2] = byte(v >> 16)
	dst[3] = byte(v >> 24)
}

func subsonicTestPNG() []byte {
	data, err := base64.StdEncoding.DecodeString(subsonicTestPNGBase64)
	if err != nil {
		panic(err)
	}
	return data
}

func subsonicTestNewEnv(t *testing.T) *subsonicTestEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	dir := t.TempDir()
	paths := config.NewPaths(dir)
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	env := config.Env{LogLevel: "silent", CookieSecure: "auto", TrustProxy: "off"}
	store, err := config.NewStore(paths, env)
	if err != nil {
		t.Fatal(err)
	}
	database, err := db.Open(paths.DBFile)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if _, err := database.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.EnsureInitialUser(context.Background(), database, subsonicTestAdminLoginPass, io.Discard, true); err != nil {
		t.Fatal(err)
	}
	lib := &library.Service{DB: database, Paths: paths, Config: store}
	state := newServerState(Deps{
		Env:     env,
		Paths:   paths,
		Config:  store,
		Logger:  zap.NewNop(),
		DB:      database,
		Library: lib,
	})
	engine := gin.New()
	engine.Use(RecoveryMiddleware(zap.NewNop()), BodyParserMiddleware(), state.session.attachUser())
	state.registerSubsonicRoutes(engine)

	admin, err := database.Users.FindByUsername(context.Background(), "admin")
	if err != nil || admin == nil {
		t.Fatalf("find admin: %v", err)
	}
	e := &subsonicTestEnv{
		t: t, dir: dir, paths: paths, store: store, db: database, lib: lib,
		state: state, engine: engine, adminID: admin.ID,
	}
	e.rotateCredential("admin", subsonicTestAdminPassword, true)
	return e
}

func (e *subsonicTestEnv) rotateCredential(username, password string, enabled bool) {
	e.t.Helper()
	user, err := e.db.Users.FindByUsername(context.Background(), username)
	if err != nil || user == nil {
		e.t.Fatalf("find user %s: %v", username, err)
	}
	cfg := e.store.Get()
	enc, err := secret.Encrypt(map[string]string{"password": password}, cfg.SecretKeys.Current, cfg.SecretKeys.Keys)
	if err != nil {
		e.t.Fatal(err)
	}
	enabledInt := 0
	if enabled {
		enabledInt = 1
	}
	now := time.Now().UnixMilli()
	_, err = e.db.SQL.ExecContext(context.Background(),
		`INSERT INTO music_subsonic_account (user_id, password_enc, enabled, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(user_id) DO UPDATE SET password_enc = excluded.password_enc,
		   enabled = excluded.enabled, updated_at = excluded.updated_at`,
		user.ID, enc, enabledInt, now, now)
	if err != nil {
		e.t.Fatal(err)
	}
	if username == "admin" {
		e.pass = password
	}
}

func (e *subsonicTestEnv) createUser(username string, superadmin bool) *db.UserRow {
	e.t.Helper()
	hash, err := password.Hash("member-login-pass-123")
	if err != nil {
		e.t.Fatal(err)
	}
	row, err := e.db.Users.Create(context.Background(), db.CreateUserInput{
		ID:           id.New(),
		Username:     username,
		DisplayName:  username,
		PasswordHash: hash,
		Role:         "member",
		IsSuperadmin: superadmin,
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return row
}

func (e *subsonicTestEnv) addTrack(userID, title, artist, album, lyrics, visibility string, duration float64, coverHash string) (string, string) {
	e.t.Helper()
	wav := subsonicTestWAV(int(duration))
	if duration == 0 {
		wav = subsonicTestWAV(1)
	}
	blob, err := e.lib.StoreBuffer(context.Background(), wav, "audio/wav")
	if err != nil {
		e.t.Fatal(err)
	}
	trackID := id.New()
	now := time.Now().UnixMilli()
	_, err = e.db.SQL.ExecContext(context.Background(),
		`INSERT INTO music_track
		 (id, user_id, title, artist, album, duration, path, cover, lyrics, visibility, size,
		  title_sort, artist_sort, album_sort, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		trackID, userID, title, artist, album, duration, blob.Hash, coverHash, lyrics, visibility,
		blob.Size, title, artist, album, now, now)
	if err != nil {
		e.t.Fatal(err)
	}
	return trackID, blob.Hash
}

func (e *subsonicTestEnv) addCover() string {
	e.t.Helper()
	blob, err := e.lib.StoreBuffer(context.Background(), subsonicTestPNG(), "image/png")
	if err != nil {
		e.t.Fatal(err)
	}
	return blob.Hash
}

func (e *subsonicTestEnv) do(method, path string, values map[string]string, headers map[string]string) *subsonicTestResp {
	e.t.Helper()
	query := url.Values{}
	for k, v := range values {
		query.Set(k, v)
	}
	return e.doValues(method, path, query, headers)
}

func (e *subsonicTestEnv) doValues(method, path string, values url.Values, headers map[string]string) *subsonicTestResp {
	e.t.Helper()
	target := path
	if len(values) > 0 {
		target += "?" + values.Encode()
	}
	req := httptest.NewRequest(method, target, nil)
	if req.Body == nil {
		req.Body = http.NoBody
	}
	req.RemoteAddr = "192.0.2.10:51234"
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.engine.ServeHTTP(rec, req)
	res := rec.Result()
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return &subsonicTestResp{code: res.StatusCode, header: res.Header, body: body}
}

func (e *subsonicTestEnv) auth(extra map[string]string) map[string]string {
	out := map[string]string{
		"u": "admin",
		"p": e.pass,
		"v": "1.16.1",
		"c": "haven-test",
		"f": "json",
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func (e *subsonicTestEnv) tokenAuth(salt string, extra map[string]string) map[string]string {
	sum := md5.Sum([]byte(e.pass + salt))
	out := map[string]string{
		"u": "admin",
		"t": hex.EncodeToString(sum[:]),
		"s": salt,
		"v": "1.16.1",
		"c": "haven-test",
		"f": "json",
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func subsonicTestEnvelope(t *testing.T, res *subsonicTestResp) map[string]any {
	t.Helper()
	var wrapper map[string]any
	if err := json.Unmarshal(res.body, &wrapper); err != nil {
		t.Fatalf("decode subsonic json: %v body=%s", err, res.body)
	}
	env, ok := wrapper["subsonic-response"].(map[string]any)
	if !ok {
		t.Fatalf("missing subsonic-response: %s", res.body)
	}
	return env
}

func subsonicTestOK(t *testing.T, res *subsonicTestResp) map[string]any {
	t.Helper()
	if res.code != http.StatusOK {
		t.Fatalf("expected HTTP 200, got %d body=%s", res.code, res.body)
	}
	env := subsonicTestEnvelope(t, res)
	if env["status"] != "ok" {
		t.Fatalf("expected status ok: %s", res.body)
	}
	if env["version"] != "1.16.1" {
		t.Fatalf("expected version 1.16.1: %s", res.body)
	}
	return env
}

func subsonicTestFailed(t *testing.T, res *subsonicTestResp, code float64) map[string]any {
	t.Helper()
	if res.code != http.StatusOK {
		t.Fatalf("expected HTTP 200, got %d body=%s", res.code, res.body)
	}
	env := subsonicTestEnvelope(t, res)
	if env["status"] != "failed" {
		t.Fatalf("expected failed: %s", res.body)
	}
	errObj, _ := env["error"].(map[string]any)
	if errObj == nil || errObj["code"] != code {
		t.Fatalf("expected error code %.0f, got %s", code, res.body)
	}
	return env
}

func subsonicTestStringMap(t *testing.T, wrapper map[string]any) map[string]string {
	t.Helper()
	data, err := json.Marshal(wrapper)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]string
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func subsonicTestList(t *testing.T, value any) []any {
	t.Helper()
	list, ok := value.([]any)
	if !ok {
		t.Fatalf("expected array, got %T (%v)", value, value)
	}
	return list
}

func TestSubsonicAuthAndPing(t *testing.T) {
	e := subsonicTestNewEnv(t)

	plain := e.do(http.MethodGet, "/rest/ping.view", e.auth(nil), nil)
	env := subsonicTestOK(t, plain)
	if env["type"] != "haven" || env["serverVersion"] != "1.0.0" {
		t.Fatalf("unexpected envelope: %v", env)
	}

	token := e.do(http.MethodGet, "/rest/ping", e.tokenAuth("abc123", nil), nil)
	subsonicTestOK(t, token)

	encoded := hex.EncodeToString([]byte(e.pass))
	enc := e.do(http.MethodGet, "/rest/ping", e.auth(map[string]string{"p": "enc:" + encoded}), nil)
	subsonicTestOK(t, enc)

	// Reusing one token + salt must never trip the failure lockout.
	creds := e.tokenAuth("reused-salt", nil)
	for i := 0; i < 25; i++ {
		res := e.do(http.MethodGet, "/rest/ping", creds, nil)
		subsonicTestOK(t, res)
	}

	// Wrong password is an API error: HTTP 200 + code 40.
	wrong := e.do(http.MethodGet, "/rest/ping", e.auth(map[string]string{"p": "wrong"}), nil)
	subsonicTestFailed(t, wrong, 40)

	// Conflicting auth mechanisms and missing parameters map to protocol codes.
	conflict := e.tokenAuth("salt1", nil)
	conflict["p"] = e.pass
	subsonicTestFailed(t, e.do(http.MethodGet, "/rest/ping", conflict, nil), 43)
	subsonicTestFailed(t, e.do(http.MethodGet, "/rest/ping", map[string]string{"f": "json"}, nil), 10)
	subsonicTestFailed(t, e.do(http.MethodGet, "/rest/ping", map[string]string{
		"u": "admin", "s": "x", "f": "json",
	}, nil), 10)
	subsonicTestFailed(t, e.do(http.MethodGet, "/rest/ping", map[string]string{
		"u": "admin", "t": "abc", "f": "json",
	}, nil), 10)

	// Unknown method still authenticates first and returns a protocol failure.
	unknown := e.do(http.MethodGet, "/rest/notARealMethod", e.auth(nil), nil)
	subsonicTestFailed(t, unknown, 0)

	// POST form parameters work as well as query parameters.
	form := url.Values{}
	for k, v := range e.auth(nil) {
		form.Set(k, v)
	}
	req := httptest.NewRequest(http.MethodPost, "/rest/ping", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.RemoteAddr = "192.0.2.10:51234"
	rec := httptest.NewRecorder()
	e.engine.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("post ping status=%d", rec.Code)
	}
	var postBody map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &postBody); err != nil {
		t.Fatalf("decode post: %v", err)
	}
	postEnv := postBody["subsonic-response"].(map[string]any)
	if postEnv["status"] != "ok" {
		t.Fatalf("post ping failed: %s", rec.Body.String())
	}
}

func TestSubsonicLockoutAndCredentialLifecycle(t *testing.T) {
	e := subsonicTestNewEnv(t)

	// Clear prior state with a successful auth.
	subsonicTestOK(t, e.do(http.MethodGet, "/rest/ping", e.auth(nil), nil))
	for i := 0; i < 20; i++ {
		subsonicTestFailed(t, e.do(http.MethodGet, "/rest/ping", e.auth(map[string]string{"p": "wrong"}), nil), 40)
	}
	locked := e.do(http.MethodGet, "/rest/ping", e.auth(nil), nil)
	subsonicTestFailed(t, locked, 40)

	// A fresh server instance is used for disable/delete semantics because the
	// failure lockout above applies to the same username+IP bucket.
	e2 := subsonicTestNewEnv(t)
	subsonicTestOK(t, e2.do(http.MethodGet, "/rest/ping", e2.auth(nil), nil))
	if _, err := e2.db.SQL.Exec("UPDATE music_subsonic_account SET enabled = 0 WHERE user_id = ?", e2.adminID); err != nil {
		t.Fatal(err)
	}
	subsonicTestFailed(t, e2.do(http.MethodGet, "/rest/ping", e2.auth(nil), nil), 40)
	if _, err := e2.db.SQL.Exec("UPDATE music_subsonic_account SET enabled = 1 WHERE user_id = ?", e2.adminID); err != nil {
		t.Fatal(err)
	}
	subsonicTestOK(t, e2.do(http.MethodGet, "/rest/ping", e2.auth(nil), nil))
	if _, err := e2.db.SQL.Exec("DELETE FROM music_subsonic_account WHERE user_id = ?", e2.adminID); err != nil {
		t.Fatal(err)
	}
	subsonicTestFailed(t, e2.do(http.MethodGet, "/rest/ping", e2.auth(nil), nil), 40)

	// Credential rotation and secret-key rotation both keep working.
	e2.rotateCredential("admin", "rotated-pass-1", true)
	subsonicTestOK(t, e2.do(http.MethodGet, "/rest/ping", e2.auth(nil), nil))
	oldCfg := e2.store.Get()
	oldKeyID := oldCfg.SecretKeys.Current
	oldKey := oldCfg.SecretKeys.Keys[oldKeyID]
	newKeyID := "key_rotated_test"
	newSecret := "abcdefghijklmnopqrstuvwxyz0123456789ABCDEF"
	if _, err := e2.store.Update(func(cfg *config.FileConfig) error {
		cfg.SecretKeys.Keys[newKeyID] = newSecret
		cfg.SecretKeys.Current = newKeyID
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Existing row encrypted under old key is still decryptable.
	subsonicTestOK(t, e2.do(http.MethodGet, "/rest/ping", e2.auth(nil), nil))
	// Re-encrypt with new key and drop old key, then auth still succeeds.
	newEnc, err := secret.Encrypt(map[string]string{"password": "rotated-pass-1"}, newKeyID, map[string]string{newKeyID: newSecret})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e2.db.SQL.Exec("UPDATE music_subsonic_account SET password_enc = ? WHERE user_id = ?", newEnc, e2.adminID); err != nil {
		t.Fatal(err)
	}
	if _, err := e2.store.Update(func(cfg *config.FileConfig) error {
		cfg.SecretKeys.Keys = map[string]string{newKeyID: newSecret}
		cfg.SecretKeys.Current = newKeyID
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_ = oldKey
	subsonicTestOK(t, e2.do(http.MethodGet, "/rest/ping", e2.auth(nil), nil))
}

func TestSubsonicLibraryHierarchyAndSearch(t *testing.T) {
	e := subsonicTestNewEnv(t)
	cover := e.addCover()
	track1, _ := e.addTrack(e.adminID, "First Song", "Test Artist", "Test Album",
		"[ar:Test Artist]\n[00:00.00]第一句\n[00:01.50]第二句\n[00:01.50]翻译", "private", 1, cover)
	track2, _ := e.addTrack(e.adminID, "Second Song", "Test Artist", "Test Album",
		"纯文本第一行\n纯文本第二行", "private", 2, "")
	_ = track2

	folders := subsonicTestOK(t, e.do(http.MethodGet, "/rest/getMusicFolders", e.auth(nil), nil))
	musicFolders := folders["musicFolders"].(map[string]any)
	if len(subsonicTestList(t, musicFolders["musicFolder"])) != 1 {
		t.Fatalf("expected one music folder: %v", folders)
	}

	artists := subsonicTestOK(t, e.do(http.MethodGet, "/rest/getArtists", e.auth(nil), nil))
	indexes := subsonicTestList(t, artists["artists"].(map[string]any)["index"])
	if len(indexes) != 1 {
		t.Fatalf("expected one index group: %v", artists)
	}
	group := indexes[0].(map[string]any)
	artistList := subsonicTestList(t, group["artist"])
	artist := artistList[0].(map[string]any)
	if artist["name"] != "Test Artist" || artist["albumCount"] != float64(1) {
		t.Fatalf("unexpected artist payload: %v", artist)
	}
	artistID := artist["id"].(string)

	idx := subsonicTestOK(t, e.do(http.MethodGet, "/rest/getIndexes", e.auth(nil), nil))
	if len(subsonicTestList(t, idx["indexes"].(map[string]any)["index"])) != 1 {
		t.Fatalf("expected indexes: %v", idx)
	}

	detail := subsonicTestOK(t, e.do(http.MethodGet, "/rest/getArtist", e.auth(map[string]string{"id": artistID}), nil))
	artistDetail := detail["artist"].(map[string]any)
	albums := subsonicTestList(t, artistDetail["album"])
	if len(albums) != 1 || albums[0].(map[string]any)["name"] != "Test Album" {
		t.Fatalf("unexpected artist albums: %v", detail)
	}
	albumID := albums[0].(map[string]any)["id"].(string)

	list := subsonicTestOK(t, e.do(http.MethodGet, "/rest/getAlbumList2",
		e.auth(map[string]string{"type": "alphabeticalByName", "size": "10"}), nil))
	albumList := subsonicTestList(t, list["albumList2"].(map[string]any)["album"])
	if len(albumList) != 1 {
		t.Fatalf("expected one album in albumList2: %v", list)
	}
	list1 := subsonicTestOK(t, e.do(http.MethodGet, "/rest/getAlbumList",
		e.auth(map[string]string{"type": "alphabeticalByArtist", "size": "10"}), nil))
	if len(subsonicTestList(t, list1["albumList"].(map[string]any)["album"])) != 1 {
		t.Fatalf("expected one album in albumList: %v", list1)
	}

	album := subsonicTestOK(t, e.do(http.MethodGet, "/rest/getAlbum", e.auth(map[string]string{"id": albumID}), nil))
	albumObj := album["album"].(map[string]any)
	songs := subsonicTestList(t, albumObj["song"])
	if len(songs) != 2 || albumObj["songCount"] != float64(2) {
		t.Fatalf("unexpected album songs: %v", album)
	}

	directory := subsonicTestOK(t, e.do(http.MethodGet, "/rest/getMusicDirectory", e.auth(map[string]string{"id": "-1"}), nil))
	if len(subsonicTestList(t, directory["directory"].(map[string]any)["child"])) == 0 {
		t.Fatalf("root directory should contain artists: %v", directory)
	}
	artistDir := subsonicTestOK(t, e.do(http.MethodGet, "/rest/getMusicDirectory", e.auth(map[string]string{"id": artistID}), nil))
	if len(subsonicTestList(t, artistDir["directory"].(map[string]any)["child"])) != 1 {
		t.Fatalf("artist directory unexpected: %v", artistDir)
	}
	albumDir := subsonicTestOK(t, e.do(http.MethodGet, "/rest/getMusicDirectory", e.auth(map[string]string{"id": albumID}), nil))
	if len(subsonicTestList(t, albumDir["directory"].(map[string]any)["child"])) != 2 {
		t.Fatalf("album directory unexpected: %v", albumDir)
	}

	song := subsonicTestOK(t, e.do(http.MethodGet, "/rest/getSong", e.auth(map[string]string{"id": "tr-" + track1}), nil))
	songObj := song["song"].(map[string]any)
	if songObj["title"] != "First Song" || songObj["albumId"] != albumID {
		t.Fatalf("unexpected song: %v", song)
	}

	// Lyrics: OpenSubsonic extension + structured synced/plain lyrics + legacy endpoint.
	ext := subsonicTestOK(t, e.do(http.MethodGet, "/rest/getOpenSubsonicExtensions", e.auth(nil), nil))
	extJSON, _ := json.Marshal(ext["openSubsonicExtensions"])
	if string(extJSON) != `[{"name":"songLyrics","versions":[1]}]` {
		t.Fatalf("unexpected OpenSubsonic extensions: %s", extJSON)
	}
	synced := subsonicTestOK(t, e.do(http.MethodGet, "/rest/getLyricsBySongId",
		e.auth(map[string]string{"id": "tr-" + track1}), nil))
	structured := subsonicTestList(t, synced["lyricsList"].(map[string]any)["structuredLyrics"])
	firstLyrics := structured[0].(map[string]any)
	if firstLyrics["synced"] != true {
		t.Fatalf("expected synced lyrics: %v", firstLyrics)
	}
	lines := subsonicTestList(t, firstLyrics["line"])
	if len(lines) != 2 {
		t.Fatalf("unexpected lyric lines: %v", lines)
	}
	line0 := lines[0].(map[string]any)
	line1 := lines[1].(map[string]any)
	if line0["start"] != float64(0) || line0["value"] != "第一句" ||
		line1["start"] != float64(1500) || line1["value"] != "第二句\n翻译" {
		t.Fatalf("unexpected lyric line payload: %v", lines)
	}
	legacy := subsonicTestOK(t, e.do(http.MethodGet, "/rest/getLyrics",
		e.auth(map[string]string{"id": "tr-" + track1}), nil))
	if !strings.Contains(legacy["lyrics"].(map[string]any)["value"].(string), "[00:01.50]第二句") {
		t.Fatalf("legacy lyrics should return raw LRC: %v", legacy)
	}
	plain := subsonicTestOK(t, e.do(http.MethodGet, "/rest/getLyricsBySongId",
		e.auth(map[string]string{"id": "tr-" + track2}), nil))
	plainStructured := subsonicTestList(t, plain["lyricsList"].(map[string]any)["structuredLyrics"])[0].(map[string]any)
	if plainStructured["synced"] != false {
		t.Fatalf("plain lyrics should be unsynced: %v", plainStructured)
	}
	plainLines := subsonicTestList(t, plainStructured["line"])
	if len(plainLines) != 2 || plainLines[0].(map[string]any)["value"] != "纯文本第一行" {
		t.Fatalf("unexpected plain lyrics: %v", plainLines)
	}
	lyricsByArtist := subsonicTestOK(t, e.do(http.MethodGet, "/rest/getLyrics",
		e.auth(map[string]string{"artist": "Test Artist", "title": "First Song"}), nil))
	if lyricsByArtist["lyrics"].(map[string]any)["title"] != "First Song" {
		t.Fatalf("getLyrics by artist/title failed: %v", lyricsByArtist)
	}
	subsonicTestFailed(t, e.do(http.MethodGet, "/rest/getLyrics",
		e.auth(map[string]string{"artist": "Test Artist"}), nil), 10)
	subsonicTestFailed(t, e.do(http.MethodGet, "/rest/getLyrics",
		e.auth(map[string]string{"title": "First Song"}), nil), 10)

	// Search and random songs.
	search := subsonicTestOK(t, e.do(http.MethodGet, "/rest/search3",
		e.auth(map[string]string{"query": "First", "songCount": "10", "albumCount": "10", "artistCount": "10"}), nil))
	result := search["searchResult3"].(map[string]any)
	if len(subsonicTestList(t, result["song"])) != 1 || result["song"].([]any)[0].(map[string]any)["title"] != "First Song" {
		t.Fatalf("unexpected search result: %v", search)
	}
	search2 := subsonicTestOK(t, e.do(http.MethodGet, "/rest/search2",
		e.auth(map[string]string{"query": "Test", "songCount": "1"}), nil))
	if len(subsonicTestList(t, search2["searchResult2"].(map[string]any)["song"])) != 1 {
		t.Fatalf("unexpected search2: %v", search2)
	}
	emptySearch := subsonicTestOK(t, e.do(http.MethodGet, "/rest/search",
		e.auth(map[string]string{"query": ""}), nil))
	if len(subsonicTestList(t, emptySearch["searchResult"].(map[string]any)["song"])) != 0 {
		t.Fatalf("empty search should be empty: %v", emptySearch)
	}
	random := subsonicTestOK(t, e.do(http.MethodGet, "/rest/getRandomSongs", e.auth(map[string]string{"size": "2"}), nil))
	if len(subsonicTestList(t, random["randomSongs"].(map[string]any)["song"])) != 2 {
		t.Fatalf("expected 2 random songs: %v", random)
	}
	genres := subsonicTestOK(t, e.do(http.MethodGet, "/rest/getGenres", e.auth(nil), nil))
	if len(subsonicTestList(t, genres["genres"].(map[string]any)["genre"])) != 0 {
		t.Fatalf("expected empty genres: %v", genres)
	}
	songsByGenre := subsonicTestOK(t, e.do(http.MethodGet, "/rest/getSongsByGenre", e.auth(nil), nil))
	if len(subsonicTestList(t, songsByGenre["songsByGenre"].(map[string]any)["song"])) != 0 {
		t.Fatalf("expected empty songsByGenre: %v", songsByGenre)
	}

	license := subsonicTestOK(t, e.do(http.MethodGet, "/rest/getLicense", e.auth(nil), nil))
	if license["license"].(map[string]any)["valid"] != true {
		t.Fatalf("license should be valid: %v", license)
	}
	user := subsonicTestOK(t, e.do(http.MethodGet, "/rest/getUser", e.auth(nil), nil))
	if user["user"].(map[string]any)["username"] != "admin" {
		t.Fatalf("unexpected current user: %v", user)
	}
	users := subsonicTestOK(t, e.do(http.MethodGet, "/rest/getUsers", e.auth(nil), nil))
	if len(subsonicTestList(t, users["users"].(map[string]any)["user"])) != 1 {
		t.Fatalf("unexpected users: %v", users)
	}

	// Optional empty client endpoints return complete empty structures.
	for _, method := range []string{
		"getArtistInfo", "getArtistInfo2", "getAlbumInfo", "getAlbumInfo2",
		"getSimilarSongs", "getSimilarSongs2", "getTopSongs", "getPodcasts",
		"getNewestPodcasts", "getInternetRadioStations", "getChatMessages",
		"getVideos", "getCaptions", "getShares", "getBookmarks", "getPlayQueue",
		"getNowPlaying", "jukeboxcontrol", "getTranscodeDecision",
		"createBookmark", "deleteBookmark", "savePlayQueue", "setRating", "scrobble",
	} {
		res := e.do(http.MethodGet, "/rest/"+method, e.auth(nil), nil)
		if res.code != http.StatusOK {
			t.Fatalf("%s status=%d body=%s", method, res.code, res.body)
		}
		env := subsonicTestEnvelope(t, res)
		if env["status"] != "ok" {
			t.Fatalf("%s failed: %s", method, res.body)
		}
	}
}

func TestSubsonicStreamDownloadCoverAndScan(t *testing.T) {
	e := subsonicTestNewEnv(t)
	cover := e.addCover()
	trackID, _ := e.addTrack(e.adminID, "First Song", "Test Artist", "Test Album", "lyrics", "private", 1, cover)

	full := e.do(http.MethodGet, "/rest/stream", e.auth(map[string]string{"id": "tr-" + trackID}), nil)
	if full.code != http.StatusOK {
		t.Fatalf("stream status=%d body=%s", full.code, full.body)
	}
	if full.header.Get("Accept-Ranges") != "bytes" || !strings.Contains(full.header.Get("Content-Type"), "audio/wav") {
		t.Fatalf("stream headers unexpected: %v", full.header)
	}
	if len(full.body) < 44 {
		t.Fatalf("stream body too short: %d", len(full.body))
	}

	rangeRes := e.do(http.MethodGet, "/rest/stream", e.auth(map[string]string{"id": "tr-" + trackID}),
		map[string]string{"Range": "bytes=0-99"})
	if rangeRes.code != http.StatusPartialContent {
		t.Fatalf("range status=%d body=%s", rangeRes.code, rangeRes.body)
	}
	if !strings.Contains(rangeRes.header.Get("Content-Range"), "bytes 0-99/") {
		t.Fatalf("range header unexpected: %v", rangeRes.header)
	}

	download := e.do(http.MethodGet, "/rest/download", e.auth(map[string]string{"id": "tr-" + trackID}), nil)
	if download.code != http.StatusOK || !strings.Contains(download.header.Get("Content-Disposition"), "attachment") {
		t.Fatalf("download unexpected: %d %v", download.code, download.header)
	}

	// Authed cover works for private track; anonymous cover hides private tracks.
	authedCover := e.do(http.MethodGet, "/rest/getCoverArt", e.auth(map[string]string{"id": "tr-" + trackID}), nil)
	if authedCover.code != http.StatusOK || !strings.Contains(authedCover.header.Get("Content-Type"), "image/png") {
		t.Fatalf("authed cover unexpected: %d %v", authedCover.code, authedCover.header)
	}
	hidden := e.do(http.MethodGet, "/rest/getCoverArt", map[string]string{"id": "tr-" + trackID}, nil)
	if hidden.code != http.StatusNotFound {
		t.Fatalf("private anonymous cover should 404, got %d %s", hidden.code, hidden.body)
	}
	if _, err := e.db.SQL.Exec("UPDATE music_track SET visibility = 'public' WHERE id = ?", trackID); err != nil {
		t.Fatal(err)
	}
	anonCover := e.do(http.MethodGet, "/rest/getCoverArt", map[string]string{"id": "tr-" + trackID}, nil)
	if anonCover.code != http.StatusOK || !strings.Contains(anonCover.header.Get("Content-Type"), "image/png") {
		t.Fatalf("public anonymous cover unexpected: %d %v", anonCover.code, anonCover.header)
	}
	// Cover via album ID and playlist/protocol errors.
	albumID := subsonicAlbumID("Test Artist", "Test Album")
	albumCover := e.do(http.MethodGet, "/rest/getCoverArt", e.auth(map[string]string{"id": albumID}), nil)
	if albumCover.code != http.StatusOK {
		t.Fatalf("album cover status=%d", albumCover.code)
	}
	wrongCover := e.do(http.MethodGet, "/rest/getCoverArt", e.auth(map[string]string{"id": "tr-" + trackID, "p": "wrong"}), nil)
	if wrongCover.code != http.StatusUnauthorized {
		t.Fatalf("wrong cover credentials status=%d", wrongCover.code)
	}
	missingUserCover := e.do(http.MethodGet, "/rest/getCoverArt", map[string]string{"id": "tr-" + trackID, "p": "wrong"}, nil)
	if missingUserCover.code != http.StatusBadRequest {
		t.Fatalf("missing user cover credentials status=%d", missingUserCover.code)
	}
	missingCoverID := e.do(http.MethodGet, "/rest/getCoverArt", nil, nil)
	if missingCoverID.code != http.StatusBadRequest {
		t.Fatalf("missing cover id status=%d", missingCoverID.code)
	}

	// Scan status reflects visible track count.
	scan := subsonicTestOK(t, e.do(http.MethodGet, "/rest/getScanStatus", e.auth(nil), nil))
	scanStatus := scan["scanStatus"].(map[string]any)
	if scanStatus["scanning"] != false || scanStatus["count"] != float64(1) {
		t.Fatalf("unexpected scan status: %v", scan)
	}
	start := subsonicTestOK(t, e.do(http.MethodGet, "/rest/startScan", e.auth(nil), nil))
	if start["scanStatus"].(map[string]any)["count"] != float64(1) {
		t.Fatalf("unexpected startScan: %v", start)
	}

	// Missing track is a not-found protocol error for API routes and plain 404 binary error.
	missingSong := e.do(http.MethodGet, "/rest/getSong", e.auth(map[string]string{"id": "tr-00000000000000000000000000"}), nil)
	subsonicTestFailed(t, missingSong, 70)
	missingStream := e.do(http.MethodGet, "/rest/stream", e.auth(map[string]string{"id": "tr-00000000000000000000000000"}), nil)
	if missingStream.code != http.StatusNotFound {
		t.Fatalf("missing stream status=%d", missingStream.code)
	}
}

func TestSubsonicXMLResponse(t *testing.T) {
	e := subsonicTestNewEnv(t)
	xmlRes := e.do(http.MethodGet, "/rest/getMusicFolders", e.auth(map[string]string{"f": "xml"}), nil)
	if xmlRes.code != http.StatusOK {
		t.Fatalf("xml status=%d", xmlRes.code)
	}
	if !strings.Contains(xmlRes.header.Get("Content-Type"), "application/xml") {
		t.Fatalf("xml content-type=%s", xmlRes.header.Get("Content-Type"))
	}
	text := string(xmlRes.body)
	for _, needle := range []string{`<subsonic-response`, `xmlns="http://subsonic.org/restapi"`, `status="ok"`, `<musicFolders>`, `<musicFolder id="-1" name="音乐库"/>`} {
		if !strings.Contains(text, needle) {
			t.Fatalf("xml response missing %q: %s", needle, text)
		}
	}
	// Default format (no f=json) is XML per the old implementation.
	defaultRes := e.do(http.MethodGet, "/rest/ping", map[string]string{"u": "admin", "p": e.pass}, nil)
	if !strings.Contains(defaultRes.header.Get("Content-Type"), "application/xml") {
		t.Fatalf("default format should be xml: %s", defaultRes.header.Get("Content-Type"))
	}
	failedXML := e.do(http.MethodGet, "/rest/ping", map[string]string{
		"u": "admin", "p": "wrong", "f": "xml",
	}, nil)
	if failedXML.code != http.StatusOK || !strings.Contains(string(failedXML.body), `status="failed"`) ||
		!strings.Contains(string(failedXML.body), `<error code="40"`) {
		t.Fatalf("failed xml unexpected: %d %s", failedXML.code, failedXML.body)
	}
}

func TestSubsonicFavoritesAndPlaylistCRUD(t *testing.T) {
	e := subsonicTestNewEnv(t)
	track1, _ := e.addTrack(e.adminID, "First Song", "Test Artist", "Test Album", "", "private", 1, "")
	track2, _ := e.addTrack(e.adminID, "Second Song", "Test Artist", "Test Album", "", "private", 2, "")

	subsonicTestOK(t, e.do(http.MethodGet, "/rest/star", e.auth(map[string]string{"id": "tr-" + track1}), nil))
	starred := subsonicTestOK(t, e.do(http.MethodGet, "/rest/getStarred2", e.auth(nil), nil))
	starred2 := starred["starred2"].(map[string]any)
	if len(subsonicTestList(t, starred2["song"])) != 1 {
		t.Fatalf("expected one starred song: %v", starred)
	}
	if len(subsonicTestList(t, starred2["album"])) != 1 || len(subsonicTestList(t, starred2["artist"])) != 1 {
		t.Fatalf("starred should derive album/artist: %v", starred)
	}
	legacyStarred := subsonicTestOK(t, e.do(http.MethodGet, "/rest/getStarred", e.auth(nil), nil))
	if len(subsonicTestList(t, legacyStarred["starred"].(map[string]any)["song"])) != 1 {
		t.Fatalf("unexpected legacy starred: %v", legacyStarred)
	}
	subsonicTestOK(t, e.do(http.MethodGet, "/rest/unstar", e.auth(map[string]string{"id": "tr-" + track1}), nil))
	empty := subsonicTestOK(t, e.do(http.MethodGet, "/rest/getStarred2", e.auth(nil), nil))
	if len(subsonicTestList(t, empty["starred2"].(map[string]any)["song"])) != 0 {
		t.Fatalf("expected no starred songs after unstar: %v", empty)
	}

	// star/unstar also accept albumId and multiple repeated ids.
	albumID := subsonicAlbumID("Test Artist", "Test Album")
	subsonicTestOK(t, e.do(http.MethodGet, "/rest/star", e.auth(map[string]string{"albumId": albumID}), nil))
	starredByAlbum := subsonicTestOK(t, e.do(http.MethodGet, "/rest/getStarred2", e.auth(nil), nil))
	if len(subsonicTestList(t, starredByAlbum["starred2"].(map[string]any)["song"])) != 2 {
		t.Fatalf("star album should star both songs: %v", starredByAlbum)
	}
	subsonicTestOK(t, e.do(http.MethodGet, "/rest/unstar", e.auth(map[string]string{"albumId": albumID}), nil))

	// Playlist CRUD.
	created := subsonicTestOK(t, e.do(http.MethodGet, "/rest/createPlaylist",
		e.auth(map[string]string{"name": "Subsonic List", "songId": "tr-" + track1}), nil))
	playlist := created["playlist"].(map[string]any)
	if playlist["name"] != "Subsonic List" || playlist["songCount"] != float64(1) {
		t.Fatalf("unexpected created playlist: %v", created)
	}
	playlistID := playlist["id"].(string)

	list := subsonicTestOK(t, e.do(http.MethodGet, "/rest/getPlaylists", e.auth(nil), nil))
	if len(subsonicTestList(t, list["playlists"].(map[string]any)["playlist"])) != 1 {
		t.Fatalf("unexpected playlist list: %v", list)
	}

	subsonicTestOK(t, e.do(http.MethodGet, "/rest/updatePlaylist", e.auth(map[string]string{
		"playlistId":  playlistID,
		"name":        "Renamed",
		"songIdToAdd": "tr-" + track2,
	}), nil))
	detail := subsonicTestOK(t, e.do(http.MethodGet, "/rest/getPlaylist", e.auth(map[string]string{"id": playlistID}), nil))
	detailPlaylist := detail["playlist"].(map[string]any)
	if detailPlaylist["name"] != "Renamed" || detailPlaylist["songCount"] != float64(2) {
		t.Fatalf("unexpected playlist detail after update: %v", detail)
	}
	entries := subsonicTestList(t, detailPlaylist["entry"])
	if len(entries) != 2 {
		t.Fatalf("unexpected playlist entries: %v", entries)
	}

	// updatePlaylist can also append via createPlaylist's playlistId parameter.
	updated := subsonicTestOK(t, e.do(http.MethodGet, "/rest/createPlaylist", e.auth(map[string]string{
		"playlistId": playlistID,
		"name":       "Renamed Again",
		"public":     "true",
		"songId":     "tr-" + track2,
	}), nil))
	if updated["playlist"].(map[string]any)["name"] != "Renamed Again" || updated["playlist"].(map[string]any)["public"] != true {
		t.Fatalf("unexpected createPlaylist update behavior: %v", updated)
	}

	// Remove by index.
	subsonicTestOK(t, e.do(http.MethodGet, "/rest/updatePlaylist", e.auth(map[string]string{
		"playlistId":        playlistID,
		"songIndexToRemove": "0",
	}), nil))
	afterRemove := subsonicTestOK(t, e.do(http.MethodGet, "/rest/getPlaylist", e.auth(map[string]string{"id": playlistID}), nil))
	if afterRemove["playlist"].(map[string]any)["songCount"] != float64(1) {
		t.Fatalf("expected one song after index removal: %v", afterRemove)
	}

	// Playlist cover resolution uses first track with cover; here none -> 404.
	noCover := e.do(http.MethodGet, "/rest/getCoverArt", e.auth(map[string]string{"id": playlistID}), nil)
	if noCover.code != http.StatusNotFound {
		t.Fatalf("playlist without cover should 404, got %d", noCover.code)
	}

	subsonicTestOK(t, e.do(http.MethodGet, "/rest/deletePlaylist", e.auth(map[string]string{"id": playlistID}), nil))
	afterDelete := subsonicTestOK(t, e.do(http.MethodGet, "/rest/getPlaylists", e.auth(nil), nil))
	if len(subsonicTestList(t, afterDelete["playlists"].(map[string]any)["playlist"])) != 0 {
		t.Fatalf("playlist should be gone: %v", afterDelete)
	}
	missing := subsonicTestOK(t, e.do(http.MethodGet, "/rest/getPlaylists", e.auth(nil), nil))
	_ = missing
}

func TestSubsonicCreatePlaylistQuotaCountsDeleted(t *testing.T) {
	e := subsonicTestNewEnv(t)
	if _, err := e.store.Update(func(c *config.FileConfig) error {
		c.Limits.Music.Playlists = 1
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	created := subsonicTestOK(t, e.do(http.MethodGet, "/rest/createPlaylist", e.auth(map[string]string{
		"name": "First List",
	}), nil))
	playlistID := created["playlist"].(map[string]any)["id"].(string)
	subsonicTestOK(t, e.do(http.MethodGet, "/rest/deletePlaylist", e.auth(map[string]string{"id": playlistID}), nil))

	failed := subsonicTestFailed(t, e.do(http.MethodGet, "/rest/createPlaylist", e.auth(map[string]string{
		"name": "Second List",
	}), nil), 0)
	errObj, _ := failed["error"].(map[string]any)
	if message, _ := errObj["message"].(string); !strings.Contains(message, "上限") {
		t.Fatalf("expected playlist quota error, got %v", failed)
	}
}

func TestSubsonicUpdatePlaylistRemoveUsesVisibleOrder(t *testing.T) {
	e := subsonicTestNewEnv(t)
	member := e.createUser("member_order", false)

	firstTrack, _ := e.addTrack(e.adminID, "Track One", "Order Artist", "Order Album", "", "private", 1, "")
	secondTrack, _ := e.addTrack(e.adminID, "Track Two", "Order Artist", "Order Album", "", "private", 1, "")
	lexSmall, lexLarge := firstTrack, secondTrack
	if lexSmall > lexLarge {
		lexSmall, lexLarge = lexLarge, lexSmall
	}
	// 让可见顺序按 created_at 排列为 lexLarge、lexSmall，与旧实现的 track_id 次级排序相反。
	if _, err := e.db.SQL.Exec("UPDATE music_track SET created_at = ? WHERE id = ?", int64(1000), lexLarge); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.SQL.Exec("UPDATE music_track SET created_at = ? WHERE id = ?", int64(2000), lexSmall); err != nil {
		t.Fatal(err)
	}
	hiddenTrack, _ := e.addTrack(member.ID, "Hidden Track", "Order Artist", "Order Album", "", "private", 1, "")

	created := subsonicTestOK(t, e.do(http.MethodGet, "/rest/createPlaylist", e.auth(map[string]string{
		"name": "Visible Order List",
	}), nil))
	playlistID := created["playlist"].(map[string]any)["id"].(string)
	rawPlaylistID, ok := subsonicParsePlaylistID(playlistID)
	if !ok {
		t.Fatalf("invalid playlist id: %s", playlistID)
	}
	for _, item := range []struct {
		trackID   string
		sortOrder int64
	}{
		{lexSmall, 1024},
		{lexLarge, 1024},
		{hiddenTrack, 2048},
	} {
		if _, err := e.db.SQL.Exec(
			"INSERT INTO music_playlist_item (playlist_id, track_id, sort_order) VALUES (?, ?, ?)",
			rawPlaylistID, item.trackID, item.sortOrder); err != nil {
			t.Fatal(err)
		}
	}

	detail := subsonicTestOK(t, e.do(http.MethodGet, "/rest/getPlaylist", e.auth(map[string]string{"id": playlistID}), nil))
	entries := subsonicTestList(t, detail["playlist"].(map[string]any)["entry"])
	if len(entries) != 2 {
		t.Fatalf("expected two visible entries: %v", entries)
	}
	if entries[0].(map[string]any)["id"] != "tr-"+lexLarge || entries[1].(map[string]any)["id"] != "tr-"+lexSmall {
		t.Fatalf("unexpected visible order: %v", entries)
	}

	// 越界索引不应删除不可见曲目。
	subsonicTestOK(t, e.do(http.MethodGet, "/rest/updatePlaylist", e.auth(map[string]string{
		"playlistId":        playlistID,
		"songIndexToRemove": "2",
	}), nil))
	var hiddenItems int
	if err := e.db.SQL.QueryRow(
		"SELECT COUNT(*) FROM music_playlist_item WHERE playlist_id = ? AND track_id = ?",
		rawPlaylistID, hiddenTrack).Scan(&hiddenItems); err != nil {
		t.Fatal(err)
	}
	if hiddenItems != 1 {
		t.Fatalf("out-of-range visible index removed hidden track")
	}

	// 索引 0 应删除当前可见顺序中的首曲 lexLarge，而不是旧排序下的 lexSmall。
	subsonicTestOK(t, e.do(http.MethodGet, "/rest/updatePlaylist", e.auth(map[string]string{
		"playlistId":        playlistID,
		"songIndexToRemove": "0",
	}), nil))
	after := subsonicTestOK(t, e.do(http.MethodGet, "/rest/getPlaylist", e.auth(map[string]string{"id": playlistID}), nil))
	afterEntries := subsonicTestList(t, after["playlist"].(map[string]any)["entry"])
	if len(afterEntries) != 1 || afterEntries[0].(map[string]any)["id"] != "tr-"+lexSmall {
		t.Fatalf("removed wrong track by visible index: %v", afterEntries)
	}
}

func TestSubsonicVisibilityAndOwnerRules(t *testing.T) {
	e := subsonicTestNewEnv(t)
	member := e.createUser("member1", false)
	e.rotateCredential("member1", "member-subsonic-pass", true)

	// Admin private track invisible to member; public track visible.
	privateID, _ := e.addTrack(e.adminID, "Admin Private", "Admin Artist", "Admin Album", "", "private", 1, "")
	publicID, _ := e.addTrack(e.adminID, "Admin Public", "Admin Artist", "Admin Album", "", "public", 1, "")
	memberTrack, _ := e.addTrack(member.ID, "Member Own", "Member Artist", "Member Album", "", "private", 1, "")
	_ = memberTrack

	memberAuth := map[string]string{"u": "member1", "p": "member-subsonic-pass", "f": "json"}
	memberUser := subsonicTestOK(t, e.do(http.MethodGet, "/rest/getUser", memberAuth, nil))["user"].(map[string]any)
	if memberUser["adminRole"] != false || memberUser["settingsRole"] != false {
		t.Fatalf("regular member should not have admin roles: %v", memberUser)
	}
	subsonicTestFailed(t, e.do(http.MethodGet, "/rest/getSong", memberAuthVal(memberAuth, "id", "tr-"+privateID), nil), 70)
	subsonicTestOK(t, e.do(http.MethodGet, "/rest/getSong", memberAuthVal(memberAuth, "id", "tr-"+publicID), nil))
	subsonicTestOK(t, e.do(http.MethodGet, "/rest/getSong", memberAuthVal(memberAuth, "id", "tr-"+memberTrack), nil))

	search := subsonicTestOK(t, e.do(http.MethodGet, "/rest/search3", memberAuthVal(memberAuth, "query", "Admin"), nil))
	songs := subsonicTestList(t, search["searchResult3"].(map[string]any)["song"])
	if len(songs) != 1 || songs[0].(map[string]any)["title"] != "Admin Public" {
		t.Fatalf("member search visibility wrong: %v", search)
	}

	// Member cannot see admin's private playlist, but can read public playlist.
	adminPlaylist := subsonicTestOK(t, e.do(http.MethodGet, "/rest/createPlaylist", e.auth(map[string]string{
		"name": "Admin Private List", "songId": "tr-" + adminTrackIDForTest(t, e, "Admin Private"),
	}), nil))
	privatePlaylistID := adminPlaylist["playlist"].(map[string]any)["id"].(string)
	subsonicTestFailed(t, e.do(http.MethodGet, "/rest/getPlaylist", memberAuthVal(memberAuth, "id", privatePlaylistID), nil), 70)

	// Member playlist operations require ownership.
	memberList := subsonicTestOK(t, e.do(http.MethodGet, "/rest/createPlaylist", memberAuthVal(memberAuth, "name", "Member List"), nil))
	memberPlaylistID := memberList["playlist"].(map[string]any)["id"].(string)
	subsonicTestFailed(t, e.do(http.MethodGet, "/rest/deletePlaylist", e.auth(map[string]string{"id": memberPlaylistID}), nil), 70)

	// Even superadmin must not view another user's private playlist.
	subsonicTestFailed(t, e.do(http.MethodGet, "/rest/getPlaylist", e.auth(map[string]string{"id": memberPlaylistID}), nil), 70)
}

func memberAuthVal(base map[string]string, key, value string) map[string]string {
	out := make(map[string]string, len(base)+1)
	for k, v := range base {
		out[k] = v
	}
	out[key] = value
	return out
}

func adminTrackIDForTest(t *testing.T, e *subsonicTestEnv, title string) string {
	t.Helper()
	var trackID string
	if err := e.db.SQL.QueryRow("SELECT id FROM music_track WHERE title = ?", title).Scan(&trackID); err != nil {
		t.Fatal(err)
	}
	return trackID
}

func TestSubsonicXMLNodeCoverAndJSONShape(t *testing.T) {
	e := subsonicTestNewEnv(t)
	// Verify JSON map fields used by clients decode to arrays/maps, not null.
	res := subsonicTestOK(t, e.do(http.MethodGet, "/rest/getPlaylists", e.auth(nil), nil))
	if _, ok := res["playlists"].(map[string]any)["playlist"].([]any); !ok {
		t.Fatalf("playlist array encoded incorrectly: %s", res)
	}
	raw, _ := json.Marshal(res)
	if bytes.Contains(raw, []byte("null")) {
		t.Fatalf("envelope should not contain null collections: %s", raw)
	}
}
