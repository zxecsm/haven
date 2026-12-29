package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

type sshConnectConfig struct {
	UserID       string
	Host         string // 实际连接地址（可能是解析后的 IP）
	OriginalHost string // 用于 TOFU 指纹记录的原始主机名
	Port         int
	Username     string
	AuthType     string
	Password     string
	PrivateKey   string
	Passphrase   string
	Timeout      time.Duration
	// RememberHostKey 为 true 时首次连接会记录主机指纹（TOFU）；
	// 未保存配置的临时测试连接只校验已有指纹，不新增记录。
	RememberHostKey bool
}

type sshConnection struct {
	client        *ssh.Client
	stopKeepalive func()
	closeOnce     sync.Once
}

func (c *sshConnection) Close() {
	if c == nil {
		return
	}
	c.closeOnce.Do(func() {
		if c.stopKeepalive != nil {
			c.stopKeepalive()
		}
		if c.client != nil {
			_ = c.client.Close()
		}
	})
}

func (s *serverState) sshConnectionForHostRow(userID string, row *sshHostRow) (*sshConnectConfig, error) {
	sec, err := s.sshDecryptSecretValue(row.Secret)
	if err != nil {
		return nil, err
	}
	cfg := &sshConnectConfig{
		UserID:          userID,
		Host:            row.Host,
		OriginalHost:    row.Host,
		Port:            row.Port,
		Username:        row.Username,
		AuthType:        row.AuthType,
		Timeout:         time.Duration(s.sshSettings().ConnectTimeoutSeconds) * time.Second,
		RememberHostKey: true,
	}
	if row.AuthType == "password" {
		if sec.Password == "" {
			return nil, apperr.BadRequest("当前为密码登录，但该主机还没有保存密码")
		}
		cfg.Password = sec.Password
		return cfg, nil
	}
	if sec.PrivateKey == "" {
		return nil, apperr.BadRequest("当前为密钥登录，但该主机还没有保存私钥")
	}
	cfg.PrivateKey = sec.PrivateKey
	cfg.Passphrase = sec.Passphrase
	return cfg, nil
}

// sshConnectionForUser 返回未做 DNS 解析的连接配置（内部/测试用）。
func (s *serverState) sshConnectionForUser(ctx context.Context, userID, hostID string) (*sshConnectConfig, error) {
	row, err := sshHostFindOwned(ctx, s.db.SQL, userID, hostID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, apperr.NotFound("SSH 配置不存在")
	}
	return s.sshConnectionForHostRow(userID, row)
}

func (s *serverState) sshAllowPrivateFor(ctx context.Context, userID string) bool {
	if s.db == nil {
		return false
	}
	row, err := s.db.Users.FindByID(ctx, userID)
	if err != nil || row == nil {
		return false
	}
	return row.IsSuperadmin == 1 || row.Role == "superadmin"
}

func (s *serverState) sshResolveHostAddress(ctx context.Context, host string, allowPrivate bool) (string, error) {
	trimmed := bmkStripIP(host)
	if trimmed == "" {
		return "", apperr.BadRequest("目标地址无法解析")
	}
	if ip := bmkNumericHostIP(trimmed); ip != nil {
		if !allowPrivate && bmkIsBlockedIP(ip) {
			return "", apperr.BadRequest("目标地址不允许访问")
		}
		return ip.String(), nil
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupIPAddr(lookupCtx, trimmed)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(lookupCtx.Err(), context.DeadlineExceeded) {
			return "", apperr.BadRequest("域名解析失败，请稍后重试")
		}
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return "", apperr.BadRequest("域名解析失败，请稍后重试")
		}
		return "", apperr.BadRequest("无法解析目标域名")
	}
	if len(ips) == 0 {
		return "", apperr.BadRequest("目标地址无法解析")
	}
	for _, item := range ips {
		if !allowPrivate && bmkIsBlockedIP(item.IP) {
			return "", apperr.BadRequest("目标地址不允许访问")
		}
	}
	return ips[0].IP.String(), nil
}

