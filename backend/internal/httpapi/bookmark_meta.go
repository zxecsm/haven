package httpapi

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/PuerkitoBio/goquery"
	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/utils/imageutil"
)

const (
	bmkMaxIconBytes       = 512 * 1024
	bmkMaxPageBytes       = 1024 * 1024
	bmkMaxExportIcon      = 128 * 1024
	bmkMaxExportIconTotal = 8 * 1024 * 1024
	bmkDefaultPageTOMs    = 9000
	bmkDefaultIconTOMs    = 6000
)

var bmkHTMLContentTypes = map[string]bool{
	"text/html":             true,
	"application/xhtml+xml": true,
	"application/xml":       true,
	"text/xml":              true,
}

var bmkBlockedPrefixes = func() []netip.Prefix {
	raw := []string{
		"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8",
		"169.254.0.0/16", "172.16.0.0/12", "192.0.0.0/24", "192.0.2.0/24",
		"192.88.99.0/24", "192.168.0.0/16", "198.18.0.0/15", "198.51.100.0/24",
		"203.0.113.0/24", "224.0.0.0/4", "240.0.0.0/4", "255.255.255.255/32",
		"::/128", "::1/128", "64:ff9b::/96", "100::/64", "2001::/32",
		"2001:10::/28", "2001:20::/28", "2001:db8::/32", "2002::/16",
		"fc00::/7", "fe80::/10", "ff00::/8",
	}
	out := make([]netip.Prefix, 0, len(raw))
	for _, item := range raw {
		out = append(out, netip.MustParsePrefix(item))
	}
	return out
}()

func bmkStripIP(ip string) string {
	v := strings.TrimSpace(ip)
	v = strings.TrimPrefix(v, "[")
	v = strings.TrimSuffix(v, "]")
	if idx := strings.IndexByte(v, '%'); idx >= 0 {
		v = v[:idx]
	}
	return v
}

func bmkParseIPv4Part(part string) (int64, bool) {
	if part == "" {
		return 0, false
	}
	base := 10
	digits := part
	if len(part) >= 2 && (strings.HasPrefix(part, "0x") || strings.HasPrefix(part, "0X")) {
		base = 16
		digits = part[2:]
		if digits == "" {
			return 0, false
		}
	} else if len(part) > 1 && part[0] == '0' {
		base = 8
		digits = part[1:]
	}
	var value int64
	for i := 0; i < len(digits); i++ {
		ch := digits[i]
		var digit int
		switch {
		case ch >= '0' && ch <= '9':
			digit = int(ch - '0')
		case ch >= 'a' && ch <= 'f':
			digit = int(ch-'a') + 10
		case ch >= 'A' && ch <= 'F':
			digit = int(ch-'A') + 10
		default:
			return 0, false
		}
		if digit >= base {
			return 0, false
		}
		value = value*int64(base) + int64(digit)
		if value > 0xffffffff {
			return 0, false
		}
	}
	return value, true
}

func bmkNumericHostIP(host string) net.IP {
	value := bmkStripIP(host)
	if value == "" {
		return nil
	}
	if ip := net.ParseIP(value); ip != nil {
		return ip
	}
	lower := strings.ToLower(value)
	parts := strings.Split(lower, ".")
	if len(parts) > 1 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	if len(parts) == 0 || len(parts) > 4 {
		return nil
	}
	numbers := make([]int64, 0, len(parts))
	for _, part := range parts {
		if part == "" {
			numbers = append(numbers, 0)
			continue
		}
		num, ok := bmkParseIPv4Part(part)
		if !ok {
			return nil
		}
		numbers = append(numbers, num)
	}
	if len(numbers) == 0 {
		return nil
	}
	last := numbers[len(numbers)-1]
	limit := int64(1) << (8 * uint(5-len(numbers)))
	if last >= limit {
		return nil
	}
	for _, num := range numbers[:len(numbers)-1] {
		if num > 255 {
			return nil
		}
	}
	total := numbers[len(numbers)-1]
	for i, num := range numbers[:len(numbers)-1] {
		shift := uint(8 * (3 - i))
		total += num << shift
	}
	return net.IPv4(byte(total>>24), byte(total>>16), byte(total>>8), byte(total))
}

func bmkIsBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	addr = addr.Unmap().WithZone("")
	if !addr.IsValid() {
		return true
	}
	for _, prefix := range bmkBlockedPrefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

type bmkSafeOptions struct {
	MaxBytes     int64
	TimeoutMs    int
	Accept       string
	AllowPrivate bool
}

type bmkSafeResponse struct {
	Buffer      []byte
	ContentType string
	FinalURL    *url.URL
	StatusCode  int
}

// bmkNetworkError 标记由 bmkMapNetworkError 转换出的网络层错误。
// 它仍然包装 *apperr.Error（保留中文 detail 与 errors.As 兼容），
// 同时让调用方可以区分“目标连不上/超时/DNS 失败”等运行时网络故障
// 与 URL 配置、SSRF 限制等请求参数错误。
type bmkNetworkError struct {
	err error
}

func (e *bmkNetworkError) Error() string {
	if e == nil || e.err == nil {
		return ""
	}
	return e.err.Error()
}

func (e *bmkNetworkError) Unwrap() error { return e.err }

func bmkNetworkBadRequest(detail string) error {
	return &bmkNetworkError{err: apperr.BadRequest(detail)}
}

func bmkMapNetworkError(err error) error {
	if err == nil {
		return nil
	}
	var networkErr *bmkNetworkError
	if errors.As(err, &networkErr) {
		return networkErr
	}
	var appErr *apperr.Error
	if errors.As(err, &appErr) {
		return appErr
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return bmkNetworkBadRequest("请求超时")
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return bmkNetworkBadRequest("请求超时")
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		if dnsErr.IsTimeout {
			return bmkNetworkBadRequest("域名解析失败，请稍后重试")
		}
		if dnsErr.IsNotFound {
			return bmkNetworkBadRequest("无法解析目标域名")
		}
		return bmkNetworkBadRequest("无法解析目标域名")
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return bmkNetworkBadRequest("目标拒绝连接")
	}
	if errors.Is(err, syscall.ECONNRESET) {
		return bmkNetworkBadRequest("连接被目标重置")
	}
	if errors.Is(err, syscall.ETIMEDOUT) {
		return bmkNetworkBadRequest("连接目标超时")
	}
	if errors.Is(err, syscall.EHOSTUNREACH) {
		return bmkNetworkBadRequest("目标主机不可达")
	}
	if errors.Is(err, syscall.ENETUNREACH) {
		return bmkNetworkBadRequest("目标网络不可达")
	}
	if errors.Is(err, syscall.EPIPE) {
		return bmkNetworkBadRequest("连接已断开")
	}
	var unknownAuthority x509.UnknownAuthorityError
	if errors.As(err, &unknownAuthority) {
		return bmkNetworkBadRequest("目标证书不受信任")
	}
	var hostnameErr x509.HostnameError
	if errors.As(err, &hostnameErr) {
		return bmkNetworkBadRequest("目标证书与域名不匹配")
	}
	var recordErr tls.RecordHeaderError
	if errors.As(err, &recordErr) {
		return bmkNetworkBadRequest("目标 TLS 握手失败")
	}
	var certInvalid x509.CertificateInvalidError
	if errors.As(err, &certInvalid) {
		return bmkNetworkBadRequest("目标证书不受信任")
	}
	return err
}

