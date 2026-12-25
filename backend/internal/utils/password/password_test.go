package password

import (
	"strings"
	"testing"
)

func TestHashVerify(t *testing.T) {
	hash, err := Hash("correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(hash, "$argon2id$v=19$m=19456,t=2,p=1$") {
		t.Fatalf("unexpected hash format: %s", hash)
	}
	ok, err := Verify("correct horse battery staple", hash)
	if err != nil || !ok {
		t.Fatalf("verify correct: ok=%v err=%v", ok, err)
	}
	ok, err = Verify("wrong", hash)
	if err != nil || ok {
		t.Fatalf("verify wrong: ok=%v err=%v", ok, err)
	}
	if _, err := Verify("x", "not-a-hash"); err == nil {
		t.Fatal("malformed hash should error")
	}
	if ok, err := Verify("anything", DummyHash); err != nil || ok {
		t.Fatalf("dummy hash verify: ok=%v err=%v", ok, err)
	}
	BurnCheck("invalid-password")
}
