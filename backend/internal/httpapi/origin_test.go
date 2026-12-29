package httpapi

import (
	"net/http/httptest"
	"testing"
)

func TestParseOriginValue(t *testing.T) {
	cases := []struct {
		raw  string
		ok   bool
		want originParts
	}{
		{"http://example.com", true, originParts{"http", "example.com", "80"}},
		{"https://example.com", true, originParts{"https", "example.com", "443"}},
		{"https://Example.COM:443", true, originParts{"https", "example.com", "443"}},
		{"http://example.com:8080", true, originParts{"http", "example.com", "8080"}},
		{"https://example.com:8443", true, originParts{"https", "example.com", "8443"}},
		{"http://[::1]:8080", true, originParts{"http", "::1", "8080"}},
		{"https://example.com.", true, originParts{"https", "example.com", "443"}},
		{"null", false, originParts{}},
		{"", false, originParts{}},
		{"ws://example.com", false, originParts{}},
		{"https://example.com/path", false, originParts{}},
		{"https://example.com?x=1", false, originParts{}},
		{"https://example.com#frag", false, originParts{}},
		{"https://user@example.com", false, originParts{}},
		{"http://example.com, https://evil.example", false, originParts{}},
	}
	for _, tc := range cases {
		got, ok := parseOriginValue(tc.raw)
		if ok != tc.ok || (ok && got != tc.want) {
			t.Fatalf("parseOriginValue(%q) = %+v,%v want %+v,%v", tc.raw, got, ok, tc.want, tc.ok)
		}
	}
}

func TestOriginMatchesRequest(t *testing.T) {
	cases := []struct {
		origin string
		scheme string
		host   string
		want   bool
	}{
		{"http://example.com", "http", "example.com", true},
		{"http://example.com", "http", "example.com:80", true},
		{"http://example.com:80", "http", "EXAMPLE.COM", true},
		{"https://example.com", "https", "example.com:443", true},
		{"https://example.com", "http", "example.com", false},
		{"http://example.com", "https", "example.com", false},
		{"https://example.com", "https", "example.com:8443", false},
		{"http://example.com:8080", "http", "example.com:8080", true},
		{"http://[::1]:8080", "http", "[::1]:8080", true},
		{"http://[::1]", "http", "[::1]:80", true},
		{"https://[::1]:8080", "http", "[::1]:8080", false},
		{"http://example.com", "ws", "example.com", false},
		{"null", "http", "example.com", false},
	}
	for _, tc := range cases {
		req := httptest.NewRequest("GET", "http://"+tc.host+"/", nil)
		req.Host = tc.host
		if got := originMatchesRequest(tc.origin, req, tc.scheme); got != tc.want {
			t.Fatalf("originMatchesRequest(%q, %q, %q) = %v want %v", tc.origin, tc.scheme, tc.host, got, tc.want)
		}
	}
}
