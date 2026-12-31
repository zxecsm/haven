package httpapi_test

import (
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"testing"

	"github.com/zxecsm/haven/backend/internal/utils/id"
)

func newSearchRankServer(t *testing.T) (*testServer, string, string) {
	t.Helper()
	ts := newTestServer(t, testServerOptions{disableCaptcha: true})
	cookie, _ := ts.login("admin", testAdminPassword)
	var adminID string
	if err := ts.db.SQL.QueryRow("SELECT id FROM user WHERE username = ?", "admin").Scan(&adminID); err != nil {
		t.Fatalf("query admin id: %v", err)
	}
	return ts, cookie, adminID
}

func TestBookmarkSearchRelevanceOrder(t *testing.T) {
	ts, cookie, _ := newSearchRankServer(t)
	bookmarks := []struct {
		title       string
		description string
		tags        []string
	}{
		{title: "其他", description: "包含 github 的描述"},
		{title: "我的 GitHub 笔记"},
		{title: "GitHub Actions"},
		{title: "GitHub"},
	}
	for index, item := range bookmarks {
		body := map[string]any{
			"url":         fmt.Sprintf("https://bookmark-%d.example.com", index),
			"title":       item.title,
			"description": item.description,
		}
		if len(item.tags) > 0 {
			body["tags"] = item.tags
		}
		res := ts.do(http.MethodPost, "/api/bookmarks", requestOptions{cookie: cookie, body: body})
		if res.code != http.StatusCreated {
			t.Fatalf("create bookmark %d status=%d body=%s", index, res.code, res.body)
		}
	}

	type bookmarkItem struct {
		Title string `json:"title"`
	}
	cases := []struct {
		name  string
		query string
		want  []string
	}{
		{
			name:  "完全匹配优先于前缀优先于包含优先于描述",
			query: "github",
			want:  []string{"GitHub", "GitHub Actions", "我的 GitHub 笔记", "其他"},
		},
		{
			name:  "多关键词要求全部命中",
			query: "github actions",
			want:  []string{"GitHub Actions"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := ts.do(http.MethodGet, "/api/bookmarks/search?q="+url.QueryEscape(tc.query), requestOptions{cookie: cookie})
			if res.code != http.StatusOK {
				t.Fatalf("search status=%d body=%s", res.code, res.body)
			}
			var items []bookmarkItem
			res.json(t, &items)
			got := make([]string, 0, len(items))
			for _, item := range items {
				got = append(got, item.Title)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("query=%q got=%v want=%v", tc.query, got, tc.want)
			}
		})
	}
}

