package device

import "testing"

func TestDescribeDevice(t *testing.T) {
	chromeWin := "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/131.0.0.0 Safari/537.36"
	if got := DescribeDevice("curl/8.5.0"); got != "curl" {
		t.Fatalf("curl device=%q", got)
	}
	if got := DescribeDevice("Mozilla/5.0 (compatible; Googlebot/2.1)"); got != "爬虫 / 脚本" {
		t.Fatalf("bot device=%q", got)
	}
	if got := DescribeDevice(chromeWin); got != "Windows · Chrome" {
		t.Fatalf("windows chrome=%q", got)
	}
	if got := DescribeDevice("   "); got != "未知设备" {
		t.Fatalf("empty=%q", got)
	}
	info := DescribeClientDevice(chromeWin)
	if info.Browser != "Chrome" || info.OS != "Windows" || info.Mobile || info.Label != "Chrome · Windows" {
		t.Fatalf("client device=%+v", info)
	}
	empty := DescribeClientDevice("")
	if empty.Browser != "未知浏览器" || empty.OS != "未知系统" || empty.Label != "未知浏览器 · 未知系统" {
		t.Fatalf("empty client=%+v", empty)
	}
	iphone := "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 Safari/604.1"
	if info := DescribeClientDevice(iphone); !info.Mobile || info.OS != "iOS" || info.Browser != "Safari" {
		t.Fatalf("iphone=%+v", info)
	}
}