func bmkResolveHost(ctx context.Context, host string, allowPrivate bool) ([]net.IP, error) {
	if ip := bmkNumericHostIP(host); ip != nil {
		if !allowPrivate && bmkIsBlockedIP(ip) {
			return nil, apperr.BadRequest("目标地址不允许访问")
		}
		return []net.IP{ip}, nil
	}
	ips, err := net.DefaultResolver.LookupIP(ctx, "ip", host)
	if err != nil {
		return nil, bmkMapNetworkError(err)
	}
	// 过滤掉 Go 可能返回的重复/非标准项，保持原有顺序。
	filtered := make([]net.IP, 0, len(ips))
	for _, ip := range ips {
		if ip == nil {
			continue
		}
		if !allowPrivate && bmkIsBlockedIP(ip) {
			return nil, apperr.BadRequest("目标地址不允许访问")
		}
		filtered = append(filtered, ip)
	}
	if len(filtered) == 0 {
		return nil, bmkNetworkBadRequest("目标地址无法解析")
	}
	if !allowPrivate {
		for _, ip := range filtered {
			if bmkIsBlockedIP(ip) {
				return nil, apperr.BadRequest("目标地址不允许访问")
			}
		}
	}
	return filtered, nil
}

func bmkNewSafeClient(allowPrivate bool, timeout time.Duration) *http.Client {
	dialer := &net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}
	transport := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				host = addr
				port = ""
			}
			host = strings.TrimPrefix(strings.TrimSuffix(host, "]"), "[")
			resolveCtx := ctx
			var cancel context.CancelFunc
			if timeout > 0 {
				resolveCtx, cancel = context.WithTimeout(ctx, 5*time.Second)
				defer cancel()
			}
			ips, err := bmkResolveHost(resolveCtx, host, allowPrivate)
			if err != nil {
				return nil, err
			}
			if port == "" {
				port = "80"
			}
			var lastErr error
			for _, ip := range ips {
				conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
				if dialErr == nil {
					return conn, nil
				}
				lastErr = dialErr
			}
			if lastErr == nil {
				lastErr = bmkNetworkBadRequest("目标地址无法解析")
			}
			return nil, bmkMapNetworkError(lastErr)
		},
		TLSHandshakeTimeout:   timeout,
		ResponseHeaderTimeout: timeout,
		DisableCompression:    true,
		ForceAttemptHTTP2:     false,
		MaxIdleConns:          4,
		IdleConnTimeout:       30 * time.Second,
	}
	return &http.Client{
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > 5 {
				return apperr.BadRequest("重定向次数过多")
			}
			parsed, err := bmkParseHTTPURL(req.URL.String(), true, allowPrivate)
			if err != nil {
				return err
			}
			req.URL = parsed
			return nil
		},
	}
}

func bmkSafeFetch(ctx context.Context, rawURL string, opts bmkSafeOptions) (*bmkSafeResponse, error) {
	parsed, err := bmkParseHTTPURL(rawURL, true, opts.AllowPrivate)
	if err != nil {
		return nil, err
	}
	timeoutMs := opts.TimeoutMs
	if timeoutMs <= 0 {
		timeoutMs = 8000
	}
	timeout := time.Duration(timeoutMs) * time.Millisecond
	reqCtx := ctx
	var cancel context.CancelFunc
	if timeout > 0 {
		reqCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return nil, apperr.BadRequest("URL 格式不正确")
	}
	accept := opts.Accept
	if accept == "" {
		accept = "text/html,application/xhtml+xml"
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; haven-bot/2.0; +https://github.com/)")
	req.Header.Set("Accept", accept)
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.5")
	req.Header.Set("Accept-Encoding", "identity")
	client := bmkNewSafeClient(opts.AllowPrivate, timeout)
	resp, err := client.Do(req)
	if err != nil {
		return nil, bmkMapNetworkError(err)
	}
	defer resp.Body.Close()
	finalURL := parsed
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL
	}
	if resp.StatusCode >= 400 {
		return nil, apperr.BadRequest(fmt.Sprintf("目标站点返回 %d", resp.StatusCode))
	}
	maxBytes := opts.MaxBytes
	if maxBytes <= 0 {
		maxBytes = bmkMaxPageBytes
	}
	if resp.ContentLength > maxBytes {
		return nil, apperr.BadRequest("目标页面过大")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		mapped := bmkMapNetworkError(err)
		if mapped != err {
			return nil, mapped
		}
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, apperr.BadRequest("目标页面过大")
	}
	return &bmkSafeResponse{
		Buffer:      data,
		ContentType: strings.ToLower(resp.Header.Get("Content-Type")),
		FinalURL:    finalURL,
		StatusCode:  resp.StatusCode,
	}, nil
}

