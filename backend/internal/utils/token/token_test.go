package token

import "testing"

func TestTokenHelpers(t *testing.T) {
	if got := HashToken("abc"); got != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatalf("hash=%s", got)
	}
	tok := NewSessionToken()
	if len(tok) != 43 {
		t.Fatalf("session token len=%d (%q)", len(tok), tok)
	}
	rid := NewRequestID()
	if len(rid) != 22 {
		t.Fatalf("request id len=%d (%q)", len(rid), rid)
	}
	for i := 0; i < 50; i++ {
		n := RandomInt(10, 100)
		if n < 10 || n >= 100 {
			t.Fatalf("random int out of range: %d", n)
		}
	}
}
