package pathsafe

import (
	"path/filepath"
	"testing"
)

func TestNormalizeRelAndSafeJoin(t *testing.T) {
	for _, bad := range []string{"../x", "/a/../b", "a\\b", ".haven", "a/.haven/b", "con", "a\x00b", "a//../b"} {
		if _, err := NormalizeRel(bad); err == nil {
			t.Errorf("NormalizeRel(%q) should fail", bad)
		}
	}
	got, err := NormalizeRel("/a/b")
	if err != nil || got != "/a/b" {
		t.Fatalf("normalize=%q err=%v", got, err)
	}
	if _, err := NormalizeRel("a/./b"); err == nil {
		t.Fatal("dot segment should fail")
	}
	if got, err := NormalizeRel(""); err != nil || got != "/" {
		t.Fatalf("empty normalize=%q err=%v", got, err)
	}
	root := t.TempDir()
	if _, err := SafeJoin(root, "../escape"); err == nil {
		t.Fatal("SafeJoin traversal should fail")
	}
	if _, err := SafeJoin(root, ".haven/db"); err == nil {
		t.Fatal("SafeJoin hidden dir should fail")
	}
	joined, err := SafeJoin(root, "a/b")
	if err != nil || joined != filepath.Join(root, "a", "b") {
		t.Fatalf("SafeJoin valid=%q err=%v", joined, err)
	}
	if !IsWithinRoot(root, joined) {
		t.Fatal("IsWithinRoot failed")
	}
	if IsWithinRoot(root, filepath.Join(root, "..", "other")) {
		t.Fatal("IsWithinRoot should reject escape")
	}
}