func bmkFetchText(ctx context.Context, rawURL string, opts bmkSafeOptions) (string, string, *url.URL, error) {
	if opts.MaxBytes <= 0 {
		opts.MaxBytes = bmkMaxPageBytes
	}
	res, err := bmkSafeFetch(ctx, rawURL, opts)
	if err != nil {
		return "", "", nil, err
	}
	return string(res.Buffer), res.ContentType, res.FinalURL, nil
}

func bmkFetchBuffer(ctx context.Context, rawURL string, opts bmkSafeOptions) ([]byte, string, *url.URL, error) {
	res, err := bmkSafeFetch(ctx, rawURL, opts)
	if err != nil {
		return nil, "", nil, err
	}
	return res.Buffer, res.ContentType, res.FinalURL, nil
}

/* --------------------------------- 元信息解析 -------------------------------- */

type bmkPageMetadata struct {
	Title          string
	Description    string
	SiteName       string
	IconCandidates []string
}

type bmkIconCandidate struct {
	Href  string
	Score int
}

func bmkCleanText(value string, max int) string {
	cleaned := strings.Join(strings.Fields(value), " ")
	return bmkSliceJS(cleaned, max)
}

func bmkNormalizeContentType(value string) string {
	part := value
	if idx := strings.IndexByte(part, ';'); idx >= 0 {
		part = part[:idx]
	}
	return strings.ToLower(strings.TrimSpace(part))
}

var bmkLooksLikeHTMLRe = regexp.MustCompile(`(?i)<!doctype\s+html|<html[\s>]|<head[\s>]|<body[\s>]|<title[\s>]`)
var bmkSizesRe = regexp.MustCompile(`^(\d+)x(\d+)$`)

func bmkLooksLikeHTML(text string) bool {
	head := text
	if len(head) > 4096 {
		head = head[:4096]
	}
	return bmkLooksLikeHTMLRe.MatchString(head)
}

func bmkParsePageMetadata(html string, baseURL *url.URL) bmkPageMetadata {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(html))
	if err != nil || doc == nil {
		doc, _ = goquery.NewDocumentFromReader(strings.NewReader(""))
	}
	title := bmkCleanText(doc.Find("title").First().Text(), 200)
	description := ""
	siteName := ""
	doc.Find("meta").Each(func(_ int, sel *goquery.Selection) {
		key := ""
		if v, ok := sel.Attr("property"); ok {
			key = v
		} else if v, ok := sel.Attr("name"); ok {
			key = v
		} else if v, ok := sel.Attr("itemprop"); ok {
			key = v
		}
		key = strings.ToLower(key)
		content, ok := sel.Attr("content")
		if !ok || content == "" {
			return
		}
		if (key == "og:title" || key == "twitter:title") && title == "" {
			title = bmkCleanText(content, 200)
		}
		if key == "og:description" || key == "twitter:description" || key == "description" {
			if description == "" {
				description = bmkCleanText(content, 500)
			}
		}
		if key == "og:site_name" {
			siteName = bmkCleanText(content, 100)
		}
	})
	icons := make([]bmkIconCandidate, 0)
	doc.Find("link").Each(func(_ int, sel *goquery.Selection) {
		rel, _ := sel.Attr("rel")
		rel = strings.ToLower(rel)
		href, ok := sel.Attr("href")
		if !ok || href == "" || strings.HasPrefix(href, "data:") {
			return
		}
		isIcon := strings.Contains(rel, "icon") ||
			rel == "apple-touch-icon" ||
			rel == "apple-touch-icon-precomposed" ||
			rel == "mask-icon" ||
			rel == "fluid-icon"
		if !isIcon {
			return
		}
		score := 100
		if strings.Contains(rel, "icon") {
			score += 1000
		}
		if rel == "apple-touch-icon" || rel == "apple-touch-icon-precomposed" {
			score += 2000
		}
		if rel == "fluid-icon" {
			score += 1500
		}
		if rel == "mask-icon" {
			score += 500
		}
		sizes, _ := sel.Attr("sizes")
		for _, size := range strings.Fields(sizes) {
			if match := bmkSizesRe.FindStringSubmatch(size); match != nil {
				w, _ := strconv.Atoi(match[1])
				h, _ := strconv.Atoi(match[2])
				score += w * h
			}
		}
		ref, err := url.Parse(href)
		if err != nil {
			return
		}
		resolved := baseURL.ResolveReference(ref)
		resolvedStr := resolved.String()
		if !strings.HasPrefix(resolvedStr, "http") {
			return
		}
		icons = append(icons, bmkIconCandidate{Href: resolvedStr, Score: score})
	})
	bmkSortIconCandidates(icons)
	seen := make(map[string]struct{}, len(icons))
	iconCandidates := make([]string, 0, len(icons)+1)
	for _, icon := range icons {
		if _, ok := seen[icon.Href]; ok {
			continue
		}
		seen[icon.Href] = struct{}{}
		iconCandidates = append(iconCandidates, icon.Href)
	}
	fallback := baseURL.ResolveReference(&url.URL{Path: "/favicon.ico"}).String()
	if _, ok := seen[fallback]; !ok {
		iconCandidates = append(iconCandidates, fallback)
	}
	return bmkPageMetadata{
		Title:          title,
		Description:    description,
		SiteName:       siteName,
		IconCandidates: iconCandidates,
	}
}

