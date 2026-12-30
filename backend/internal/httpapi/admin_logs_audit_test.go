package httpapi

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAdminLogsScanBudgetAuditRegressions(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UnixMilli()
	makeLine := func(ts int64, msg string) string {
		return fmt.Sprintf(`{"level":50,"time":%d,"msg":%q}`, ts, msg)
	}
	// 初始模式：首个文件超过 1MB 时仍继续扫后续文件，直到 16MB 总量
	newer := filepath.Join(dir, "newer.log")
	older := filepath.Join(dir, "older.log")
	padding := strings.Repeat("x", 1536*1024)
	if err := os.WriteFile(newer, []byte(padding+"\n"+makeLine(now-1000, "newer-entry")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(older, []byte(makeLine(now-2000, "needle-in-older-file")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	newerTime := time.Now()
	olderTime := time.Now().Add(-time.Minute)
	_ = os.Chtimes(newer, newerTime, newerTime)
	_ = os.Chtimes(older, olderTime, olderTime)
	initial := queryAdminLogs(dir, adminLogQuery{Limit: 10, Q: "needle-in-older-file"})
	if len(initial.Items) != 1 || initial.Items[0].Msg != "needle-in-older-file" {
		t.Fatalf("initial scan should continue past first 1MB file: %+v", initial)
	}
	if !initial.HasMore {
		t.Fatalf("initial scan of oversized tail should mark hasMore: %+v", initial)
	}

	// before 模式：16MB 总量限制在读文件前生效，不读取整份超大文件
	beforeDir := t.TempDir()
	big := filepath.Join(beforeDir, "big.log")
	within := makeLine(now-5000, "within-budget") + "\n"
	content := within + strings.Repeat("x", adminLogMaxStatsBytes-len(within)) + "\n" + makeLine(now-3000, "beyond-budget") + "\n"
	if err := os.WriteFile(big, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	beforeVal := now + 100000
	res := queryAdminLogs(beforeDir, adminLogQuery{Limit: 10, Q: "beyond-budget", Before: &beforeVal})
	if len(res.Items) != 0 || !res.HasMore || res.NextBefore == nil {
		t.Fatalf("before scan should stop at 16MB budget: %+v", res)
	}
}
