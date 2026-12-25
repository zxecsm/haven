package redact

import (
	"strings"
	"testing"
)

func TestURLRedactsTokens(t *testing.T) {
	cases := []struct {
		in       string
		contains string
		absent   string
	}{
		{"/s/secretToken123?x=1", "/s/[redacted]", "secretToken123"},
		{"/api/public/shares/abcDEF/stream/1?token=xyz", "/api/public/shares/[redacted]/stream/1", "xyz"},
		{"/api/s/recvToken99", "/api/s/[redacted]", "recvToken99"},
		{"/api/chat/file/file123?key=abc", "/api/chat/file/[redacted]", "file123"},
		{"/api/notes?password=hunter2&limit=20", "password=%5Bredacted%5D", "hunter2"},
		{"/api/notes?limit=20", "/api/notes?limit=20", ""},
	}
	for _, tc := range cases {
		got := URL(tc.in)
		if !strings.Contains(got, tc.contains) {
			t.Errorf("URL(%q) = %q, want contains %q", tc.in, got, tc.contains)
		}
		if tc.absent != "" && strings.Contains(got, tc.absent) {
			t.Errorf("URL(%q) = %q, leaked %q", tc.in, got, tc.absent)
		}
	}
}

func TestRecordRedactsSensitiveKeys(t *testing.T) {
	out := Record(map[string]any{"token": "abc", "limit": 10, "code": "123"})
	if out["token"] != "redacted" || out["code"] != "redacted" {
		t.Fatalf("not redacted: %+v", out)
	}
	if out["limit"] != 10 {
		t.Fatalf("non-sensitive value changed: %+v", out)
	}
}
