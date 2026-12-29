package recovery

import (
	"regexp"
	"testing"
)

func TestGenerateFormatAndUniqueness(t *testing.T) {
	codes, err := Generate(DefaultCodeCount)
	if err != nil {
		t.Fatal(err)
	}
	if len(codes) != DefaultCodeCount {
		t.Fatalf("len=%d want %d", len(codes), DefaultCodeCount)
	}
	pattern := regexp.MustCompile(`^[A-Z2-7]{4}(-[A-Z2-7]{4}){3}$`)
	seen := map[string]bool{}
	for _, c := range codes {
		if !pattern.MatchString(c) {
			t.Fatalf("bad code format: %q", c)
		}
		if seen[c] {
			t.Fatalf("duplicate code: %q", c)
		}
		seen[c] = true
		if !ValidFormat(c) {
			t.Fatalf("ValidFormat(%q)=false", c)
		}
	}
}

func TestNormalizeHashAndFormat(t *testing.T) {
	code := "abcd-efgh-jk23-4567"
	norm := Normalize(code)
	if norm != "ABCDEFGHJK234567" {
		t.Fatalf("normalize=%q", norm)
	}
	if Hash(code) != Hash(" ABCDEFGHJK234567 ") || Hash(code) != Hash("ABCDEFGHJK234567") {
		t.Fatal("hash should ignore separators, spaces and case")
	}
	if !ValidFormat("ABCD EFGH-JK23-4567") {
		t.Fatal("format with spaces should be valid")
	}
	if ValidFormat("short") || ValidFormat("ABCD-EFGH-JK23-4560") {
		t.Fatal("invalid formats accepted")
	}
	if !IsTOTP("123456") || IsTOTP("12345") || IsTOTP("12345a") || IsTOTP("ABCD-EFGH-JK23-4567") {
		t.Fatal("IsTOTP mismatch")
	}
}
