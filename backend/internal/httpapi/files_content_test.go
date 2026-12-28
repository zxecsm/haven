package httpapi

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zxecsm/haven/backend/internal/config"
	"github.com/zxecsm/haven/backend/internal/utils/id"
)

const testFileContentMB = int64(1024 * 1024)

func TestFileDraftStoredOutsideDatabaseAndFollowsTextLimit(t *testing.T) {
	e := filesTestNewEnv(t)
	e.createFile(e.adminCookie, "/", "draft-big.txt", "v1")

	// 默认 10MB 上限下，3MB 草稿应可正常保存（旧实现固定在 2MB）。
	big := strings.Repeat("a", int(3*testFileContentMB))
	if res := e.jsonReq(http.MethodPut, "/api/files/draft", e.adminCookie, map[string]any{
		"path": "/draft-big.txt", "content": big,
	}); res.code != http.StatusOK {
		t.Fatalf("save 3MB draft failed: %d %s", res.code, res.body)
	}

	draft := e.jsonReq(http.MethodGet, filesTestQuery("/api/files/draft", map[string]string{"path": "/draft-big.txt"}), e.adminCookie, nil).decode(t)
	if draft["content"] != big {
		t.Fatalf("draft content mismatch: size=%v", len(draft["content"].(string)))
	}

	var contentColumns int
	if err := e.db.SQL.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('file_draft') WHERE name = 'content'`).Scan(&contentColumns); err != nil {
		t.Fatal(err)
	}
	if contentColumns != 0 {
		t.Fatal("file_draft.content should be dropped")
	}
	var hash string
	var size int64
	if err := e.db.SQL.QueryRow(`SELECT hash, size FROM file_draft WHERE user_id = ? AND path = ?`, e.adminID, "/draft-big.txt").Scan(&hash, &size); err != nil {
		t.Fatal(err)
	}
	if size != 3*testFileContentMB {
		t.Fatalf("draft metadata size = %d", size)
	}
	target := filepath.Join(e.paths.FileDraftsDir, fileDraftContentKey(e.adminID, "/draft-big.txt"))
	info, err := os.Stat(target)
	if err != nil || info.Size() != 3*testFileContentMB {
		t.Fatalf("draft content file missing or wrong size: %v %v", info, err)
	}

	// 调小在线编辑上限后，草稿上限同步跟随。
	if _, err := e.store.Update(func(c *config.FileConfig) error {
		c.Limits.Files.TextFileMb = 1
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if res := e.jsonReq(http.MethodPut, "/api/files/draft", e.adminCookie, map[string]any{
		"path": "/draft-big.txt", "content": big + "x",
	}); res.code != http.StatusBadRequest {
		t.Fatalf("over-limit draft should be 400: %d %s", res.code, res.body)
	}
}

func TestFileRevisionRetentionAndUserQuota(t *testing.T) {
	e := filesTestNewEnv(t)
	ctx := context.Background()
	hash := strings.Repeat("a", 64)

	// 单文件：20 个版本上限，且总大小不超过 100MB。12 个 10MB 版本只保留最新 10 个。
	for i := 0; i < 12; i++ {
		stored, err := fileRevisionInsert(ctx, e.state, fileRevisionRow{
			ID: id.New(), UserID: e.adminID, Path: "/a.txt", Name: "a.txt",
			Hash: hash, Size: 10 * testFileContentMB, CreatedAt: int64(i + 1),
		})
		if err != nil || !stored {
			t.Fatalf("insert revision %d: stored=%v err=%v", i, stored, err)
		}
	}
	var count int
	var total int64
	if err := e.db.SQL.QueryRow(`SELECT COUNT(*), COALESCE(SUM(size), 0) FROM file_revision WHERE user_id = ? AND path = ?`,
		e.adminID, "/a.txt").Scan(&count, &total); err != nil {
		t.Fatal(err)
	}
	if count != 10 || total != fileRevisionMaxBytesPerFile {
		t.Fatalf("per-file retention count=%d total=%d", count, total)
	}

	// 单用户：多文件累计超过 500MB 时从最旧版本开始淘汰。
	ts := int64(100)
	for p := 0; p < 10; p++ {
		for j := 0; j < 2; j++ {
			ts++
			stored, err := fileRevisionInsert(ctx, e.state, fileRevisionRow{
				ID: id.New(), UserID: e.adminID, Path: "/p" + string(rune('a'+p)) + ".txt", Name: "p.txt",
				Hash: hash, Size: 50 * testFileContentMB, CreatedAt: ts,
			})
			if err != nil || !stored {
				t.Fatalf("insert revision: stored=%v err=%v", stored, err)
			}
		}
	}
	if err := e.db.SQL.QueryRow(`SELECT COALESCE(SUM(size), 0) FROM file_revision WHERE user_id = ?`, e.adminID).Scan(&total); err != nil {
		t.Fatal(err)
	}
	if total > fileRevisionMaxBytesPerUser {
		t.Fatalf("user revisions exceed quota: %d", total)
	}

	// 保存草稿时如果总占用超限，先淘汰旧历史版本，再写入草稿。
	e.createFile(e.adminCookie, "/", "quota.txt", "q")
	if res := e.jsonReq(http.MethodPut, "/api/files/draft", e.adminCookie, map[string]any{
		"path": "/quota.txt", "content": strings.Repeat("b", int(testFileContentMB)),
	}); res.code != http.StatusOK {
		t.Fatalf("save draft with quota pruning failed: %d %s", res.code, res.body)
	}
	var draftTotal int64
	if err := e.db.SQL.QueryRow(`SELECT
		COALESCE((SELECT SUM(size) FROM file_draft WHERE user_id = ?), 0) +
		COALESCE((SELECT SUM(size) FROM file_revision WHERE user_id = ?), 0)`, e.adminID, e.adminID).Scan(&draftTotal); err != nil {
		t.Fatal(err)
	}
	if draftTotal > fileRevisionMaxBytesPerUser {
		t.Fatalf("draft + revisions exceed quota: %d", draftTotal)
	}

	// 其他草稿占满配额时拒绝新草稿，而不是删掉别人的草稿。
	if err := fileDraftUpsert(ctx, e.state, fileDraftRow{
		UserID: e.adminID, Path: "/other.txt", Hash: hash, Size: fileRevisionMaxBytesPerUser, UpdatedAt: time.Now().UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}
	e.createFile(e.adminCookie, "/", "reject.txt", "r")
	if res := e.jsonReq(http.MethodPut, "/api/files/draft", e.adminCookie, map[string]any{
		"path": "/reject.txt", "content": "new draft",
	}); res.code != http.StatusBadRequest {
		t.Fatalf("quota-exhausted draft should be 400: %d %s", res.code, res.body)
	}
}

func TestFileContentCleanupOrphans(t *testing.T) {
	e := filesTestNewEnv(t)
	ctx := context.Background()
	e.createFile(e.adminCookie, "/", "history.txt", "v1")
	if res := e.jsonReq(http.MethodPut, "/api/files/text", e.adminCookie, map[string]any{
		"path": "/history.txt", "content": "v2",
	}); res.code != http.StatusOK {
		t.Fatalf("write text failed: %d %s", res.code, res.body)
	}
	var hash string
	if err := e.db.SQL.QueryRow(`SELECT hash FROM file_revision WHERE user_id = ? AND path = ?`, e.adminID, "/history.txt").Scan(&hash); err != nil {
		t.Fatal(err)
	}
	blob, err := e.state.fileRevisionContentPath(hash)
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(blob); err != nil || info.IsDir() {
		t.Fatalf("revision blob missing: %v", err)
	}

	// 有引用且未过宽限期时保留。
	cleaned, err := e.state.fileContentCleanupOrphans(ctx, time.Hour, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cleaned.Files() != 0 {
		t.Fatalf("cleanup removed referenced blobs: %d", cleaned.Files())
	}
	if _, err := os.Stat(blob); err != nil {
		t.Fatalf("referenced blob should stay: %v", err)
	}

	if res := e.jsonReq(http.MethodDelete, filesTestQuery("/api/files/revisions", map[string]string{"path": "/history.txt"}), e.adminCookie, nil); res.code != http.StatusOK {
		t.Fatalf("clear revisions failed: %d %s", res.code, res.body)
	}
	cleaned, err = e.state.fileContentCleanupOrphans(ctx, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cleaned.RevisionFiles != 1 || cleaned.Bytes == 0 {
		t.Fatalf("cleanup stats unexpected: %+v", cleaned)
	}
	if _, err := os.Stat(blob); !os.IsNotExist(err) {
		t.Fatalf("unreferenced blob should be removed: %v", err)
	}
}

func TestFileDraftContentRemovedOnWriteAndOrphanCleanup(t *testing.T) {
	e := filesTestNewEnv(t)
	e.createFile(e.adminCookie, "/", "draft-clean.txt", "v1")
	draftPath := filepath.Join(e.paths.FileDraftsDir, fileDraftContentKey(e.adminID, "/draft-clean.txt"))

	if res := e.jsonReq(http.MethodPut, "/api/files/draft", e.adminCookie, map[string]any{
		"path": "/draft-clean.txt", "content": "draft",
	}); res.code != http.StatusOK {
		t.Fatalf("save draft failed: %d %s", res.code, res.body)
	}
	if _, err := os.Stat(draftPath); err != nil {
		t.Fatalf("draft content missing: %v", err)
	}

	// 在线保存文件会同时清掉草稿元数据与草稿正文。
	if res := e.jsonReq(http.MethodPut, "/api/files/text", e.adminCookie, map[string]any{
		"path": "/draft-clean.txt", "content": "saved",
	}); res.code != http.StatusOK {
		t.Fatalf("write text failed: %d %s", res.code, res.body)
	}
	var count int
	if err := e.db.SQL.QueryRow(`SELECT COUNT(*) FROM file_draft WHERE user_id = ? AND path = ?`,
		e.adminID, "/draft-clean.txt").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("draft metadata should be removed after write, count=%d", count)
	}
	if _, err := os.Stat(draftPath); !os.IsNotExist(err) {
		t.Fatalf("draft content should be removed after write: %v", err)
	}

	// 文件被删除后的孤儿清理也要同步清掉草稿正文。
	if res := e.jsonReq(http.MethodPut, "/api/files/draft", e.adminCookie, map[string]any{
		"path": "/draft-clean.txt", "content": "orphan",
	}); res.code != http.StatusOK {
		t.Fatalf("save orphan draft failed: %d %s", res.code, res.body)
	}
	if _, err := os.Stat(draftPath); err != nil {
		t.Fatalf("orphan draft content missing: %v", err)
	}
	if err := os.Remove(filepath.Join(e.dir, "draft-clean.txt")); err != nil {
		t.Fatal(err)
	}
	if res := e.jsonReq(http.MethodPost, "/api/files/revisions/cleanup", e.adminCookie, nil); res.code != http.StatusOK {
		t.Fatalf("cleanup orphan revisions failed: %d %s", res.code, res.body)
	}
	if err := e.db.SQL.QueryRow(`SELECT COUNT(*) FROM file_draft WHERE user_id = ? AND path = ?`,
		e.adminID, "/draft-clean.txt").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("orphan draft metadata should be removed, count=%d", count)
	}
	if _, err := os.Stat(draftPath); !os.IsNotExist(err) {
		t.Fatalf("orphan draft content should be removed: %v", err)
	}
}

func TestManualLibraryCleanupRemovesOrphanFileContentImmediately(t *testing.T) {
	e := filesTestNewEnv(t)
	e.state.registerLibraryRoutes(e.engine.Group("/api"))

	// 历史版本：清空元数据后正文成为孤儿，且刚刚写入、不满足自动清理的宽限期。
	e.createFile(e.adminCookie, "/", "manual-history.txt", "v1")
	if res := e.jsonReq(http.MethodPut, "/api/files/text", e.adminCookie, map[string]any{
		"path": "/manual-history.txt", "content": "v2",
	}); res.code != http.StatusOK {
		t.Fatalf("write text failed: %d %s", res.code, res.body)
	}
	var hash string
	if err := e.db.SQL.QueryRow(`SELECT hash FROM file_revision WHERE user_id = ? AND path = ?`, e.adminID, "/manual-history.txt").Scan(&hash); err != nil {
		t.Fatal(err)
	}
	blob, err := e.state.fileRevisionContentPath(hash)
	if err != nil {
		t.Fatal(err)
	}
	if res := e.jsonReq(http.MethodDelete, filesTestQuery("/api/files/revisions", map[string]string{"path": "/manual-history.txt"}), e.adminCookie, nil); res.code != http.StatusOK {
		t.Fatalf("clear revisions failed: %d %s", res.code, res.body)
	}

	// 草稿：只删除元数据模拟孤儿正文。
	e.createFile(e.adminCookie, "/", "manual-draft.txt", "d")
	if res := e.jsonReq(http.MethodPut, "/api/files/draft", e.adminCookie, map[string]any{
		"path": "/manual-draft.txt", "content": "unsaved",
	}); res.code != http.StatusOK {
		t.Fatalf("save draft failed: %d %s", res.code, res.body)
	}
	draftPath := filepath.Join(e.paths.FileDraftsDir, fileDraftContentKey(e.adminID, "/manual-draft.txt"))
	if _, err := e.db.SQL.Exec(`DELETE FROM file_draft WHERE user_id = ? AND path = ?`, e.adminID, "/manual-draft.txt"); err != nil {
		t.Fatal(err)
	}

	start := e.jsonReq(http.MethodPost, "/api/library/cleanup", e.adminCookie, nil)
	if start.code != http.StatusAccepted {
		t.Fatalf("start manual cleanup failed: %d %s", start.code, start.body)
	}
	taskID := start.decode(t)["task"].(map[string]any)["id"].(string)
	done := e.waitTask(e.adminCookie, taskID)
	if done["status"] != "done" {
		t.Fatalf("manual cleanup failed: %+v", done)
	}
	result := done["result"].(map[string]any)
	if int(result["removedRevisionFiles"].(float64)) != 1 ||
		int(result["removedDraftFiles"].(float64)) != 1 ||
		int(result["freedContentBytes"].(float64)) == 0 {
		t.Fatalf("manual cleanup result unexpected: %+v", result)
	}
	for _, path := range []string{blob, draftPath} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("orphan content should be removed immediately: %s (%v)", path, err)
		}
	}
}
