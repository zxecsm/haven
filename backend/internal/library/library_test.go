package library

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zxecsm/haven/backend/internal/config"
	"github.com/zxecsm/haven/backend/internal/db"
	"github.com/zxecsm/haven/backend/internal/utils/id"
)

type libTestEnv struct {
	t     *testing.T
	paths config.Paths
	db    *db.DB
	svc   *Service
	user  *db.UserRow
}

func newLibTestEnv(t *testing.T) *libTestEnv {
	t.Helper()
	dir := t.TempDir()
	paths := config.NewPaths(dir)
	if err := paths.Ensure(); err != nil {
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
	user, err := database.Users.Create(context.Background(), db.CreateUserInput{
		ID:           id.New(),
		Username:     "libuser",
		DisplayName:  "Lib User",
		PasswordHash: "x",
		Role:         "member",
	})
	if err != nil {
		t.Fatal(err)
	}
	return &libTestEnv{
		t:     t,
		paths: paths,
		db:    database,
		svc:   &Service{DB: database, Paths: paths},
		user:  user,
	}
}

func libTestSetBlobAge(t *testing.T, env *libTestEnv, hash string, age time.Duration) {
	t.Helper()
	old := time.Now().Add(-age).UnixMilli()
	if _, err := env.db.SQL.Exec("UPDATE library_blob SET created_at = ? WHERE hash = ?", old, hash); err != nil {
		t.Fatal(err)
	}
}

func TestLibBLAKE3AndQuickHashVectors(t *testing.T) {
	vectors := map[int]string{
		0:    "af1349b9f5f9a1a6a0404dea36dcc9499bcb25c9adc112b7cc9a93cae41f3262",
		3:    "6437b3ac38465133ffb63b75273a8db548c558465d79db03fd359c6cd5bd9d85",
		64:   "472c51290d607f100d2036fdcedd7590bba245e9adeb21364a063b7bb4ca81c7",
		65:   "f345679d9055e53939e92c04ff4f6c9d824b849810d4b598f54baa23336cde99",
		1024: "5a1c9e5d85d9898297037e8e24f69bb0e604a84c91c3b3ef4784a374812900d9",
		1025: "c59d2e12583df14d951e757a42f1734d355c8c5b1db6b6a33ab2bfabeed40c7d",
		2048: "11654ac17d073b0905429320fee0a34776cb5f10a9767287c70b627fc4f45539",
		2049: "32e4e6d05329fdf8777c2c1f87926ca72210a03abeec282a3b7946783abbd5db",
	}
	inputs := map[int][]byte{
		0:    {},
		3:    []byte("abc"),
		64:   bytes.Repeat([]byte("a"), 64),
		65:   bytes.Repeat([]byte("a"), 65),
		1024: bytes.Repeat([]byte("a"), 1024),
		1025: bytes.Repeat([]byte("a"), 1025),
		2048: bytes.Repeat([]byte("a"), 2048),
		2049: bytes.Repeat([]byte("a"), 2049),
	}
	for size, want := range vectors {
		got := FullHashBuffer(inputs[size])
		if got != want {
			t.Errorf("FullHashBuffer(%d)=%s want %s", size, got, want)
		}
	}
	// 简单哈希采样（与旧 Node hash.ts 一致）
	quickCases := map[int]string{
		10:     "ba23060728e7a58cae3aae64474beaab66162153716ea7341b56b652ab1e3f16",
		200000: "83709515726acf250d0aae4bfc6715987a658bb2c8c25736f945cfb994641190",
	}
	dir := t.TempDir()
	for n, want := range quickCases {
		buf := make([]byte, n)
		for i := range buf {
			buf[i] = byte((i*31 + 7) & 255)
		}
		if got := QuickHashBuffer(buf); got != want {
			t.Errorf("QuickHashBuffer(%d)=%s want %s", n, got, want)
		}
		file := filepath.Join(dir, "quick-"+strings.Repeat("x", n%3)+string(rune('a'+n%26)))
		if err := os.WriteFile(file, buf, 0o600); err != nil {
			t.Fatal(err)
		}
		gotFile, err := QuickHashFile(file)
		if err != nil || gotFile != want {
			t.Errorf("QuickHashFile(%d)=%s err=%v want %s", n, gotFile, err, want)
		}
		fullFile, err := FullHashFile(file)
		if err != nil || fullFile != FullHashBuffer(buf) {
			t.Errorf("FullHashFile(%d)=%s err=%v", n, fullFile, err)
		}
	}
	if BlockCount(0) != 1 || BlockCount(ChallengeBlockBytes) != 1 || BlockCount(ChallengeBlockBytes+1) != 2 {
		t.Fatalf("unexpected block counts")
	}
}

func TestLibStoreDedupeRefsAndFiles(t *testing.T) {
	env := newLibTestEnv(t)
	ctx := context.Background()
	content := []byte("haven library store content")
	stored, err := env.svc.StoreBuffer(ctx, content, "text/plain; charset=utf-8")
	if err != nil {
		t.Fatal(err)
	}
	if stored.Hash != FullHashBuffer(content) || stored.QuickHash != QuickHashBuffer(content) || stored.Size != int64(len(content)) {
		t.Fatalf("stored=%+v", stored)
	}
	if stored.Mime != "text/plain" {
		t.Fatalf("clean mime=%q", stored.Mime)
	}
	blobPath := env.paths.BlobPath(stored.Hash)
	if data, err := os.ReadFile(blobPath); err != nil || !bytes.Equal(data, content) {
		t.Fatalf("blob file err=%v data=%q", err, data)
	}
	again, err := env.svc.StoreBuffer(ctx, content, "application/json")
	if err != nil || again.Hash != stored.Hash {
		t.Fatalf("dedupe again=%+v err=%v", again, err)
	}
	var count int
	if err := env.db.SQL.QueryRow("SELECT COUNT(*) FROM library_blob WHERE hash = ?", stored.Hash).Scan(&count); err != nil || count != 1 {
		t.Fatalf("blob count=%d err=%v", count, err)
	}
	if mime := env.svc.BlobMime(ctx, stored.Hash); mime != "text/plain" {
		t.Fatalf("first mime should win, got %q", mime)
	}
	if err := env.svc.UpdateBlobMime(ctx, stored.Hash, "application/json"); err != nil {
		t.Fatal(err)
	}
	if mime := env.svc.BlobMime(ctx, stored.Hash); mime != "application/json" {
		t.Fatalf("updated mime=%q", mime)
	}

	// 物理文件缺失时补回
	if err := os.Remove(blobPath); err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.StoreBuffer(ctx, content, "text/plain"); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(blobPath); err != nil || !bytes.Equal(data, content) {
		t.Fatalf("blob repair failed err=%v", err)
	}

	// 引用与预览引用
	if err := env.svc.SetRef(ctx, "image", "owner-1", env.user.ID, stored.Hash); err != nil {
		t.Fatal(err)
	}
	if got := env.svc.RefHash(ctx, "image", "owner-1"); got != stored.Hash {
		t.Fatalf("ref hash=%q", got)
	}
	if !env.svc.HasRefForUser(env.user.ID, stored.Hash, []string{"image"}) {
		t.Fatal("HasRefForUser should be true")
	}
	if env.svc.HasRefForUser(env.user.ID, stored.Hash, []string{"music"}) {
		t.Fatal("HasRefForUser should be false for other owner type")
	}
	if err := env.svc.RemoveRef(ctx, "image", "owner-1"); err != nil {
		t.Fatal(err)
	}
	if got := env.svc.RefHash(ctx, "image", "owner-1"); got != "" {
		t.Fatalf("ref should be removed, got %q", got)
	}
	if err := env.svc.SetRef(ctx, "image", "owner-2", env.user.ID, strings.Repeat("f", 64)); err == nil || !strings.Contains(err.Error(), "文件库内容不存在") {
		t.Fatalf("missing blob setRef err=%v", err)
	}

	if err := env.svc.ClaimBookmarkIconPreview(ctx, env.user.ID, stored.Hash); err != nil {
		t.Fatal(err)
	}
	if !env.svc.HasBookmarkIconPreview(ctx, env.user.ID, stored.Hash) {
		t.Fatal("icon preview should exist")
	}
	if err := env.svc.ReleaseBookmarkIconPreview(ctx, env.user.ID, stored.Hash); err != nil {
		t.Fatal(err)
	}
	if env.svc.HasBookmarkIconPreview(ctx, env.user.ID, stored.Hash) {
		t.Fatal("icon preview should be released")
	}

	// StoreFile / StoreTemp / PlaceTempWithHash
	dir := t.TempDir()
	sourceFile := filepath.Join(dir, "source.bin")
	sourceContent := []byte("store file source content")
	if err := os.WriteFile(sourceFile, sourceContent, 0o600); err != nil {
		t.Fatal(err)
	}
	fileStored, err := env.svc.StoreFile(ctx, sourceFile, "application/octet-stream")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(sourceFile); err != nil {
		t.Fatalf("StoreFile must keep source: %v", err)
	}
	if fileStored.Hash != FullHashBuffer(sourceContent) {
		t.Fatal("StoreFile hash mismatch")
	}
	tempFile := filepath.Join(dir, "temp.bin")
	tempContent := []byte("store temp content")
	if err := os.WriteFile(tempFile, tempContent, 0o600); err != nil {
		t.Fatal(err)
	}
	tempStored, err := env.svc.StoreTemp(ctx, tempFile, "text/plain")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(tempFile); !os.IsNotExist(err) {
		t.Fatalf("StoreTemp should remove temp file: %v", err)
	}
	if tempStored.Hash != FullHashBuffer(tempContent) {
		t.Fatal("StoreTemp hash mismatch")
	}
	temp2 := filepath.Join(dir, "temp2.bin")
	temp2Content := []byte("store temp with hash")
	if err := os.WriteFile(temp2, temp2Content, 0o600); err != nil {
		t.Fatal(err)
	}
	placed, err := env.svc.PlaceTempWithHash(ctx, temp2, "text/plain", FullHashBuffer(temp2Content), QuickHashBuffer(temp2Content))
	if err != nil {
		t.Fatal(err)
	}
	if placed.Hash != FullHashBuffer(temp2Content) {
		t.Fatal("PlaceTempWithHash hash mismatch")
	}
	// 临时文件由上传会话在全部步骤成功后清理，入库本身不删除源文件。
	if _, err := os.Stat(temp2); err != nil {
		t.Fatalf("PlaceTempWithHash should keep temp file: %v", err)
	}
	if _, err := os.Stat(env.paths.BlobPath(placed.Hash)); err != nil {
		t.Fatalf("PlaceTempWithHash blob missing: %v", err)
	}
	// 同一内容再次登记：命中已有 blob，直接复用。
	temp3 := filepath.Join(dir, "temp3.bin")
	if err := os.WriteFile(temp3, temp2Content, 0o600); err != nil {
		t.Fatal(err)
	}
	duplicate, err := env.svc.PlaceTempWithHash(ctx, temp3, "text/plain", FullHashBuffer(temp2Content), QuickHashBuffer(temp2Content))
	if err != nil || duplicate.Hash != placed.Hash {
		t.Fatalf("PlaceTempWithHash duplicate=%+v err=%v", duplicate, err)
	}
	if _, err := os.Stat(temp3); err != nil {
		t.Fatalf("PlaceTempWithHash duplicate should keep temp file: %v", err)
	}
	if _, err := env.svc.StoreBuffer(ctx, nil, "text/plain"); err == nil {
		t.Fatal("empty StoreBuffer should fail")
	}
}

func TestLibProbeChallengeAndInstantConsume(t *testing.T) {
	env := newLibTestEnv(t)
	ctx := context.Background()
	content := bytes.Repeat([]byte("haven library content "), 100)
	stored, err := env.svc.StoreBuffer(ctx, content, "application/octet-stream")
	if err != nil {
		t.Fatal(err)
	}
	probe, err := env.svc.Probe(ctx, env.user.ID, stored.Size, stored.QuickHash)
	if err != nil {
		t.Fatal(err)
	}
	if !probe.Match || probe.Challenge == nil {
		t.Fatalf("probe=%+v", probe)
	}
	if probe.Challenge.BlockSize != ChallengeBlockBytes || len(probe.Challenge.Indices) != 1 {
		t.Fatalf("challenge=%+v", probe.Challenge)
	}
	if _, err := env.svc.ConsumeChallenge(ctx, env.user.ID, probe.Challenge.ID, stored.Hash); err == nil {
		t.Fatal("consume before verify should fail")
	}
	responses := make([]ChallengeResponse, 0, len(probe.Challenge.Indices))
	for _, idx := range probe.Challenge.Indices {
		hash, err := BlockChallengeHash(env.paths.BlobPath(stored.Hash), idx, probe.Challenge.BlockSize, probe.Challenge.Nonce)
		if err != nil {
			t.Fatal(err)
		}
		responses = append(responses, ChallengeResponse{Index: idx, Hash: hash})
	}
	passed, err := env.svc.VerifyChallenge(ctx, env.user.ID, probe.Challenge.ID, responses)
	if err != nil || !passed {
		t.Fatalf("verify passed=%v err=%v", passed, err)
	}
	blob, err := env.svc.ConsumeChallenge(ctx, env.user.ID, probe.Challenge.ID, stored.Hash)
	if err != nil || blob == nil || blob.Hash != stored.Hash || blob.Size != stored.Size {
		t.Fatalf("consume blob=%+v err=%v", blob, err)
	}
	// 挑战已消费，不能再次使用
	if _, err := env.svc.ConsumeChallenge(ctx, env.user.ID, probe.Challenge.ID, stored.Hash); err == nil {
		t.Fatal("challenge should be consumed")
	}

	// 错误响应 -> passed=false
	probe2, err := env.svc.Probe(ctx, env.user.ID, stored.Size, stored.QuickHash)
	if err != nil || !probe2.Match {
		t.Fatalf("probe2=%+v err=%v", probe2, err)
	}
	badResponses := make([]ChallengeResponse, 0, len(probe2.Challenge.Indices))
	for _, idx := range probe2.Challenge.Indices {
		badResponses = append(badResponses, ChallengeResponse{Index: idx, Hash: strings.Repeat("0", 64)})
	}
	passed, err = env.svc.VerifyChallenge(ctx, env.user.ID, probe2.Challenge.ID, badResponses)
	if err != nil || passed {
		t.Fatalf("bad verify passed=%v err=%v", passed, err)
	}

	// 完整哈希不匹配 -> matched=false (nil,nil)
	probe3, err := env.svc.Probe(ctx, env.user.ID, stored.Size, stored.QuickHash)
	if err != nil {
		t.Fatal(err)
	}
	responses3 := make([]ChallengeResponse, 0, len(probe3.Challenge.Indices))
	for _, idx := range probe3.Challenge.Indices {
		hash, err := BlockChallengeHash(env.paths.BlobPath(stored.Hash), idx, probe3.Challenge.BlockSize, probe3.Challenge.Nonce)
		if err != nil {
			t.Fatal(err)
		}
		responses3 = append(responses3, ChallengeResponse{Index: idx, Hash: hash})
	}
	if passed, err := env.svc.VerifyChallenge(ctx, env.user.ID, probe3.Challenge.ID, responses3); err != nil || !passed {
		t.Fatalf("verify3 passed=%v err=%v", passed, err)
	}
	blob, err = env.svc.ConsumeChallenge(ctx, env.user.ID, probe3.Challenge.ID, strings.Repeat("f", 64))
	if err != nil || blob != nil {
		t.Fatalf("hash mismatch consume blob=%+v err=%v", blob, err)
	}

	// 物理文件缺失 / 校验错误
	if _, err := env.svc.Probe(ctx, env.user.ID, 0, stored.QuickHash); err == nil || !strings.Contains(err.Error(), "文件大小不正确") {
		t.Fatalf("size error=%v", err)
	}
	if _, err := env.svc.Probe(ctx, env.user.ID, stored.Size, "bad"); err == nil || !strings.Contains(err.Error(), "简单哈希格式不正确") {
		t.Fatalf("quick hash error=%v", err)
	}
	missStored, err := env.svc.StoreBuffer(ctx, []byte("missing-physical-file"), "text/plain")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(env.paths.BlobPath(missStored.Hash)); err != nil {
		t.Fatal(err)
	}
	missProbe, err := env.svc.Probe(ctx, env.user.ID, missStored.Size, missStored.QuickHash)
	if err != nil || missProbe.Match {
		t.Fatalf("missing physical probe=%+v err=%v", missProbe, err)
	}
}

func TestLibSweepQuarantineReclaimAndTrash(t *testing.T) {
	env := newLibTestEnv(t)
	ctx := context.Background()
	const oldAge = 20 * time.Minute

	referenced, err := env.svc.StoreBuffer(ctx, []byte("referenced-by-ref"), "text/plain")
	if err != nil {
		t.Fatal(err)
	}
	if err := env.svc.SetRef(ctx, "image", "img-1", env.user.ID, referenced.Hash); err != nil {
		t.Fatal(err)
	}
	libTestSetBlobAge(t, env, referenced.Hash, oldAge)

	businessOnly, err := env.svc.StoreBuffer(ctx, []byte("referenced-by-business-table"), "image/png")
	if err != nil {
		t.Fatal(err)
	}
	libTestSetBlobAge(t, env, businessOnly.Hash, oldAge)
	if _, err := env.db.SQL.Exec("UPDATE user SET avatar = ? WHERE id = ?", businessOnly.Hash, env.user.ID); err != nil {
		t.Fatal(err)
	}

	orphanBlob, err := env.svc.StoreBuffer(ctx, []byte("quarantine-me"), "text/plain")
	if err != nil {
		t.Fatal(err)
	}
	libTestSetBlobAge(t, env, orphanBlob.Hash, oldAge)

	engineBlob, err := env.svc.StoreBuffer(ctx, []byte("engine-icon-orphan-ref"), "text/plain")
	if err != nil {
		t.Fatal(err)
	}
	libTestSetBlobAge(t, env, engineBlob.Hash, oldAge)
	if _, err := env.db.SQL.Exec(
		`INSERT INTO library_ref (owner_type, owner_id, user_id, blob_hash, created_at)
		 VALUES ('search_engine_icon', 'missing-engine', ?, ?, ?)`,
		env.user.ID, engineBlob.Hash, time.Now().Add(-oldAge).UnixMilli()); err != nil {
		t.Fatal(err)
	}

	// 孤儿物理文件与过期空目录
	orphanFile := filepath.Join(env.paths.BlobsDir, "zz", "zz", "zz", "not-in-db-orphan")
	if err := os.MkdirAll(filepath.Dir(orphanFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(orphanFile, []byte("ghost"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-oldAge)
	if err := os.Chtimes(orphanFile, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	emptyDir := filepath.Join(env.paths.BlobsDir, "yy", "yy", "yy")
	if err := os.MkdirAll(emptyDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(emptyDir, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	stats, err := env.svc.ReclaimableStats()
	if err != nil {
		t.Fatal(err)
	}
	if stats.Blobs != 1 || stats.Bytes != orphanBlob.Size {
		t.Fatalf("reclaimable stats=%+v want blobs=1 bytes=%d", stats, orphanBlob.Size)
	}

	result, err := env.svc.SweepLibrary(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.RemovedRefs < 1 || result.RemovedBlobs < 2 || result.OrphanFiles < 1 || result.RemovedDirs < 1 {
		t.Fatalf("sweep result=%+v", result)
	}
	if result.TrashDir == "" || result.MovedBytes <= 0 {
		t.Fatalf("sweep result=%+v", result)
	}
	// 无引用 blob 进入隔离区而非直接删除
	if _, err := os.Stat(env.paths.BlobPath(orphanBlob.Hash)); !os.IsNotExist(err) {
		t.Fatalf("orphan blob should be moved: %v", err)
	}
	relOrphan := filepath.Join(orphanBlob.Hash[0:2], orphanBlob.Hash[2:4], orphanBlob.Hash[4:6], orphanBlob.Hash)
	if _, err := os.Stat(filepath.Join(result.TrashDir, relOrphan)); err != nil {
		t.Fatalf("orphan blob not in trash: %v", err)
	}
	if _, err := os.Stat(filepath.Join(result.TrashDir, "zz", "zz", "zz", "not-in-db-orphan")); err != nil {
		t.Fatalf("orphan file not in trash: %v", err)
	}
	if _, err := os.Stat(emptyDir); !os.IsNotExist(err) {
		t.Fatalf("empty dir should be removed: %v", err)
	}
	// 仍被引用的内容保留
	if _, err := os.Stat(env.paths.BlobPath(referenced.Hash)); err != nil {
		t.Fatalf("referenced blob should remain: %v", err)
	}
	if _, err := os.Stat(env.paths.BlobPath(businessOnly.Hash)); err != nil {
		t.Fatalf("business-table referenced blob should remain: %v", err)
	}
	var count int
	_ = env.db.SQL.QueryRow("SELECT COUNT(*) FROM library_blob WHERE hash = ?", referenced.Hash).Scan(&count)
	if count != 1 {
		t.Fatal("referenced blob row should remain")
	}
	_ = env.db.SQL.QueryRow("SELECT COUNT(*) FROM library_blob WHERE hash = ?", orphanBlob.Hash).Scan(&count)
	if count != 0 {
		t.Fatal("orphan blob row should be removed")
	}
	_ = env.db.SQL.QueryRow("SELECT COUNT(*) FROM library_ref WHERE owner_type = 'search_engine_icon'").Scan(&count)
	if count != 0 {
		t.Fatal("orphan engine ref should be removed")
	}

	// 清空临时目录
	childFile := filepath.Join(result.TrashDir, "extra.bin")
	if err := os.WriteFile(childFile, []byte("12345"), 0o600); err != nil {
		t.Fatal(err)
	}
	trashResult, err := env.svc.EmptyLibraryTrash(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if trashResult.RemovedDirs < 1 || trashResult.RemovedFiles < 1 || trashResult.FreedBytes < 5 {
		t.Fatalf("trash result=%+v", trashResult)
	}
	if _, err := os.Stat(env.paths.TrashLibraryDir); !os.IsNotExist(err) {
		t.Fatalf("trash root should be removed: %v", err)
	}
}

func TestLibThumbnailCleanup(t *testing.T) {
	env := newLibTestEnv(t)
	ctx := context.Background()
	write := func(rel, content string) string {
		t.Helper()
		path := filepath.Join(env.paths.ThumbnailsDir, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	imageHostThumb := write(filepath.Join("image-host", "a.webp"), "thumb")
	chatThumb := write(filepath.Join("chat", "b.webp"), "chat!")
	userThumb := write(filepath.Join("user1", "c.webp"), "user-thumb")
	avatarThumb := write(filepath.Join("avatars", "user2-123.png"), "avatar")
	otherAvatar := write(filepath.Join("avatars", "other-123.png"), "other")
	write(filepath.Join("user2", "d.webp"), "temp")

	result, err := env.svc.CleanupThumbnails(ctx, []ThumbnailScope{ThumbnailScopeImageHost, ThumbnailScopeFiles}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.RemovedFiles != 3 || result.FreedBytes != int64(len("thumb")+len("user-thumb")+len("temp")) {
		t.Fatalf("thumb cleanup result=%+v", result)
	}
	if len(result.Scopes) != 2 || result.Scopes[0].Scope != ThumbnailScopeImageHost || result.Scopes[1].Scope != ThumbnailScopeFiles {
		t.Fatalf("scopes=%+v", result.Scopes)
	}
	for _, removed := range []string{imageHostThumb, userThumb, filepath.Join(env.paths.ThumbnailsDir, "user2", "d.webp")} {
		if _, err := os.Stat(removed); !os.IsNotExist(err) {
			t.Fatalf("should be removed: %s", removed)
		}
	}
	if _, err := os.Stat(chatThumb); err != nil {
		t.Fatalf("chat thumb should remain: %v", err)
	}
	if _, err := os.Stat(avatarThumb); err != nil {
		t.Fatalf("avatar thumb should remain: %v", err)
	}

	env.svc.ClearUserAvatarThumbnails("user2")
	if _, err := os.Stat(avatarThumb); !os.IsNotExist(err) {
		t.Fatalf("user2 avatar thumb should be removed: %v", err)
	}
	if _, err := os.Stat(otherAvatar); err != nil {
		t.Fatalf("other avatar thumb should remain: %v", err)
	}
	env.svc.ClearUserFileThumbnails("user1")
	if _, err := os.Stat(filepath.Join(env.paths.ThumbnailsDir, "user1")); !os.IsNotExist(err) {
		t.Fatalf("user1 file thumbs should be removed: %v", err)
	}

	// 删除 blob 关联缩略图
	blobThumb := write(filepath.Join("chat", "deadbeef-320.webp"), "dead")
	env.svc.RemoveBlobThumbnails("deadbeef")
	if _, err := os.Stat(blobThumb); !os.IsNotExist(err) {
		t.Fatalf("blob thumbnail should be removed: %v", err)
	}
}
