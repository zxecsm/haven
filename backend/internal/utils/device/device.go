// Package device 从 User-Agent 提取设备/客户端标签，行为对齐旧 utils/device.ts。
package device

import (
	"regexp"
	"strings"
)

type toolRule struct {
	re    *regexp.Regexp
	label string
}

var tools = []toolRule{
	{regexp.MustCompile(`(?i)^curl/`), "curl"},
	{regexp.MustCompile(`(?i)^wget/`), "Wget"},
	{regexp.MustCompile(`(?i)python-requests|python-urllib|aiohttp`), "Python"},
	{regexp.MustCompile(`(?i)^node(-fetch)?\b|^undici\b`), "Node"},
	{regexp.MustCompile(`(?i)^go-http-client\b`), "Go"},
	{regexp.MustCompile(`(?i)^dsub\b`), "DSub"},
	{regexp.MustCompile(`(?i)symfonium`), "Symfonium"},
	{regexp.MustCompile(`(?i)feishin`), "Feishin"},
	{regexp.MustCompile(`(?i)sonixd`), "Sonixd"},
	{regexp.MustCompile(`(?i)^okhttp\b`), "okhttp"},
	{regexp.MustCompile(`(?i)^postmanruntime\b`), "Postman"},
	{regexp.MustCompile(`(?i)^insomnia\b`), "Insomnia"},
}

var (
	botRe      = regexp.MustCompile(`(?i)bot\b|crawler|spider|crawling|slurp|preview|facebookexternalhit`)
	windowsRe  = regexp.MustCompile(`Windows`)
	androidRe  = regexp.MustCompile(`Android`)
	iosRe      = regexp.MustCompile(`iPhone|iPad|iPod`)
	crosRe     = regexp.MustCompile(`CrOS`)
	macRe      = regexp.MustCompile(`Mac OS X|Macintosh`)
	linuxRe    = regexp.MustCompile(`Linux`)
	edgeRe     = regexp.MustCompile(`Edg/`)
	operaRe    = regexp.MustCompile(`OPR/|Opera`)
	chromeRe   = regexp.MustCompile(`Chrome/|CriOS/`)
	firefoxRe  = regexp.MustCompile(`Firefox/|FxiOS/`)
	safariRe   = regexp.MustCompile(`Safari/`)
	ieRe       = regexp.MustCompile(`MSIE |Trident/`)
	wechatRe   = regexp.MustCompile(`(?i)MicroMessenger`)
	edgeIRe    = regexp.MustCompile(`(?i)Edg/`)
	operaIRe   = regexp.MustCompile(`(?i)OPR/`)
	firefoxIRe = regexp.MustCompile(`(?i)Firefox/`)
	chromeIRe  = regexp.MustCompile(`(?i)Chrome/|CriOS/`)
	safariIRe  = regexp.MustCompile(`(?i)Safari/`)
	mobileRe   = regexp.MustCompile(`(?i)Android|iPhone|iPad|iPod|Mobile`)
)

func detectOS(ua string) string {
	switch {
	case windowsRe.MatchString(ua):
		return "Windows"
	case androidRe.MatchString(ua):
		return "Android"
	case iosRe.MatchString(ua):
		return "iOS"
	case crosRe.MatchString(ua):
		return "ChromeOS"
	case macRe.MatchString(ua):
		return "macOS"
	case linuxRe.MatchString(ua):
		return "Linux"
	default:
		return "未知系统"
	}
}

func detectClient(ua string) string {
	switch {
	case edgeRe.MatchString(ua):
		return "Edge"
	case operaRe.MatchString(ua):
		return "Opera"
	case chromeRe.MatchString(ua):
		return "Chrome"
	case firefoxRe.MatchString(ua):
		return "Firefox"
	case safariRe.MatchString(ua):
		return "Safari"
	case ieRe.MatchString(ua):
		return "IE"
	default:
		return "浏览器"
	}
}

// DescribeDevice 归纳访问日志展示的简短设备标签。
func DescribeDevice(userAgent string) string {
	ua := strings.TrimSpace(userAgent)
	if ua == "" {
		return "未知设备"
	}
	for _, rule := range tools {
		if rule.re.MatchString(ua) {
			return rule.label
		}
	}
	if botRe.MatchString(ua) {
		return "爬虫 / 脚本"
	}
	return detectOS(ua) + " · " + detectClient(ua)
}

// ClientDeviceInfo 是浏览器/系统维度的登录设备描述。
type ClientDeviceInfo struct {
	Browser string
	OS      string
	Mobile  bool
	Label   string
}

// DescribeClientDevice 解析会话列表与登录提醒所需的设备信息。
func DescribeClientDevice(userAgent string) ClientDeviceInfo {
	ua := strings.TrimSpace(userAgent)
	var browser string
	switch {
	case wechatRe.MatchString(ua):
		browser = "微信"
	case edgeIRe.MatchString(ua):
		browser = "Edge"
	case operaIRe.MatchString(ua):
		browser = "Opera"
	case firefoxIRe.MatchString(ua):
		browser = "Firefox"
	case chromeIRe.MatchString(ua):
		browser = "Chrome"
	case safariIRe.MatchString(ua):
		browser = "Safari"
	default:
		browser = "未知浏览器"
	}
	mobile := mobileRe.MatchString(ua)
	osName := "未知系统"
	if ua != "" {
		osName = detectOS(ua)
	}
	return ClientDeviceInfo{
		Browser: browser,
		OS:      osName,
		Mobile:  mobile,
		Label:   browser + " · " + osName,
	}
}
