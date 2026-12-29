package httpapi

import "github.com/gin-gonic/gin"

// TestCaptchaPoint 是测试辅助用的验证码点位（JSON 字段与接口一致）。
type TestCaptchaPoint struct {
	X int `json:"x"`
	Y int `json:"y"`
}

// NewForTest 与 New 相同，同时返回按 captchaId 读取目标点位的辅助函数，供外部测试包完成验证码校验流程。
func NewForTest(deps Deps) (*gin.Engine, func(string) ([]TestCaptchaPoint, bool)) {
	engine, state := newEngine(deps)
	solve := func(captchaID string) ([]TestCaptchaPoint, bool) {
		state.captcha.mu.Lock()
		entry := state.captcha.entries[captchaID]
		var boxes []captchaDotBox
		if entry != nil {
			boxes = append(boxes, entry.boxes...)
		}
		state.captcha.mu.Unlock()
		if entry == nil {
			return nil, false
		}
		points := make([]TestCaptchaPoint, len(boxes))
		for i, box := range boxes {
			points[i] = TestCaptchaPoint{X: box.X + box.Width/2, Y: box.Y + box.Height/2}
		}
		return points, true
	}
	return engine, solve
}