func (s *serverState) bmkSaveIconBuffer(ctx context.Context, buffer []byte, contentType string) (string, error) {
	if len(buffer) == 0 {
		return "", apperr.BadRequest("图标数据为空")
	}
	maxIconKb := s.bookmarkSettings().MaxIconKb
	maxIconBytes := int64(maxIconKb) * 1024
	if int64(len(buffer)) > maxIconBytes {
		return "", apperr.BadRequest(fmt.Sprintf("图标不能超过 %dKB", maxIconKb))
	}
	sniffed := imageutil.Sniff(buffer)
	if sniffed == nil || sniffed.Mime == "image/svg+xml" {
		declared := imageutil.NormalizeImageMime(contentType)
		if strings.HasPrefix(declared, "image/") {
			return "", apperr.BadRequest("图标内容不是图片")
		}
		return "", apperr.BadRequest("不支持的图标格式")
	}
	stored, err := s.lib.StoreBuffer(ctx, buffer, sniffed.Mime)
	if err != nil {
		return "", err
	}
	return stored.Hash, nil
}

type bmkFetchMetaOptions struct {
	PageTimeoutMs int
	IconTimeoutMs int
	MaxIcons      int
	AllowPrivate  bool
	// SkipIconStore 只把图标原始数据放在 IconData/IconMime 中返回，不写入资源库 blob。
	SkipIconStore bool
}

