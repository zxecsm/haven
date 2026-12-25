package secret

import "testing"

func TestEncryptDecryptRoundTrip(t *testing.T) {
	keys := map[string]string{"default": "0123456789abcdef0123456789abcdef"}
	payload, err := Encrypt(map[string]any{"token": "abc", "n": 2}, "default", keys)
	if err != nil {
		t.Fatal(err)
	}
	if payload[:3] != "v2." {
		t.Fatalf("payload format=%q", payload)
	}
	value, err := Decrypt[map[string]any](payload, keys)
	if err != nil || value["token"] != "abc" || value["n"].(float64) != 2 {
		t.Fatalf("decrypt=%+v err=%v", value, err)
	}
	if _, err := DecryptWith(payload, map[string]string{"default": "another-key-0123456789abcdef0123"}); err == nil {
		t.Fatal("wrong key should fail")
	}
	if _, err := Encrypt("x", "missing", keys); err == nil {
		t.Fatal("missing key should fail")
	}
}
