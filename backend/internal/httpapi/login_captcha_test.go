package httpapi

import (
	"bytes"
	"encoding/base64"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"
	"time"

	"github.com/wenlng/go-captcha-assets/resources/fonts/fzshengsksjw"

	"github.com/zxecsm/haven/backend/internal/config"
)

func testCaptchaSecurity() config.SecurityConfig {
	return config.SecurityConfig{
		LoginCaptchaEnabled:         true,
		LoginCaptchaThreshold:       3,
		LoginCaptchaWindowMinutes:   15,
		LoginCaptchaDurationMinutes: 30,
	}
}

func TestAccountGuardThresholdFlagAndSuccessClear(t *testing.T) {
	sec := testCaptchaSecurity()
	now := int64(1_000_000_000)
	g := newAccountGuard()
	g.now = func() int64 { return now }

	g.fail("Alice", sec)
	g.fail("alice", sec)
	if g.required(" alice ", sec) {
		t.Fatal("should not require captcha below threshold")
	}
	g.fail("ALICE", sec)
	if !g.required("alice", sec) {
		t.Fatal("should require captcha at threshold")
	}
	if !g.required("Alice", sec) {
		t.Fatal("username matching should be trimmed and case-insensitive")
	}

	// 窗口内再次失败会从最后一次失败起重新计算标记持续时间。
	now += 29 * 60_000
	if !g.required("alice", sec) {
		t.Fatal("flag should still be active before duration")
	}
	g.fail("alice", sec)
	now += 29 * 60_000
	if !g.required("alice", sec) {
		t.Fatal("flag should be extended by later failure")
	}
	now += 2 * 60_000
	if g.required("alice", sec) {
		t.Fatal("flag should expire after duration since last failure")
	}

	g.success("alice")
	if g.required("alice", sec) {
		t.Fatal("success should clear flag")
	}
}

func TestAccountGuardWindowExpiresOldFailures(t *testing.T) {
	sec := testCaptchaSecurity()
	now := int64(1_000_000_000)
	g := newAccountGuard()
	g.now = func() int64 { return now }

	g.fail("carol", sec)
	g.fail("carol", sec)
	now += 15*60_000 + 1
	g.fail("carol", sec)
	if g.required("carol", sec) {
		t.Fatal("failures outside window should not accumulate")
	}
	g.fail("carol", sec)
	g.fail("carol", sec)
	if !g.required("carol", sec) {
		t.Fatal("three failures within window should trigger flag")
	}
}

func TestAccountGuardDisabledAndNoPasswordCaseInsensitive(t *testing.T) {
	sec := testCaptchaSecurity()
	now := int64(1_000_000_000)
	g := newAccountGuard()
	g.now = func() int64 { return now }

	for i := 0; i < 3; i++ {
		g.fail("dave", sec)
	}
	if !g.required("dave", sec) {
		t.Fatal("expected flag")
	}
	disabled := sec
	disabled.LoginCaptchaEnabled = false
	if g.required("dave", disabled) {
		t.Fatal("disabled captcha must not require verification")
	}
	g.fail("erin", disabled)
	g.fail("erin", disabled)
	g.fail("erin", disabled)
	if g.required("erin", sec) {
		t.Fatal("failures while disabled should not be counted")
	}

	// 未知账号同样按用户名计数（防枚举）。
	g.fail("ghost_user", sec)
	g.fail("ghost_user", sec)
	g.fail("ghost_user", sec)
	if !g.required("ghost_user", sec) {
		t.Fatal("unknown usernames should be guarded the same way")
	}
}

func TestCaptchaCharacterPool(t *testing.T) {
	if len(captchaChars) < 60 {
		t.Fatalf("captcha char pool too small: %d", len(captchaChars))
	}
	font, err := fzshengsksjw.GetFont()
	if err != nil {
		t.Fatalf("load font: %v", err)
	}
	seen := make(map[string]struct{}, len(captchaChars))
	for _, ch := range captchaChars {
		if _, ok := seen[ch]; ok {
			t.Fatalf("duplicate captcha char %q", ch)
		}
		seen[ch] = struct{}{}
		for _, r := range ch {
			if font.Index(r) == 0 {
				t.Fatalf("font missing glyph for %q", ch)
			}
		}
	}
}

