package httpapi_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/zxecsm/haven/backend/internal/config"
)

func TestAPITokensLifecycleAndScopes(t *testing.T) {
	ts := newTestServer(t, testServerOptions{disableCaptcha: true})
	cookie, _ := ts.login("admin", testAdminPassword)

	list := ts.do(http.MethodGet, "/api/users/tokens", requestOptions{cookie: cookie})
	if list.code != http.StatusOK {
		t.Fatalf("list tokens status=%d body=%s", list.code, list.body)
	}
	var listBody struct {
		Items []map[string]any `json:"items"`
		Max   int              `json:"max"`
	}
	list.json(t, &listBody)
	if len(listBody.Items) != 0 || listBody.Max != 50 {
		t.Fatalf("unexpected initial list=%+v", listBody)
	}

	expiresAt := time.Now().Add(7 * 24 * time.Hour).UnixMilli()
	create := ts.do(http.MethodPost, "/api/users/tokens", requestOptions{
		cookie: cookie,
		body:   map[string]any{"name": "AI 助手", "expiresAt": expiresAt},
	})
	if create.code != http.StatusCreated {
		t.Fatalf("create token status=%d body=%s", create.code, create.body)
	}
	var created struct {
		Token string         `json:"token"`
		Item  map[string]any `json:"item"`
	}
	create.json(t, &created)
	if !strings.HasPrefix(created.Token, "hvn_") || len(created.Token) < 30 {
		t.Fatalf("unexpected token=%q", created.Token)
	}
	tokenID, _ := created.Item["id"].(string)
	if tokenID == "" {
		t.Fatalf("missing token id: %+v", created.Item)
	}
	authHeader := map[string]string{"Authorization": "Bearer " + created.Token}

	// 允许范围：查询与新增笔记 / 书签 / 待办，且写请求无需 Origin。
	notes := ts.do(http.MethodGet, "/api/notes", requestOptions{headers: authHeader})
	if notes.code != http.StatusOK {
		t.Fatalf("token list notes status=%d body=%s", notes.code, notes.body)
	}
	note := ts.do(http.MethodPost, "/api/notes", requestOptions{
		headers: authHeader,
		body:    map[string]any{"title": "Token 笔记", "content": "由访问 Token 创建"},
	})
	if note.code != http.StatusCreated {
		t.Fatalf("token create note status=%d body=%s", note.code, note.body)
	}
	var noteBody struct {
		ID string `json:"id"`
	}
	note.json(t, &noteBody)

	notebook := ts.do(http.MethodPost, "/api/notebooks", requestOptions{
		headers: authHeader,
		body:    map[string]any{"name": "Token 文件夹"},
	})
	if notebook.code != http.StatusCreated {
		t.Fatalf("token create notebook status=%d body=%s", notebook.code, notebook.body)
	}
	group := ts.do(http.MethodPost, "/api/bookmark-groups", requestOptions{
		headers: authHeader,
		body:    map[string]any{"name": "Token 分组"},
	})
	if group.code != http.StatusCreated {
		t.Fatalf("token create bookmark group status=%d body=%s", group.code, group.body)
	}
	bookmark := ts.do(http.MethodPost, "/api/bookmarks", requestOptions{
		headers: authHeader,
		body:    map[string]any{"url": "https://example.com", "title": "Example"},
	})
	if bookmark.code != http.StatusCreated {
		t.Fatalf("token create bookmark status=%d body=%s", bookmark.code, bookmark.body)
	}
	reminder := ts.do(http.MethodPost, "/api/reminders", requestOptions{
		headers: authHeader,
		body:    map[string]any{"title": "Token 待办"},
	})
	if reminder.code != http.StatusCreated {
		t.Fatalf("token create reminder status=%d body=%s", reminder.code, reminder.body)
	}

	// 禁止范围：修改、删除、管理接口。
	update := ts.do(http.MethodPatch, "/api/notes/"+noteBody.ID, requestOptions{
		headers: authHeader,
		body:    map[string]any{"title": "改标题"},
	})
	if update.code != http.StatusForbidden {
		t.Fatalf("token update note status=%d body=%s", update.code, update.body)
	}
	remove := ts.do(http.MethodDelete, "/api/notes/"+noteBody.ID, requestOptions{headers: authHeader})
	if remove.code != http.StatusForbidden {
		t.Fatalf("token delete note status=%d body=%s", remove.code, remove.body)
	}
	tokenManage := ts.do(http.MethodGet, "/api/users/tokens", requestOptions{headers: authHeader})
	if tokenManage.code != http.StatusForbidden {
		t.Fatalf("token manage tokens status=%d body=%s", tokenManage.code, tokenManage.body)
	}

	// 无效 Token 直接拒绝。
	invalid := ts.do(http.MethodGet, "/api/notes", requestOptions{
		headers: map[string]string{"Authorization": "Bearer hvn_invalid"},
	})
	if invalid.code != http.StatusUnauthorized {
		t.Fatalf("invalid token status=%d body=%s", invalid.code, invalid.body)
	}

	// 撤销后立即失效。
	revoke := ts.do(http.MethodDelete, "/api/users/tokens/"+tokenID, requestOptions{cookie: cookie})
	if revoke.code != http.StatusNoContent {
		t.Fatalf("revoke token status=%d body=%s", revoke.code, revoke.body)
	}
	afterRevoke := ts.do(http.MethodGet, "/api/notes", requestOptions{headers: authHeader})
	if afterRevoke.code != http.StatusUnauthorized {
		t.Fatalf("revoked token status=%d body=%s", afterRevoke.code, afterRevoke.body)
	}

	// 批量撤销与清空。
	var ids []string
	for i := 0; i < 3; i++ {
		res := ts.do(http.MethodPost, "/api/users/tokens", requestOptions{
			cookie: cookie,
			body:   map[string]any{"name": "批量"},
		})
		if res.code != http.StatusCreated {
			t.Fatalf("create batch token status=%d body=%s", res.code, res.body)
		}
		var item struct {
			Item struct {
				ID string `json:"id"`
			} `json:"item"`
		}
		res.json(t, &item)
		ids = append(ids, item.Item.ID)
	}
	batch := ts.do(http.MethodDelete, "/api/users/tokens/batch", requestOptions{
		cookie: cookie,
		body:   map[string]any{"ids": ids[:2]},
	})
	if batch.code != http.StatusOK {
		t.Fatalf("batch revoke status=%d body=%s", batch.code, batch.body)
	}
	var batchBody struct {
		Revoked int `json:"revoked"`
	}
	batch.json(t, &batchBody)
	if batchBody.Revoked != 2 {
		t.Fatalf("batch revoked=%d", batchBody.Revoked)
	}
	clear := ts.do(http.MethodDelete, "/api/users/tokens", requestOptions{cookie: cookie})
	if clear.code != http.StatusOK {
		t.Fatalf("clear tokens status=%d body=%s", clear.code, clear.body)
	}
}

