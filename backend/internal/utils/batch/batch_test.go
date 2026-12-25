package batch

import (
	"errors"
	"testing"

	"github.com/zxecsm/haven/backend/internal/apperr"
)

func TestBatchHelpers(t *testing.T) {
	defer SetBulkLimitProvider(nil)
	SetBulkLimitProvider(func() int { return 2 })
	if BulkLimit() != 2 {
		t.Fatalf("limit=%d", BulkLimit())
	}
	if err := AssertBulkSize(2, "项"); err != nil {
		t.Fatal(err)
	}
	var ae *apperr.Error
	if err := AssertBulkSize(3, "项"); !errors.As(err, &ae) || ae.Detail != "一次最多操作 2 项" {
		t.Fatalf("assert err=%v", err)
	}
	SetBulkLimitProvider(func() int { return 0 })
	if BulkLimit() != DefaultBulkLimit {
		t.Fatalf("fallback limit=%d", BulkLimit())
	}
	SetBulkLimitProvider(nil)
	if chunks := Chunk([]int{1, 2, 3, 4, 5}, 2); len(chunks) != 3 || len(chunks[2]) != 1 {
		t.Fatalf("chunks=%+v", chunks)
	}
	if Chunk([]int{}, 2) != nil {
		t.Fatal("empty chunk should be nil")
	}
}