func TestCaptchaServiceThemes(t *testing.T) {
	s := newCaptchaService()
	for _, theme := range []string{"dark", "DARK", " light ", "unknown", ""} {
		ch, err := s.issue(theme)
		if err != nil {
			t.Fatalf("issue theme=%q: %v", theme, err)
		}
		if ch.CaptchaID == "" || !strings.HasPrefix(ch.MasterImage, "data:image/jpeg;base64,") || !strings.HasPrefix(ch.ThumbImage, "data:image/png;base64,") {
			t.Fatalf("unexpected challenge theme=%q: %+v", theme, ch)
		}
		rawMaster, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(ch.MasterImage, "data:image/jpeg;base64,"))
		if err != nil {
			t.Fatalf("theme=%q decode master base64: %v", theme, err)
		}
		master, err := jpeg.Decode(bytes.NewReader(rawMaster))
		if err != nil {
			t.Fatalf("theme=%q decode master jpeg: %v", theme, err)
		}
		if master.Bounds().Dx() != captchaImageWidth || master.Bounds().Dy() != captchaImageHeight {
			t.Fatalf("theme=%q master bounds=%v", theme, master.Bounds())
		}
		rawThumb, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(ch.ThumbImage, "data:image/png;base64,"))
		if err != nil {
			t.Fatalf("theme=%q decode thumb base64: %v", theme, err)
		}
		if _, err := png.Decode(bytes.NewReader(rawThumb)); err != nil {
			t.Fatalf("theme=%q decode thumb png: %v", theme, err)
		}
		if got := normalizeCaptchaTheme(theme); theme == "dark" || theme == "DARK" {
			if got != captchaThemeDark {
				t.Fatalf("normalizeCaptchaTheme(%q)=%q, want dark", theme, got)
			}
		} else if got != captchaThemeLight {
			t.Fatalf("normalizeCaptchaTheme(%q)=%q, want light", theme, got)
		}
	}
}

func testCaptchaBoxes(t *testing.T, s *captchaService, id string) []captchaDotBox {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.entries[id]
	if entry == nil {
		t.Fatalf("captcha entry %q not found", id)
	}
	return append([]captchaDotBox(nil), entry.boxes...)
}

func centerPoints(boxes []captchaDotBox) []captchaPoint {
	points := make([]captchaPoint, len(boxes))
	for i, box := range boxes {
		points[i] = captchaPoint{X: box.X + box.Width/2, Y: box.Y + box.Height/2}
	}
	return points
}

func TestCaptchaServiceIssueVerifySingleUseAndExpiry(t *testing.T) {
	s := newCaptchaService()
	now := s.now()
	s.now = func() time.Time { return now }

	ch, err := s.issue(captchaThemeLight)
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	if ch.CaptchaID == "" || !strings.HasPrefix(ch.MasterImage, "data:image/") || !strings.HasPrefix(ch.ThumbImage, "data:image/") {
		t.Fatalf("unexpected challenge: id=%q masterPrefix=%q thumbPrefix=%q", ch.CaptchaID, truncateString(ch.MasterImage, 32), truncateString(ch.ThumbImage, 32))
	}
	if ch.Count != captchaVerifyLenMin || ch.Width <= 0 || ch.Height <= 0 {
		t.Fatalf("unexpected dimensions/count: %+v", ch)
	}
	boxes := testCaptchaBoxes(t, s, ch.CaptchaID)
	if len(boxes) != ch.Count {
		t.Fatalf("boxes=%d count=%d", len(boxes), ch.Count)
	}

	// 错误点位失败后验证码即作废。
	wrong := make([]captchaPoint, len(boxes))
	for i, box := range boxes {
		wrong[i] = captchaPoint{X: box.X + box.Width + captchaPointPadding + 10, Y: box.Y}
	}
	if s.verify(ch.CaptchaID, wrong) {
		t.Fatal("wrong points should fail")
	}
	if s.verify(ch.CaptchaID, centerPoints(boxes)) {
		t.Fatal("captcha should be consumed after failed attempt")
	}

	// 正确点位通过一次，重放失败。
	ch2, err := s.issue(captchaThemeLight)
	if err != nil {
		t.Fatalf("issue second: %v", err)
	}
	boxes2 := testCaptchaBoxes(t, s, ch2.CaptchaID)
	if !s.verify(ch2.CaptchaID, centerPoints(boxes2)) {
		t.Fatal("center of each box should validate")
	}
	if s.verify(ch2.CaptchaID, centerPoints(boxes2)) {
		t.Fatal("replay should fail")
	}

	// 顺序错误失败。
	ch3, err := s.issue(captchaThemeLight)
	if err != nil {
		t.Fatalf("issue third: %v", err)
	}
	boxes3 := testCaptchaBoxes(t, s, ch3.CaptchaID)
	if len(boxes3) >= 2 {
		swapped := centerPoints(boxes3)
		swapped[0], swapped[1] = swapped[1], swapped[0]
		if boxes3[0].X != boxes3[1].X || boxes3[0].Y != boxes3[1].Y {
			if s.verify(ch3.CaptchaID, swapped) {
				t.Fatal("out-of-order points should fail")
			}
		}
	}

	// 过期失败。
	ch4, err := s.issue(captchaThemeLight)
	if err != nil {
		t.Fatalf("issue fourth: %v", err)
	}
	boxes4 := testCaptchaBoxes(t, s, ch4.CaptchaID)
	now = now.Add(captchaTTL + time.Second)
	if s.verify(ch4.CaptchaID, centerPoints(boxes4)) {
		t.Fatal("expired captcha should fail")
	}
}
