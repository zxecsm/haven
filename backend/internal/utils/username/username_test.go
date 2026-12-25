package username

import "testing"

func TestUsernamePattern(t *testing.T) {
	for _, ok := range []string{"ab", "Alice_2", "a1234567890123456789012345678901"} {
		if !Valid(ok) {
			t.Errorf("%q should be valid", ok)
		}
	}
	for _, bad := range []string{"a", "a12345678901234567890123456789012", "bad-name", "bad name", "中文", ""} {
		if Valid(bad) {
			t.Errorf("%q should be invalid", bad)
		}
	}
	if Rule == "" {
		t.Fatal("empty rule")
	}
}
