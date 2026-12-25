package cursor

import (
	"errors"
	"testing"

	"github.com/zxecsm/haven/backend/internal/apperr"
)

func TestCursorEncodeDecode(t *testing.T) {
	raw, err := Encode("notes:list", []Value{"2026-01-01", 3.5, nil})
	if err != nil {
		t.Fatal(err)
	}
	vals, err := Decode(raw, "notes:list")
	if err != nil || len(vals) != 3 || vals[0] != "2026-01-01" || vals[1] != 3.5 || vals[2] != nil {
		t.Fatalf("decoded=%+v err=%v", vals, err)
	}
	if vals, err := Decode("", "notes:list"); err != nil || vals != nil {
		t.Fatalf("empty cursor: vals=%+v err=%v", vals, err)
	}
	_, err = Decode(raw, "other:scope")
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != "CURSOR_INVALID" {
		t.Fatalf("scope mismatch err=%v", err)
	}
	if _, err := Decode("!!!", "notes:list"); err == nil {
		t.Fatal("invalid base64 should fail")
	}
	if _, err := Encode("", []Value{"x"}); err == nil {
		t.Fatal("empty scope should fail")
	}
	if _, err := Encode("s", []Value{[]string{"bad"}}); err == nil {
		t.Fatal("unsupported cursor value should fail")
	}
}
