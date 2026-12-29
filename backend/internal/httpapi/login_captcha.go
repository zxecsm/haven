package httpapi

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	stddraw "image/draw"
	"image/jpeg"
	"math"
	mrand "math/rand"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/golang/freetype/truetype"
	"github.com/wenlng/go-captcha-assets/resources/fonts/fzshengsksjw"
	"github.com/wenlng/go-captcha/v2/base/option"
	"github.com/wenlng/go-captcha/v2/click"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/config"
)

const (
	accountGuardMaxEntries            = 10_000
	accountGuardPruneIntervalMs int64 = 60_000
	accountGuardTrimTarget            = accountGuardMaxEntries * 4 / 5
	accountGuardIdleMs          int64 = 24 * 60 * 60 * 1000
	accountGuardMaxFailureTimes       = 500
)

type accountGuardEntry struct {
	failures      []int64
	flaggedUntil  int64
	lastFailureAt int64
}

// accountGuard 按「用户名」维度累计登录失败：窗口内失败达到阈值后，
// 该账号在一段时间内每次登录都必须先通过图片验证码，与来源 IP 无关。
type accountGuard struct {
	mu          sync.Mutex
	attempts    map[string]*accountGuardEntry
	lastPruneAt int64
	now         func() int64
	normalize   func(string) string
}

func newAccountGuard() *accountGuard {
	return newFailureGuard(accountGuardKey)
}

// newShareGuard 按分享 token 原样计数（token 区分大小写）。
func newShareGuard() *accountGuard {
	return newFailureGuard(func(token string) string { return token })
}

func newFailureGuard(normalize func(string) string) *accountGuard {
	return &accountGuard{
		attempts:  make(map[string]*accountGuardEntry),
		now:       func() int64 { return time.Now().UnixMilli() },
		normalize: normalize,
	}
}

func accountGuardKey(username string) string {
	return strings.ToLower(strings.TrimSpace(username))
}

func (g *accountGuard) key(raw string) string {
	if g.normalize == nil {
		return raw
	}
	return g.normalize(raw)
}

// required 判断该账号当前登录是否必须先通过图片验证码。
func (g *accountGuard) required(username string, sec config.SecurityConfig) bool {
	if !sec.LoginCaptchaEnabled {
		return false
	}
	key := g.key(username)
	if key == "" {
		return false
	}
	now := g.now()
	g.mu.Lock()
	defer g.mu.Unlock()
	entry := g.attempts[key]
	if entry == nil {
		return false
	}
	if entry.flaggedUntil <= now {
		entry.flaggedUntil = 0
		return false
	}
	g.pruneLocked(now)
	return true
}

