package httpapi

import (
	"testing"
	"time"
)

func TestUploadShardFileLockExcludesSeparateHandles(t *testing.T) {
	dir := t.TempDir()
	key := uploadLockKey(dir, "user-1", "upload-1")

	first, err := uploadOpenShardLockFile(dir, key)
	if err != nil {
		t.Fatal(err)
	}
	if err := uploadLockFile(first); err != nil {
		_ = first.Close()
		t.Fatal(err)
	}
	defer func() {
		_ = uploadUnlockFile(first)
		_ = first.Close()
	}()

	done := make(chan error, 1)
	go func() {
		second, err := uploadOpenShardLockFile(dir, key)
		if err != nil {
			done <- err
			return
		}
		if err := uploadLockFile(second); err != nil {
			_ = second.Close()
			done <- err
			return
		}
		_ = uploadUnlockFile(second)
		_ = second.Close()
		done <- nil
	}()

	select {
	case err := <-done:
		t.Fatalf("second handle acquired lock while first was held: %v", err)
	case <-time.After(150 * time.Millisecond):
	}

	if err := uploadUnlockFile(first); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("second handle did not acquire lock after release")
	}
}
