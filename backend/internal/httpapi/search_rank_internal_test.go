package httpapi

import (
	"reflect"
	"testing"
)

func TestSearchQueryTokens(t *testing.T) {
	cases := []struct {
		name  string
		query string
		want  []string
	}{
		{name: "空查询", query: "   ", want: nil},
		{name: "去除重复并小写", query: "  GitHub   github ACTIONS ", want: []string{"github", "actions"}},
		{name: "最多保留五个关键词", query: "a b c d e f g", want: []string{"a", "b", "c", "d", "e"}},
		{name: "中英文边界自动拆分", query: "GitHub笔记", want: []string{"github", "笔记"}},
		{name: "标点自动拆分", query: "索引-指南", want: []string{"索引", "指南"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := searchQueryTokens(tc.query); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("searchQueryTokens(%q) = %v, want %v", tc.query, got, tc.want)
			}
		})
	}
}

func TestSearchRelevanceScoreTable(t *testing.T) {
	cases := []struct {
		name  string
		text  string
		query string
		want  int
	}{
		{name: "完全匹配", text: "GitHub", query: "github", want: searchScoreExact},
		{name: "前缀匹配", text: "GitHub Actions", query: "github", want: searchScorePrefix},
		{name: "包含匹配", text: "我的 GitHub 笔记", query: "github", want: searchScoreContains},
		{name: "未命中", text: "GitLab", query: "github", want: 0},
		{name: "多关键词按命中累加", text: "GitHub Actions", query: "github actions", want: searchScorePrefix + searchScoreContains},
		{name: "中文包含", text: "我的索引笔记", query: "索引", want: searchScoreContains},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := searchTextScore(tc.text, searchQueryTokens(tc.query)); got != tc.want {
				t.Fatalf("searchTextScore(%q, %q) = %d, want %d", tc.text, tc.query, got, tc.want)
			}
		})
	}

	if !searchTextMatchesAll("GitHub Actions", searchQueryTokens("github actions")) {
		t.Fatal("多关键词应要求全部命中")
	}
	if searchTextMatchesAll("GitHub", searchQueryTokens("github actions")) {
		t.Fatal("缺少任一关键词时不应匹配")
	}
}

func TestSearchSnapshotRowsRelevance(t *testing.T) {
	snapshot := &fileSearchSnapshot{
		Rows: []fileSearchSnapshotRow{
			{Name: "notes.txt", Path: "/notes.txt", Kind: "file", Size: 1},
			{Name: "我的 report 笔记.txt", Path: "/我的 report 笔记.txt", Kind: "file", Size: 10},
			{Name: "report-2026.txt", Path: "/report-2026.txt", Kind: "file", Size: 20},
			{Name: "report.txt", Path: "/report.txt", Kind: "file", Size: 30},
			{Name: "report", Path: "/report", Kind: "dir"},
		},
	}
	cases := []struct {
		name    string
		needle  string
		sortKey string
		dir     string
		want    []string
	}{
		{
			name:    "完全匹配优先再前缀再包含",
			needle:  "report",
			sortKey: "relevance",
			dir:     "asc",
			want:    []string{"report", "report-2026.txt", "report.txt", "我的 report 笔记.txt"},
		},
		{
			name:    "多关键词与匹配",
			needle:  "report 2026",
			sortKey: "relevance",
			dir:     "asc",
			want:    []string{"report-2026.txt"},
		},
		{
			name:    "显式按大小倒序时覆盖相关度",
			needle:  "report",
			sortKey: "size",
			dir:     "desc",
			want:    []string{"report.txt", "report-2026.txt", "我的 report 笔记.txt", "report"},
		},
	}
	state := &serverState{}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rows, total := state.searchSnapshotRows(snapshot, tc.needle, tc.sortKey, tc.dir, false)
			if total != len(rows) {
				t.Fatalf("total=%d rows=%d", total, len(rows))
			}
			got := make([]string, 0, len(rows))
			for _, row := range rows {
				got = append(got, row.Name)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got=%v want=%v", got, tc.want)
			}
		})
	}
}