func (s *serverState) sshResolveConnectConfig(ctx context.Context, userID, hostID string) (*sshConnectConfig, error) {
	row, err := sshHostFindOwned(ctx, s.db.SQL, userID, hostID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, apperr.NotFound("SSH 配置不存在")
	}
	cfg, err := s.sshConnectionForHostRow(userID, row)
	if err != nil {
		return nil, err
	}
	allowPrivate := s.sshAllowPrivateFor(ctx, userID)
	address, err := s.sshResolveHostAddress(ctx, row.Host, allowPrivate)
	if err != nil {
		return nil, err
	}
	cfg.Host = address
	return cfg, nil
}

func (s *serverState) sshKnownHostVerifier(userID, host string, port int, remember bool) ssh.HostKeyCallback {
	hostKey := strings.ToLower(noteTrimSpace(host))
	return func(_ string, _ net.Addr, key ssh.PublicKey) error {
		sum := sha256.Sum256(key.Marshal())
		fingerprint := hex.EncodeToString(sum[:])
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		known, err := sshKnownHostFind(ctx, s.db.SQL, userID, hostKey, port)
		if err != nil {
			return err
		}
		if known == nil {
			if !remember {
				return nil
			}
			if err := sshKnownHostCreate(ctx, s.db.SQL, userID, hostKey, port, fingerprint, timeutil.NowMs()); err != nil {
				return err
			}
			stored, err := sshKnownHostFind(ctx, s.db.SQL, userID, hostKey, port)
			if err != nil {
				return err
			}
			if stored == nil {
				return nil
			}
			if stored.Fingerprint != fingerprint {
				return errors.New("主机密钥指纹不匹配")
			}
			return nil
		}
		if known.Fingerprint != fingerprint {
			return errors.New("主机密钥指纹不匹配")
		}
		return nil
	}
}

func sshAuthMethods(cfg *sshConnectConfig) ([]ssh.AuthMethod, error) {
	if cfg.AuthType == "password" {
		if cfg.Password == "" {
			return nil, apperr.BadRequest("当前为密码登录，但该主机还没有保存密码")
		}
		return []ssh.AuthMethod{ssh.Password(cfg.Password)}, nil
	}
	if cfg.PrivateKey == "" {
		return nil, apperr.BadRequest("当前为密钥登录，但该主机还没有保存私钥")
	}
	var (
		signer ssh.Signer
		err    error
	)
	if cfg.Passphrase != "" {
		signer, err = ssh.ParsePrivateKeyWithPassphrase([]byte(cfg.PrivateKey), []byte(cfg.Passphrase))
	} else {
		signer, err = ssh.ParsePrivateKey([]byte(cfg.PrivateKey))
	}
	if err != nil {
		return nil, err
	}
	return []ssh.AuthMethod{ssh.PublicKeys(signer)}, nil
}

const (
	sshKeepaliveInterval    = 15 * time.Second
	sshKeepaliveTimeout     = 10 * time.Second
	sshKeepaliveMaxFailures = 3
)

// sshKeepaliveOnce 发送一次 keepalive 并等待回复。
// keepalive@openssh.com 是 OpenSSH 的私有请求，OpenSSH/Dropbear 等
// 服务端通常会以 REQUEST_FAILURE 拒绝；只要收到任何回复（err == nil），
// 就说明 SSH 传输层仍然存活，不能把 ok == false 当作断线。
func sshKeepaliveOnce(client *ssh.Client, timeout time.Duration) bool {
	replied := make(chan error, 1)
	go func() {
		_, _, err := client.SendRequest("keepalive@openssh.com", true, nil)
		replied <- err
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case err := <-replied:
		return err == nil
	case <-timer.C:
		return false
	}
}

func sshStartKeepalive(client *ssh.Client) func() {
	return sshStartKeepaliveWithOptions(client, sshKeepaliveInterval, sshKeepaliveTimeout, sshKeepaliveMaxFailures)
}

func sshStartKeepaliveWithOptions(client *ssh.Client, interval, timeout time.Duration, maxFailures int) func() {
	if interval <= 0 || maxFailures <= 0 {
		return func() {}
	}
	if timeout <= 0 || timeout >= interval {
		timeout = interval
	}
	done := make(chan struct{})
	var once sync.Once
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		failures := 0
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if sshKeepaliveOnce(client, timeout) {
					failures = 0
					continue
				}
				failures++
				if failures >= maxFailures {
					_ = client.Close()
					return
				}
			}
		}
	}()
	return func() {
		once.Do(func() { close(done) })
	}
}