func (s *serverState) bmkFetchSiteMetadata(ctx context.Context, rawURL string, options bmkFetchMetaOptions) (*bmkSiteMetadata, error) {
	allowPrivate := options.AllowPrivate
	parsed, err := bmkParseHTTPURL(rawURL, true, allowPrivate)
	if err != nil {
		return nil, err
	}
	bmkCfg := s.bookmarkSettings()
	pageMaxBytes := int64(bmkCfg.MaxPageKb) * 1024
	iconMaxBytes := int64(bmkCfg.MaxIconKb) * 1024
	pageTimeout := options.PageTimeoutMs
	if pageTimeout <= 0 {
		pageTimeout = bmkCfg.MetadataTimeoutMs
	}
	pageText, pageTypeRaw, finalURL, err := bmkFetchText(ctx, parsed.String(), bmkSafeOptions{
		MaxBytes:     pageMaxBytes,
		TimeoutMs:    pageTimeout,
		Accept:       "text/html,application/xhtml+xml",
		AllowPrivate: allowPrivate,
	})
	if err != nil {
		return nil, err
	}
	pageType := bmkNormalizeContentType(pageTypeRaw)
	if pageType != "" && !bmkHTMLContentTypes[pageType] {
		return nil, apperr.BadRequest("目标不是网页")
	}
	if !bmkLooksLikeHTML(pageText) {
		return nil, apperr.BadRequest("目标不是网页")
	}
	meta := bmkParsePageMetadata(pageText, finalURL)
	iconTimeout := options.IconTimeoutMs
	if iconTimeout <= 0 {
		iconTimeout = bmkCfg.IconTimeoutMs
	}
	maxIcons := options.MaxIcons
	if maxIcons <= 0 {
		maxIcons = 4
	}
	candidates := meta.IconCandidates
	if len(candidates) > maxIcons {
		candidates = candidates[:maxIcons]
	}
	icon := ""
	var iconData []byte
	iconMime := ""
	for _, candidate := range candidates {
		safe, parseErr := bmkParseHTTPURL(candidate, true, allowPrivate)
		if parseErr != nil {
			continue
		}
		buffer, contentType, _, fetchErr := bmkFetchBuffer(ctx, safe.String(), bmkSafeOptions{
			MaxBytes:     iconMaxBytes,
			TimeoutMs:    iconTimeout,
			Accept:       "image/*,*/*;q=0.8",
			AllowPrivate: allowPrivate,
		})
		if fetchErr != nil {
			continue
		}
		if options.SkipIconStore {
			sniffed := imageutil.Sniff(buffer)
			if sniffed == nil || sniffed.Mime == "image/svg+xml" {
				continue
			}
			iconData = buffer
			iconMime = sniffed.Mime
			break
		}
		hash, saveErr := s.bmkSaveIconBuffer(ctx, buffer, contentType)
		if saveErr != nil {
			continue
		}
		icon = hash
		break
	}
	title := bmkCleanText(meta.Title, 200)
	if title == "" {
		title = finalURL.Hostname()
	}
	return &bmkSiteMetadata{
		URL:         finalURL.String(),
		Title:       title,
		Description: bmkCleanText(meta.Description, 500),
		SiteName:    bmkCleanText(meta.SiteName, 100),
		Icon:        icon,
		IconData:    iconData,
		IconMime:    iconMime,
	}, nil
}

type bmkFetchInput struct {
	URL string
}

func bmkParseFetchInput(c *gin.Context) (bmkFetchInput, error) {
	obj, err := readObject(c)
	if err != nil {
		return bmkFetchInput{}, err
	}
	urlValue, _, err := bmkParseURLField(obj, "url", true)
	if err != nil {
		return bmkFetchInput{}, err
	}
	return bmkFetchInput{URL: urlValue}, nil
}

func (s *serverState) handleBmkFetch(c *gin.Context) {
	input, err := bmkParseFetchInput(c)
	if err != nil {
		abortWithError(c, err)
		return
	}
	user := currentUserFrom(c)
	allowPrivate := isSuperadminUser(user)
	ctx := c.Request.Context()
	result, err := s.bmkFetchSiteMetadata(ctx, input.URL, bmkFetchMetaOptions{AllowPrivate: allowPrivate})
	if err != nil {
		var appErr *apperr.Error
		if errors.As(err, &appErr) {
			abortWithError(c, appErr)
		} else {
			abortWithError(c, apperr.BadRequest("无法获取网站信息，请检查地址或稍后重试"))
		}
		return
	}
	if result.Icon != "" {
		if err := s.bmkClaimIconPreview(ctx, user.ID, result.Icon); err != nil {
			var appErr *apperr.Error
			if errors.As(err, &appErr) {
				abortWithError(c, appErr)
			} else {
				abortWithError(c, apperr.BadRequest("无法获取网站信息，请检查地址或稍后重试"))
			}
			return
		}
	}
	c.JSON(http.StatusOK, result)
}