func (g *accountGuard) fail(username string, sec config.SecurityConfig) {
	if !sec.LoginCaptchaEnabled {
		return
	}
	key := g.key(username)
	if key == "" {
		return
	}
	now := g.now()
	windowMs := int64(sec.LoginCaptchaWindowMinutes) * 60_000
	durationMs := int64(sec.LoginCaptchaDurationMinutes) * 60_000
	threshold := sec.LoginCaptchaThreshold
	if windowMs <= 0 || durationMs <= 0 || threshold <= 0 {
		return
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	entry := g.attempts[key]
	if entry == nil {
		entry = &accountGuardEntry{}
		g.attempts[key] = entry
	}
	entry.lastFailureAt = now
	kept := entry.failures[:0]
	for _, ts := range entry.failures {
		if ts > now-windowMs {
			kept = append(kept, ts)
		}
	}
	entry.failures = append(kept, now)
	if len(entry.failures) > accountGuardMaxFailureTimes {
		entry.failures = entry.failures[len(entry.failures)-accountGuardMaxFailureTimes:]
	}
	if len(entry.failures) >= threshold || entry.flaggedUntil > now {
		entry.flaggedUntil = now + durationMs
	}
	g.pruneLocked(now)
}

func (g *accountGuard) success(username string) {
	key := g.key(username)
	if key == "" {
		return
	}
	g.mu.Lock()
	delete(g.attempts, key)
	g.mu.Unlock()
}

func (g *accountGuard) reset() {
	g.mu.Lock()
	g.attempts = make(map[string]*accountGuardEntry)
	g.lastPruneAt = 0
	g.mu.Unlock()
}

func (g *accountGuard) pruneLocked(now int64) {
	if now-g.lastPruneAt < accountGuardPruneIntervalMs && len(g.attempts) <= accountGuardMaxEntries {
		return
	}
	g.lastPruneAt = now
	for key, entry := range g.attempts {
		if now-entry.lastFailureAt > accountGuardIdleMs && entry.flaggedUntil <= now {
			delete(g.attempts, key)
		}
	}
	if len(g.attempts) <= accountGuardMaxEntries {
		return
	}
	type kv struct {
		key   string
		entry *accountGuardEntry
	}
	items := make([]kv, 0, len(g.attempts))
	for key, entry := range g.attempts {
		items = append(items, kv{key: key, entry: entry})
	}
	sort.SliceStable(items, func(i, j int) bool {
		return items[i].entry.lastFailureAt < items[j].entry.lastFailureAt
	})
	excess := len(items) - accountGuardTrimTarget
	for i := 0; i < excess; i++ {
		delete(g.attempts, items[i].key)
	}
}

func captchaRequiredError(code string) error {
	return apperr.New(code, "需要图片验证", http.StatusUnauthorized, "请先完成图片点选验证")
}

func captchaInvalidError(code string) error {
	return apperr.New(code, "图片验证失败", http.StatusUnauthorized, "图片验证未通过，请重试")
}

// requireCaptcha 在图片验证码总开关开启时校验点选答案；关闭时跳过校验。
func (s *serverState) requireCaptcha(captcha *captchaAnswer, requiredCode, invalidCode string) error {
	if s.config == nil || !s.config.Get().Security.LoginCaptchaEnabled {
		return nil
	}
	if captcha == nil || captcha.ID == "" || len(captcha.Points) == 0 {
		return captchaRequiredError(requiredCode)
	}
	if !s.captcha.verify(captcha.ID, captcha.Points) {
		return captchaInvalidError(invalidCode)
	}
	return nil
}

type captchaPoint struct {
	X int
	Y int
}

type captchaDotBox struct {
	X      int
	Y      int
	Width  int
	Height int
}

type captchaEntry struct {
	boxes     []captchaDotBox
	expiresAt int64
}

type captchaChallenge struct {
	CaptchaID   string `json:"captchaId"`
	MasterImage string `json:"masterImage"`
	ThumbImage  string `json:"thumbImage"`
	Count       int    `json:"count"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
}

const (
	captchaTTL              = 2 * time.Minute
	captchaMaxEntries       = 5000
	captchaPointPadding     = 8
	captchaLengthMin        = 5
	captchaLengthMax        = 6
	captchaVerifyLenMin     = 3
	captchaVerifyLenMax     = 3
	captchaIDRandomBytes    = 16
	captchaImageWidth       = 300
	captchaImageHeight      = 220
	captchaBackgroundWidth  = 360
	captchaBackgroundHeight = 260
)

// 常用且结构差异较大的汉字池：扩大候选范围可降低穷举和小样本识别的命中率，
// 同时避免过于生僻或笔画过密的字影响人眼辨认（每次随机不重复抽取 5-6 个）。
var captchaChars = []string{
	"天", "地", "人", "和", "风", "雨", "山", "水", "云", "月", "花", "雪",
	"春", "夏", "秋", "冬", "日", "星", "辰", "光", "明", "海", "河", "湖", "江", "林", "森", "木", "火", "土", "金", "石",
	"东", "南", "西", "北", "中", "国", "家", "园", "田", "禾", "竹", "松", "梅", "兰", "菊", "鸟", "鱼", "马", "牛", "羊", "龙", "虎", "鹿",
	"福", "安", "康", "乐", "喜", "吉", "祥", "瑞", "书", "画", "诗", "茶", "香", "玉", "宝", "丰", "平", "顺", "兴", "旺",
}

const (
	captchaThemeLight = "light"
	captchaThemeDark  = "dark"
)

// 深色墨色系字色，适配浅色纸张背景，避免高饱和彩色字与强阴影造成杂乱观感。
var captchaInkColors = []string{"#1e293b", "#1e3a8a", "#0f766e", "#7c3aed", "#9f1239", "#92400e", "#334155"}

// 浅色墨系字色，适配深色背景，保证夜间模式下的可读性。
var captchaDarkInkColors = []string{"#e2e8f0", "#bfdbfe", "#99f6e4", "#ddd6fe", "#fecdd3", "#fde68a", "#cbd5e1"}

// captchaBackgroundSpec 描述一张柔和渐变背景的基色、两团晕染色与主题标记。
type captchaBackgroundSpec struct {
	base    color.NRGBA
	accent1 color.NRGBA
	accent2 color.NRGBA
	seed    int64
	dark    bool
}

var captchaBackgroundSpecs = []captchaBackgroundSpec{
	{base: color.NRGBA{R: 245, G: 247, B: 252, A: 255}, accent1: color.NRGBA{R: 186, G: 230, B: 253, A: 255}, accent2: color.NRGBA{R: 221, G: 214, B: 254, A: 255}, seed: 1},
	{base: color.NRGBA{R: 244, G: 250, B: 247, A: 255}, accent1: color.NRGBA{R: 167, G: 243, B: 208, A: 255}, accent2: color.NRGBA{R: 191, G: 219, B: 254, A: 255}, seed: 2},
	{base: color.NRGBA{R: 252, G: 248, B: 243, A: 255}, accent1: color.NRGBA{R: 254, G: 215, B: 170, A: 255}, accent2: color.NRGBA{R: 253, G: 186, B: 230, A: 255}, seed: 3},
	{base: color.NRGBA{R: 244, G: 247, B: 251, A: 255}, accent1: color.NRGBA{R: 196, G: 181, B: 253, A: 255}, accent2: color.NRGBA{R: 165, G: 243, B: 252, A: 255}, seed: 4},
}

// 深色主题背景：深蓝墨底配低饱和光晕，整体观感与夜间界面一致。
var captchaDarkBackgroundSpecs = []captchaBackgroundSpec{
	{base: color.NRGBA{R: 15, G: 23, B: 42, A: 255}, accent1: color.NRGBA{R: 30, G: 64, B: 175, A: 255}, accent2: color.NRGBA{R: 76, G: 29, B: 149, A: 255}, seed: 11, dark: true},
	{base: color.NRGBA{R: 10, G: 22, B: 28, A: 255}, accent1: color.NRGBA{R: 4, G: 120, B: 87, A: 255}, accent2: color.NRGBA{R: 21, G: 94, B: 117, A: 255}, seed: 12, dark: true},
	{base: color.NRGBA{R: 26, G: 20, B: 18, A: 255}, accent1: color.NRGBA{R: 180, G: 83, B: 9, A: 255}, accent2: color.NRGBA{R: 157, G: 23, B: 77, A: 255}, seed: 13, dark: true},
	{base: color.NRGBA{R: 17, G: 24, B: 39, A: 255}, accent1: color.NRGBA{R: 109, G: 40, B: 217, A: 255}, accent2: color.NRGBA{R: 14, G: 116, B: 144, A: 255}, seed: 14, dark: true},
}

// captchaThemeSpec 汇总一个主题下的字色与背景配置。
type captchaThemeSpec struct {
	inkColors       []string
	backgroundSpecs []captchaBackgroundSpec
}

func captchaThemeSpecFor(theme string) captchaThemeSpec {
	if theme == captchaThemeDark {
		return captchaThemeSpec{inkColors: captchaDarkInkColors, backgroundSpecs: captchaDarkBackgroundSpecs}
	}
	return captchaThemeSpec{inkColors: captchaInkColors, backgroundSpecs: captchaBackgroundSpecs}
}

func normalizeCaptchaTheme(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), captchaThemeDark) {
		return captchaThemeDark
	}
	return captchaThemeLight
}

func renderCaptchaBackground(spec captchaBackgroundSpec) image.Image {
	const (
		width  = captchaBackgroundWidth
		height = captchaBackgroundHeight
	)
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	rng := mrand.New(mrand.NewSource(spec.seed))
	type blob struct {
		cx, cy, radius float64
		accent         color.NRGBA
		alpha          float64
	}
	blobs := []blob{
		{
			cx:     float64(rng.Intn(width)),
			cy:     float64(rng.Intn(height / 2)),
			radius: 140 + rng.Float64()*50,
			accent: spec.accent1,
			alpha:  0.44,
		},
		{
			cx:     float64(width/2 + rng.Intn(width/2)),
			cy:     float64(height/2 + rng.Intn(height/2)),
			radius: 150 + rng.Float64()*50,
			accent: spec.accent2,
			alpha:  0.36,
		},
	}
	bandOffset := rng.Float64() * width
	highlight := color.NRGBA{R: 255, G: 255, B: 255, A: 255}
	highlightAlpha := 0.22
	if spec.dark {
		highlight = color.NRGBA{R: 226, G: 232, B: 240, A: 255}
		highlightAlpha = 0.06
	}
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			c := spec.base
			for _, b := range blobs {
				d := math.Hypot(float64(x)-b.cx, float64(y)-b.cy)
				if d >= b.radius {
					continue
				}
				t := 1 - d/b.radius
				c = blendCaptchaColor(c, b.accent, t*t*b.alpha)
			}
			// 斜向柔和亮带，增加质感但不干扰文字识别。
			band := math.Mod(float64(x)+float64(y)*0.55-bandOffset, 260)
			if band < 0 {
				band += 260
			}
			if band > 90 && band < 170 {
				edge := math.Sin((band - 90) / 80 * math.Pi)
				c = blendCaptchaColor(c, highlight, highlightAlpha*edge)
			}
			noise := rng.Intn(5) - 2
			c.R = clampCaptchaByte(int(c.R) + noise)
			c.G = clampCaptchaByte(int(c.G) + noise)
			c.B = clampCaptchaByte(int(c.B) + noise)
			c.A = 255
			img.SetNRGBA(x, y, c)
		}
	}
	// 稀疏小点装饰，让背景有设计感又保持干净。
	for i := 0; i < 26; i++ {
		cx := float64(rng.Intn(width))
		cy := float64(rng.Intn(height))
		dots := 0.8 + rng.Float64()*1.6
		dot := color.NRGBA{
			R: clampCaptchaByte(int(spec.base.R) - 40),
			G: clampCaptchaByte(int(spec.base.G) - 35),
			B: clampCaptchaByte(int(spec.base.B) - 25),
		}
		alpha := 0.08 + rng.Float64()*0.1
		if spec.dark {
			dot = color.NRGBA{
				R: clampCaptchaByte(int(spec.base.R) + 80),
				G: clampCaptchaByte(int(spec.base.G) + 84),
				B: clampCaptchaByte(int(spec.base.B) + 90),
			}
			alpha *= 0.6
		}
		for yy := int(cy - dots - 1); yy <= int(cy+dots+1); yy++ {
			for xx := int(cx - dots - 1); xx <= int(cx+dots+1); xx++ {
				if xx < 0 || yy < 0 || xx >= width || yy >= height {
					continue
				}
				if math.Hypot(float64(xx)-cx, float64(yy)-cy) > dots {
					continue
				}
				img.SetNRGBA(xx, yy, blendCaptchaColor(img.NRGBAAt(xx, yy), dot, alpha))
			}
		}
	}
	return img
}

func blendCaptchaColor(from, to color.NRGBA, t float64) color.NRGBA {
	if t <= 0 {
		return from
	}
	if t > 1 {
		t = 1
	}
	return color.NRGBA{
		R: clampCaptchaByte(int(float64(from.R) + (float64(to.R)-float64(from.R))*t)),
		G: clampCaptchaByte(int(float64(from.G) + (float64(to.G)-float64(from.G))*t)),
		B: clampCaptchaByte(int(float64(from.B) + (float64(to.B)-float64(from.B))*t)),
		A: 255,
	}
}

func clampCaptchaByte(v int) uint8 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint8(v)
}

const (
	// 主图以中等 JPEG 质量输出，轻微压缩痕迹可削弱像素级模板匹配又不影响人眼识别。
	captchaJPEGQuality       = 80
	captchaInterferenceLines = 5
	captchaInterferenceRings = 2
	captchaInterferenceDots  = 140
)

// obfuscateCaptchaMaster 在已绘制文字的主图上叠加随机曲线、圆环与噪点，
// 干扰自动识别；文字与点击坐标均不受影响，需保持人眼可辨认。
func obfuscateCaptchaMaster(src image.Image, theme string, rng *mrand.Rand) *image.NRGBA {
	bounds := src.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	stddraw.Draw(dst, dst.Bounds(), src, bounds.Min, stddraw.Src)
	for i := 3; i < len(dst.Pix); i += 4 {
		dst.Pix[i] = 255
	}
	colors := captchaInterferenceColors(theme)
	if len(colors) == 0 {
		return dst
	}

	// 随机贝塞尔曲线横纵交错穿过文字。
	for i := 0; i < captchaInterferenceLines; i++ {
		fx0 := -20 + rng.Float64()*float64(w)*0.3
		fy0 := rng.Float64() * float64(h)
		fx3 := float64(w) + 20 - rng.Float64()*float64(w)*0.3
		fy3 := rng.Float64() * float64(h)
		if i%2 == 1 {
			fx0 = rng.Float64() * float64(w)
			fy0 = -20 + rng.Float64()*float64(h)*0.3
			fx3 = rng.Float64() * float64(w)
			fy3 = float64(h) + 20 - rng.Float64()*float64(h)*0.3
		}
		pts := [4][2]float64{
			{fx0, fy0},
			{fx0 + (fx3-fx0)*(0.25+rng.Float64()*0.2), fy0 + (fy3-fy0)*(0.1+rng.Float64()*0.6) + (rng.Float64()-0.5)*float64(h)*0.5},
			{fx0 + (fx3-fx0)*(0.55+rng.Float64()*0.2), fy3 + (fy0-fy3)*(0.1+rng.Float64()*0.6) + (rng.Float64()-0.5)*float64(h)*0.5},
			{fx3, fy3},
		}
		c := colors[rng.Intn(len(colors))]
		alpha := 0.28 + rng.Float64()*0.18
		radius := 0.55 + rng.Float64()*0.35
		drawCaptchaBezier(dst, pts, c, alpha, radius)
	}

	// 少量空心圆环，打断连续笔画轮廓。
	for i := 0; i < captchaInterferenceRings; i++ {
		cx := rng.Float64() * float64(w)
		cy := rng.Float64() * float64(h)
		rx := 18 + rng.Float64()*46
		ry := 12 + rng.Float64()*34
		rot := rng.Float64() * math.Pi
		c := colors[rng.Intn(len(colors))]
		alpha := 0.24 + rng.Float64()*0.16
		radius := 0.6 + rng.Float64()*0.3
		drawCaptchaRing(dst, cx, cy, rx, ry, rot, c, alpha, radius)
	}

	// 随机散点噪粒。
	for i := 0; i < captchaInterferenceDots; i++ {
		cx := rng.Float64() * float64(w)
		cy := rng.Float64() * float64(h)
		radius := 0.5 + rng.Float64()*1.1
		c := colors[rng.Intn(len(colors))]
		alpha := 0.16 + rng.Float64()*0.24
		drawCaptchaDisc(dst, cx, cy, radius, c, alpha)
	}
	return dst
}

func captchaInterferenceColors(theme string) []color.NRGBA {
	ink := captchaInkColors
	if theme == captchaThemeDark {
		ink = captchaDarkInkColors
	}
	out := make([]color.NRGBA, 0, len(ink))
	for _, hex := range ink {
		out = append(out, parseCaptchaHexColor(hex))
	}
	return out
}

func parseCaptchaHexColor(hex string) color.NRGBA {
	hex = strings.TrimPrefix(hex, "#")
	if len(hex) != 6 {
		return color.NRGBA{R: 30, G: 41, B: 59, A: 255}
	}
	value, err := strconv.ParseUint(hex, 16, 32)
	if err != nil {
		return color.NRGBA{R: 30, G: 41, B: 59, A: 255}
	}
	return color.NRGBA{R: uint8(value >> 16), G: uint8(value >> 8), B: uint8(value), A: 255}
}

func newCaptchaNoiseRand() *mrand.Rand {
	var seed [8]byte
	if _, err := rand.Read(seed[:]); err == nil {
		return mrand.New(mrand.NewSource(int64(binary.LittleEndian.Uint64(seed[:]))))
	}
	return mrand.New(mrand.NewSource(time.Now().UnixNano()))
}

func drawCaptchaBezier(img *image.NRGBA, pts [4][2]float64, c color.NRGBA, alpha, radius float64) {
	const steps = 260
	for i := 0; i <= steps; i++ {
		t := float64(i) / steps
		mt := 1 - t
		x := mt*mt*mt*pts[0][0] + 3*mt*mt*t*pts[1][0] + 3*mt*t*t*pts[2][0] + t*t*t*pts[3][0]
		y := mt*mt*mt*pts[0][1] + 3*mt*mt*t*pts[1][1] + 3*mt*t*t*pts[2][1] + t*t*t*pts[3][1]
		drawCaptchaDisc(img, x, y, radius, c, alpha)
	}
}

func drawCaptchaRing(img *image.NRGBA, cx, cy, rx, ry, rot float64, c color.NRGBA, alpha, radius float64) {
	steps := int(math.Max(72, (rx+ry)*1.8))
	cosRot, sinRot := math.Cos(rot), math.Sin(rot)
	for i := 0; i <= steps; i++ {
		angle := 2 * math.Pi * float64(i) / float64(steps)
		px := math.Cos(angle) * rx
		py := math.Sin(angle) * ry
		x := cx + px*cosRot - py*sinRot
		y := cy + px*sinRot + py*cosRot
		drawCaptchaDisc(img, x, y, radius, c, alpha)
	}
}

func drawCaptchaDisc(img *image.NRGBA, cx, cy, radius float64, c color.NRGBA, alpha float64) {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	minX := int(math.Floor(cx - radius - 1))
	maxX := int(math.Ceil(cx + radius + 1))
	minY := int(math.Floor(cy - radius - 1))
	maxY := int(math.Ceil(cy + radius + 1))
	for y := minY; y <= maxY; y++ {
		if y < 0 || y >= h {
			continue
		}
		for x := minX; x <= maxX; x++ {
			if x < 0 || x >= w {
				continue
			}
			d := math.Hypot(float64(x)+0.5-cx, float64(y)+0.5-cy)
			coverage := radius + 0.5 - d
			if coverage <= 0 {
				continue
			}
			if coverage > 1 {
				coverage = 1
			}
			blendCaptchaPixel(img, x, y, c, alpha*coverage)
		}
	}
}

func blendCaptchaPixel(img *image.NRGBA, x, y int, c color.NRGBA, t float64) {
	if t <= 0 {
		return
	}
	if t > 1 {
		t = 1
	}
	off := img.PixOffset(x, y)
	img.Pix[off] = clampCaptchaByte(int(float64(img.Pix[off]) + (float64(c.R)-float64(img.Pix[off]))*t))
	img.Pix[off+1] = clampCaptchaByte(int(float64(img.Pix[off+1]) + (float64(c.G)-float64(img.Pix[off+1]))*t))
	img.Pix[off+2] = clampCaptchaByte(int(float64(img.Pix[off+2]) + (float64(c.B)-float64(img.Pix[off+2]))*t))
}

func encodeCaptchaJPEG(img image.Image) (string, error) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: captchaJPEGQuality}); err != nil {
		return "", err
	}
	return "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}

// captchaService 生成并校验自托管点选文字验证码，状态只保存在进程内存。
type captchaService struct {
	mu        sync.Mutex
	entries   map[string]*captchaEntry
	initOnce  sync.Once
	initErr   error
	builders  map[string]click.Builder
	now       func() time.Time
	lastPrune int64
}

func newCaptchaService() *captchaService {
	return &captchaService{
		entries: make(map[string]*captchaEntry),
		now:     time.Now,
	}
}

func (s *captchaService) init() error {
	s.initOnce.Do(func() {
		font, err := fzshengsksjw.GetFont()
		if err != nil {
			s.initErr = err
			return
		}
		s.builders = map[string]click.Builder{
			captchaThemeLight: newCaptchaBuilder(font, captchaThemeLight),
			captchaThemeDark:  newCaptchaBuilder(font, captchaThemeDark),
		}
	})
	return s.initErr
}

// newCaptchaBuilder 按主题构建点选验证码生成器：共用字形与几何参数，仅切换字色与背景。
func newCaptchaBuilder(font *truetype.Font, theme string) click.Builder {
	spec := captchaThemeSpecFor(theme)
	backgrounds := make([]image.Image, 0, len(spec.backgroundSpecs))
	for _, bg := range spec.backgroundSpecs {
		backgrounds = append(backgrounds, renderCaptchaBackground(bg))
	}
	builder := click.NewBuilder(
		click.WithImageSize(option.Size{Width: captchaImageWidth, Height: captchaImageHeight}),
		click.WithRangeLen(option.RangeVal{Min: captchaLengthMin, Max: captchaLengthMax}),
		click.WithRangeVerifyLen(option.RangeVal{Min: captchaVerifyLenMin, Max: captchaVerifyLenMax}),
		click.WithRangeSize(option.RangeVal{Min: 30, Max: 36}),
		click.WithRangeColors(spec.inkColors),
		click.WithDisplayShadow(false),
		click.WithRangeAnglePos([]option.RangeVal{
			{Min: -30, Max: -12},
			{Min: 12, Max: 30},
		}),
		click.WithRangeThumbImageSize(option.Size{Width: 150, Height: 44}),
		click.WithRangeThumbSize(option.RangeVal{Min: 26, Max: 30}),
		click.WithRangeThumbColors(spec.inkColors),
		click.WithRangeThumbBgColors(spec.inkColors),
		click.WithRangeThumbBgCirclesNum(3),
		click.WithRangeThumbBgSlimLineNum(2),
		click.WithThumbDisturbAlpha(0.32),
	)
	chars := append([]string(nil), captchaChars...)
	builder.SetResources(
		click.WithChars(chars),
		click.WithFonts([]*truetype.Font{font}),
		click.WithBackgrounds(backgrounds),
	)
	return builder
}

// issue 生成一张新的点选文字验证码，theme 指定配色主题（dark 为深色，其余回退浅色）。
func (s *captchaService) issue(theme string) (*captchaChallenge, error) {
	return s.issueWithTTL(theme, captchaTTL)
}

// issueWithTTL 生成指定有效期的点选验证码；ttl <= 0 时回退默认有效期。
func (s *captchaService) issueWithTTL(theme string, ttl time.Duration) (*captchaChallenge, error) {
	if err := s.init(); err != nil {
		return nil, err
	}
	themeKey := normalizeCaptchaTheme(theme)
	builder, ok := s.builders[themeKey]
	if !ok {
		return nil, errors.New("验证码主题不可用")
	}
	data, err := builder.Make().Generate()
	if err != nil {
		return nil, err
	}
	dots := data.GetData()
	if len(dots) == 0 {
		return nil, errors.New("验证码生成失败")
	}
	indexes := make([]int, 0, len(dots))
	for idx := range dots {
		indexes = append(indexes, idx)
	}
	sort.Ints(indexes)
	boxes := make([]captchaDotBox, 0, len(indexes))
	for _, idx := range indexes {
		dot := dots[idx]
		boxes = append(boxes, captchaDotBox{
			X:      dot.X,
			Y:      dot.Y,
			Width:  dot.Width,
			Height: dot.Height,
		})
	}
	masterSrc := data.GetMasterImage().Get()
	masterImage, err := encodeCaptchaJPEG(obfuscateCaptchaMaster(masterSrc, themeKey, newCaptchaNoiseRand()))
	if err != nil {
		return nil, err
	}
	thumbImage, err := data.GetThumbImage().ToBase64()
	if err != nil {
		return nil, err
	}
	id, err := randomCaptchaID()
	if err != nil {
		return nil, err
	}
	bounds := masterSrc.Bounds()
	if ttl <= 0 {
		ttl = captchaTTL
	}
	now := s.now()
	expiresAt := now.Add(ttl).UnixMilli()
	s.mu.Lock()
	s.pruneLocked(now.UnixMilli())
	for len(s.entries) >= captchaMaxEntries {
		for key := range s.entries {
			delete(s.entries, key)
			break
		}
	}
	s.entries[id] = &captchaEntry{boxes: boxes, expiresAt: expiresAt}
	s.mu.Unlock()
	return &captchaChallenge{
		CaptchaID:   id,
		MasterImage: masterImage,
		ThumbImage:  thumbImage,
		Count:       len(boxes),
		Width:       bounds.Dx(),
		Height:      bounds.Dy(),
	}, nil
}

// verify 校验点选结果；无论成功与否，验证码都只能使用一次。
func (s *captchaService) verify(id string, points []captchaPoint) bool {
	if id == "" {
		return false
	}
	nowMs := s.now().UnixMilli()
	s.mu.Lock()
	entry := s.entries[id]
	delete(s.entries, id)
	s.pruneLocked(nowMs)
	s.mu.Unlock()
	if entry == nil || nowMs > entry.expiresAt {
		return false
	}
	if len(points) != len(entry.boxes) {
		return false
	}
	for i, point := range points {
		box := entry.boxes[i]
		if point.X < box.X-captchaPointPadding || point.X > box.X+box.Width+captchaPointPadding {
			return false
		}
		if point.Y < box.Y-captchaPointPadding || point.Y > box.Y+box.Height+captchaPointPadding {
			return false
		}
	}
	return true
}

func (s *captchaService) pruneLocked(now int64) {
	if now-s.lastPrune < 30_000 && len(s.entries) < captchaMaxEntries {
		return
	}
	s.lastPrune = now
	for key, entry := range s.entries {
		if now > entry.expiresAt {
			delete(s.entries, key)
		}
	}
}

func randomCaptchaID() (string, error) {
	buf := make([]byte, captchaIDRandomBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}
