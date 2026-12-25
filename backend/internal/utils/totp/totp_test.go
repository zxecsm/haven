package totp

import (
	"strings"
	"testing"
)

func TestTOTPGenerateVerifyAndReplay(t *testing.T) {
	ResetReplayCache()
	secret := GenerateSecret()
	if len(secret) != 32 {
		t.Fatalf("secret len=%d", len(secret))
	}
	now := int64(1_700_000_000_000)
	code := Code(secret, now, 30, 6)
	if len(code) != 6 {
		t.Fatalf("code=%q", code)
	}
	if !VerifyAt(secret, code, now, 1) {
		t.Fatal("current code should verify")
	}
	if VerifyAt(secret, " "+code+" ", now-30_000, 0) {
		t.Fatal("outside window should fail")
	}
	if !VerifyOnceAt("user1", secret, " "+code, "login", now, 1) {
		t.Fatal("once verify should pass")
	}
	if VerifyOnceAt("user1", secret, code, "login", now, 1) {
		t.Fatal("replay should fail")
	}
	// 不同 scope 可复用
	if !VerifyOnceAt("user1", secret, code, "2fa-enable", now, 1) {
		t.Fatal("different scope should pass")
	}
	// 不同 user 可复用
	if !VerifyOnceAt("user2", secret, code, "login", now, 1) {
		t.Fatal("different user should pass")
	}
	ResetReplayCache()
	if !VerifyOnceAt("user1", secret, code, "login", now, 1) {
		t.Fatal("after reset should pass")
	}
	url := AuthURL("Haven", "alice", secret)
	if !strings.HasPrefix(url, "otpauth://totp/Haven%3Aalice?secret="+secret+"&issuer=Haven&algorithm=SHA1&digits=6&period=30") {
		t.Fatalf("auth url=%q", url)
	}
}