func (s *serverState) sshDial(ctx context.Context, cfg *sshConnectConfig, timeout time.Duration) (*sshConnection, error) {
	if timeout <= 0 {
		timeout = cfg.Timeout
	}
	if timeout <= 0 {
		timeout = time.Duration(s.sshSettings().ConnectTimeoutSeconds) * time.Second
	}
	auth, err := sshAuthMethods(cfg)
	if err != nil {
		return nil, err
	}
	hostKeyCallback := s.sshKnownHostVerifier(cfg.UserID, cfg.OriginalHost, cfg.Port, cfg.RememberHostKey)
	clientCfg := &ssh.ClientConfig{
		User:            cfg.Username,
		Auth:            auth,
		HostKeyCallback: hostKeyCallback,
		Timeout:         timeout,
	}
	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	dialer := &net.Dialer{Timeout: timeout}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(timeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	_ = conn.SetDeadline(deadline)
	sshConn, chans, reqs, err := ssh.NewClientConn(conn, addr, clientCfg)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	client := ssh.NewClient(sshConn, chans, reqs)
	sshCfg := s.sshSettings()
	keepaliveInterval := time.Duration(sshCfg.KeepaliveIntervalSeconds) * time.Second
	keepaliveTimeout := time.Duration(sshCfg.KeepaliveTimeoutSeconds) * time.Second
	return &sshConnection{
		client:        client,
		stopKeepalive: sshStartKeepaliveWithOptions(client, keepaliveInterval, keepaliveTimeout, sshKeepaliveMaxFailures),
	}, nil
}

func sshTestConnection(ctx context.Context, s *serverState, cfg *sshConnectConfig) error {
	sshCfg := s.sshSettings()
	testCtx, cancel := context.WithTimeout(ctx, time.Duration(sshCfg.TestTimeoutSeconds)*time.Second)
	defer cancel()
	conn, err := s.sshDial(testCtx, cfg, time.Duration(sshCfg.ConnectTimeoutSeconds)*time.Second)
	if err != nil {
		if errors.Is(testCtx.Err(), context.DeadlineExceeded) {
			return apperr.BadRequest("连接失败：连接超时")
		}
		var appErr *apperr.Error
		if errors.As(err, &appErr) {
			return apperr.BadRequest("连接失败：" + appErr.Error())
		}
		mapped := bmkMapNetworkError(err)
		if mapped != nil {
			if m, ok := mapped.(*apperr.Error); ok {
				return apperr.BadRequest("连接失败：" + m.Error())
			}
		}
		return apperr.BadRequest(fmt.Sprintf("连接失败：%s", err.Error()))
	}
	conn.Close()
	return nil
}

func (s *serverState) sshTestHost(ctx context.Context, userID, hostID string) error {
	cfg, err := s.sshResolveConnectConfig(ctx, userID, hostID)
	if err != nil {
		return err
	}
	return sshTestConnection(ctx, s, cfg)
}

func (s *serverState) sshTestInput(ctx context.Context, userID string, p *sshHostPayload) error {
	fields, sec, err := s.sshParseHostFieldsFromPayload(p, true)
	if err != nil {
		return err
	}
	normalized := sshNormalizeSecret(sec)
	if err := sshAssertActiveCredential(fields.AuthType, normalized); err != nil {
		return err
	}
	allowPrivate := s.sshAllowPrivateFor(ctx, userID)
	address, err := s.sshResolveHostAddress(ctx, fields.Host, allowPrivate)
	if err != nil {
		return err
	}
	cfg := &sshConnectConfig{
		UserID: userID, Host: address, OriginalHost: fields.Host, Port: fields.Port,
		Username: fields.Username, AuthType: fields.AuthType,
		Timeout: time.Duration(s.sshSettings().ConnectTimeoutSeconds) * time.Second,
	}
	if fields.AuthType == "password" {
		cfg.Password = normalized.Password
	} else {
		cfg.PrivateKey = normalized.PrivateKey
		cfg.Passphrase = normalized.Passphrase
	}
	return sshTestConnection(ctx, s, cfg)
}