func TestMusicSearchRelevanceOrderAndPagination(t *testing.T) {
	ts, cookie, adminID := newSearchRankServer(t)
	base := int64(1_700_000_000_000)
	tracks := []struct {
		title     string
		artist    string
		createdAt int64
	}{
		{title: "Moonlight Sonata", artist: "Composer", createdAt: base + 1},
		{title: "Moonlight", artist: "Composer", createdAt: base},
		{title: "A Moonlight Night", artist: "Composer", createdAt: base + 2},
		{title: "Other Song", artist: "Moonlight Band", createdAt: base + 3},
	}
	for _, track := range tracks {
		titleSort := lowerASCII(track.title)
		artistSort := lowerASCII(track.artist)
		if _, err := ts.db.SQL.Exec(
			`INSERT INTO music_track
				(id, user_id, title, artist, album, duration, path, cover, video_path, video_size, lyrics, visibility, size, title_sort, artist_sort, album_sort, created_at, updated_at)
				VALUES (?, ?, ?, ?, '', 100, 'demo-hash', '', '', 0, '', 'public', 1024, ?, ?, '', ?, ?)`,
			id.New(), adminID, track.title, track.artist, titleSort, artistSort, track.createdAt, track.createdAt,
		); err != nil {
			t.Fatalf("insert track: %v", err)
		}
	}

	type musicPage struct {
		Items []struct {
			Title string `json:"title"`
		} `json:"items"`
		Total      int     `json:"total"`
		Page       int     `json:"page"`
		NextCursor *string `json:"nextCursor"`
	}
	fetch := func(query string) musicPage {
		res := ts.do(http.MethodGet, "/api/music/tracks?q=moonlight&"+query, requestOptions{cookie: cookie})
		if res.code != http.StatusOK {
			t.Fatalf("music search status=%d body=%s", res.code, res.body)
		}
		var page musicPage
		res.json(t, &page)
		return page
	}
	titles := func(page musicPage) []string {
		out := make([]string, 0, len(page.Items))
		for _, item := range page.Items {
			out = append(out, item.Title)
		}
		return out
	}

	t.Run("默认按相关度排序", func(t *testing.T) {
		page := fetch("sort=recent&pageSize=10")
		want := []string{"Moonlight", "Moonlight Sonata", "A Moonlight Night", "Other Song"}
		if got := titles(page); !reflect.DeepEqual(got, want) {
			t.Fatalf("got=%v want=%v", got, want)
		}
		if page.Total != 4 {
			t.Fatalf("total=%d want 4", page.Total)
		}
	})

	t.Run("显式选择排序时覆盖相关度", func(t *testing.T) {
		page := fetch("sort=title&pageSize=10")
		want := []string{"A Moonlight Night", "Moonlight", "Moonlight Sonata", "Other Song"}
		if got := titles(page); !reflect.DeepEqual(got, want) {
			t.Fatalf("got=%v want=%v", got, want)
		}
	})

	t.Run("未传游标时按 page 偏移", func(t *testing.T) {
		page := fetch("sort=recent&pageSize=2&page=2")
		if got := titles(page); !reflect.DeepEqual(got, []string{"A Moonlight Night", "Other Song"}) {
			t.Fatalf("second page=%v", got)
		}
		if page.Page != 2 {
			t.Fatalf("page=%d want 2", page.Page)
		}
	})

	t.Run("相关度分页拼接结果稳定", func(t *testing.T) {
		first := fetch("sort=recent&pageSize=2")
		if got := titles(first); !reflect.DeepEqual(got, []string{"Moonlight", "Moonlight Sonata"}) {
			t.Fatalf("first page=%v", got)
		}
		if first.NextCursor == nil {
			t.Fatal("expected nextCursor on first page")
		}
		second := fetch("sort=recent&pageSize=2&cursor=" + url.QueryEscape(*first.NextCursor))
		if got := titles(second); !reflect.DeepEqual(got, []string{"A Moonlight Night", "Other Song"}) {
			t.Fatalf("second page=%v", got)
		}
		if second.NextCursor != nil {
			t.Fatal("expected no nextCursor on last page")
		}
	})
}

func TestNoteShortQueryRelevanceOrder(t *testing.T) {
	ts, cookie, _ := newSearchRankServer(t)
	notes := []struct {
		title   string
		content string
	}{
		{title: "其他", content: "这里有索引两个字"},
		{title: "我的索引笔记", content: "正文"},
		{title: "索引指南", content: "正文"},
		{title: "索引", content: "正文"},
	}
	for index, item := range notes {
		res := ts.do(http.MethodPost, "/api/notes", requestOptions{
			cookie: cookie,
			body:   map[string]any{"title": item.title, "content": item.content},
		})
		if res.code != http.StatusCreated && res.code != http.StatusOK {
			t.Fatalf("create note %d status=%d body=%s", index, res.code, res.body)
		}
	}
	res := ts.do(http.MethodGet, "/api/notes?q="+url.QueryEscape("索引"), requestOptions{cookie: cookie})
	if res.code != http.StatusOK {
		t.Fatalf("note search status=%d body=%s", res.code, res.body)
	}
	var page struct {
		Items []struct {
			Title string `json:"title"`
		} `json:"items"`
	}
	res.json(t, &page)
	got := make([]string, 0, len(page.Items))
	for _, item := range page.Items {
		got = append(got, item.Title)
	}
	want := []string{"索引", "索引指南", "我的索引笔记", "其他"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got=%v want=%v", got, want)
	}
}

func lowerASCII(value string) string {
	out := []rune(value)
	for i, r := range out {
		if r >= 'A' && r <= 'Z' {
			out[i] = r + 'a' - 'A'
		}
	}
	return string(out)
}
