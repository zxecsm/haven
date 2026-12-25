package httpapi

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"

	"github.com/zxecsm/haven/backend/internal/config"
)

// trustResolver 复刻 Express / proxy-addr 的 trust proxy、req.ip 与 req.protocol 语义。
type trustResolver struct {
	mu     sync.RWMutex
	hops   int
	ranges []netip.Prefix
	listed bool
}

func newTrustResolver(value string) *trustResolver {
	r := &trustResolver{}
	r.update(value)
	return r
}

func (t *trustResolver) update(value string) {
	hops, list := config.TrustProxyMode(value)
	next := &trustResolver{hops: hops}
	if len(list) > 0 {
		next.listed = true
		for _, item := range list {
			item = strings.TrimSpace(item)
			if item == "" {
				continue
			}
			if strings.Contains(item, "/") {
				if prefix, err := netip.ParsePrefix(item); err == nil {
					next.ranges = append(next.ranges, prefix.Masked())
				}
				continue
			}
			if addr, err := netip.ParseAddr(item); err == nil {
				addr = addr.Unmap()
				next.ranges = append(next.ranges, netip.PrefixFrom(addr, addr.BitLen()))
			}
		}
	}
	t.mu.Lock()
	t.hops = next.hops
	t.ranges = next.ranges
	t.listed = next.listed
	t.mu.Unlock()
}

func (t *trustResolver) isNoop() bool {
	if t == nil {
		return true
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	return !t.listed && t.hops <= 0
}

func (t *trustResolver) trustAddr(addr string, index int) bool {
	if t == nil {
		return false
	}
	t.mu.RLock()
	listed := t.listed
	hops := t.hops
	ranges := t.ranges
	t.mu.RUnlock()
	if listed {
		parsed, err := netip.ParseAddr(strings.TrimSpace(addr))
		if err != nil {
			return false
		}
		parsed = parsed.Unmap()
		for _, prefix := range ranges {
			if prefix.Contains(parsed) {
				return true
			}
		}
		return false
	}
	return index < hops
}

func remoteHost(remoteAddr string) string {
	remoteAddr = strings.TrimSpace(remoteAddr)
	if remoteAddr == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(remoteAddr); err == nil {
		return host
	}
	return strings.Trim(remoteAddr, "[]")
}

func forwardedAddrs(r *http.Request) []string {
	socket := remoteHost(r.RemoteAddr)
	addrs := []string{socket}
	raw := strings.Join(r.Header.Values("X-Forwarded-For"), ",")
	if raw == "" {
		return addrs
	}
	parts := strings.Split(raw, ",")
	for i := len(parts) - 1; i >= 0; i-- {
		addr := strings.TrimSpace(parts[i])
		if addr == "" {
			continue
		}
		addrs = append(addrs, addr)
	}
	return addrs
}

// ClientIP 返回按 trust proxy 解析后的客户端 IP（等同 Express req.ip）。
func (t *trustResolver) ClientIP(r *http.Request) string {
	if r == nil {
		return ""
	}
	addrs := forwardedAddrs(r)
	if len(addrs) == 0 {
		return ""
	}
	if t.isNoop() {
		return addrs[0]
	}
	for i := 0; i < len(addrs)-1; i++ {
		if t.trustAddr(addrs[i], i) {
			continue
		}
		return addrs[i]
	}
	return addrs[len(addrs)-1]
}

// Protocol 返回按 trust proxy 解析后的请求协议（等同 Express req.protocol）。
func (t *trustResolver) Protocol(r *http.Request) string {
	proto := "http"
	if r != nil && r.TLS != nil {
		proto = "https"
	}
	if r == nil {
		return proto
	}
	socket := remoteHost(r.RemoteAddr)
	if t == nil || !t.trustAddr(socket, 0) {
		return proto
	}
	header := r.Header.Get("X-Forwarded-Proto")
	if header == "" {
		return proto
	}
	if idx := strings.IndexByte(header, ','); idx >= 0 {
		header = header[:idx]
	}
	return strings.TrimSpace(header)
}

const trustResolverContextKey = "haven.trust"

func trustFrom(c *gin.Context) *trustResolver {
	if v, ok := c.Get(trustResolverContextKey); ok {
		if r, ok := v.(*trustResolver); ok {
			return r
		}
	}
	return nil
}

func requestClientIP(c *gin.Context) string {
	if r := trustFrom(c); r != nil {
		return r.ClientIP(c.Request)
	}
	if c.Request == nil {
		return ""
	}
	return remoteHost(c.Request.RemoteAddr)
}

func requestProtocol(c *gin.Context) string {
	if r := trustFrom(c); r != nil {
		return r.Protocol(c.Request)
	}
	if c.Request != nil && c.Request.TLS != nil {
		return "https"
	}
	return "http"
}

// ipKeyGenerator 对齐 express-rate-limit 的 IPv6 子网归一化（/56），IPv4 原样返回。
func ipKeyGenerator(ip string) string {
	ip = strings.TrimSpace(ip)
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return ip
	}
	if addr.Is4In6() {
		return addr.Unmap().String()
	}
	if addr.Is6() {
		prefix, err := addr.Prefix(56)
		if err == nil {
			return prefix.Masked().Addr().String()
		}
	}
	return addr.String()
}