func TestAPITokenLimitIsConfigurable(t *testing.T) {
	ts := newTestServer(t, testServerOptions{
		disableCaptcha: true,
		updateConfig: func(cfg *config.FileConfig) error {
			cfg.Sessions.TokenMaxPerUser = 2
			return nil
		},
	})
	cookie, _ := ts.login("admin", testAdminPassword)
	list := ts.do(http.MethodGet, "/api/users/tokens", requestOptions{cookie: cookie})
	var listBody struct {
		Max int `json:"max"`
	}
	list.json(t, &listBody)
	if listBody.Max != 2 {
		t.Fatalf("max=%d want 2", listBody.Max)
	}
	for i := 0; i < 2; i++ {
		res := ts.do(http.MethodPost, "/api/users/tokens", requestOptions{
			cookie: cookie,
			body:   map[string]any{"name": "limit"},
		})
		if res.code != http.StatusCreated {
			t.Fatalf("create %d status=%d body=%s", i, res.code, res.body)
		}
	}
	third := ts.do(http.MethodPost, "/api/users/tokens", requestOptions{
		cookie: cookie,
		body:   map[string]any{"name": "limit"},
	})
	if third.code != http.StatusConflict {
		t.Fatalf("third create status=%d body=%s", third.code, third.body)
	}
}
