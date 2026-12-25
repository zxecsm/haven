package httpapi

import (
	"context"
	"math"
	"net/http"
	"os"
	"runtime"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/zxecsm/haven/backend/internal/apperr"
	"github.com/zxecsm/haven/backend/internal/utils/console"
)

const adminRestartCooldownMs int64 = 30_000

var adminProcessStartedAt = time.Now().UnixMilli()

var restartState = struct {
	mu            sync.Mutex
	handler       func()
	lastRequestAt int64
}{}

// SetRestartHandler 注册进程重启回调（由 cmd/haven 在启动时注册）。
// 与旧 runtime/restart.ts 一致，同时会清空冷却计时，方便测试替换处理器。
func SetRestartHandler(fn func()) {
	restartState.mu.Lock()
	restartState.handler = fn
	restartState.lastRequestAt = 0
	restartState.mu.Unlock()
}

// RegisterRestartHandler 是 SetRestartHandler 的别名。
func RegisterRestartHandler(fn func()) { SetRestartHandler(fn) }

// RestartAvailable 表示当前的部署环境是否允许页面重启（已注册处理器且开启）。
func RestartAvailable() bool {
	restartState.mu.Lock()
	defer restartState.mu.Unlock()
	return restartState.handler != nil
}

// ResetRestartStateForTest 清空重启处理器与冷却状态（仅测试使用）。
func ResetRestartStateForTest() {
	SetRestartHandler(nil)
}

func (s *serverState) restartAvailable() bool {
	return s.env.AllowRestart && RestartAvailable()
}

func (s *serverState) requestRestart(actorID string) error {
	if !s.restartAvailable() {
		return apperr.Forbidden("当前部署未开启页面重启，请手动重启服务")
	}
	restartState.mu.Lock()
	handler := restartState.handler
	now := time.Now().UnixMilli()
	if now-restartState.lastRequestAt < adminRestartCooldownMs {
		restartState.mu.Unlock()
		return apperr.Conflict("服务正在重启，请稍后再试")
	}
	restartState.lastRequestAt = now
	restartState.mu.Unlock()

	s.logger.Warn("管理员请求重启服务", zap.String("adminId", actorID))
	if handler != nil {
		handler()
	}
	return nil
}

func (s *serverState) handleAdminRestart(c *gin.Context) {
	user := currentUserFrom(c)
	actorID := ""
	if user != nil {
		actorID = user.ID
	}
	if err := s.requestRestart(actorID); err != nil {
		abortWithError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, struct {
		OK         bool `json:"ok"`
		Restarting bool `json:"restarting"`
	}{OK: true, Restarting: true})
}

type adminRuntimeInfo struct {
	Version        string  `json:"version"`
	GoVersion      string  `json:"goVersion"`
	Env            string  `json:"env"`
	Host           string  `json:"host"`
	Port           int     `json:"port"`
	DataDir        *string `json:"dataDir,omitempty"`
	PublicDir      string  `json:"publicDir"`
	PID            int     `json:"pid"`
	Uptime         int64   `json:"uptime"`
	StartedAt      int64   `json:"startedAt"`
	RestartEnabled bool    `json:"restartEnabled"`
}

func (s *serverState) resolvedEnv() string {
	envName := s.env.NodeEnv
	if envName == "" {
		envName = os.Getenv("NODE_ENV")
	}
	if envName == "" {
		envName = "development"
	}
	return envName
}

func (s *serverState) handleAdminRuntime(c *gin.Context) {
	user := currentUserFrom(c)
	uptime := int64(math.Round(float64(time.Now().UnixMilli()-adminProcessStartedAt) / 1000.0))
	if uptime < 0 {
		uptime = 0
	}
	now := time.Now().UnixMilli()
	out := adminRuntimeInfo{
		Version:        console.Version,
		GoVersion:      runtime.Version(),
		Env:            s.resolvedEnv(),
		Host:           s.env.Host,
		Port:           s.env.Port,
		PublicDir:      s.env.PublicDir,
		PID:            os.Getpid(),
		Uptime:         uptime,
		StartedAt:      now - uptime*1000,
		RestartEnabled: s.restartAvailable(),
	}
	if isSuperadminUser(user) {
		dataDir := s.env.DataDir
		if dataDir == "" {
			dataDir = s.paths.DataDir
		}
		out.DataDir = &dataDir
	}
	c.JSON(http.StatusOK, out)
}

func (s *serverState) handleAdminVacuum(c *gin.Context) {
	ctx := c.Request.Context()
	walFile := s.paths.DBFile + "-wal"
	fileBytes := func(path string) int64 {
		info, err := os.Stat(path)
		if err != nil {
			return 0
		}
		return info.Size()
	}
	beforeBytes := fileBytes(s.paths.DBFile) + fileBytes(walFile)
	started := time.Now()
	// 先合并 WAL，VACUUM 前后各截断一次，尽量释放磁盘空间
	_, _ = s.db.SQL.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)")
	if _, err := s.db.SQL.ExecContext(ctx, "VACUUM"); err != nil {
		abortWithError(c, err)
		return
	}
	_, _ = s.db.SQL.ExecContext(ctx, "PRAGMA optimize")
	_, _ = s.db.SQL.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)")
	afterBytes := fileBytes(s.paths.DBFile) + fileBytes(walFile)
	freedBytes := beforeBytes - afterBytes
	if freedBytes < 0 {
		freedBytes = 0
	}
	durationMs := time.Since(started).Milliseconds()
	user := currentUserFrom(c)
	actorID := ""
	if user != nil {
		actorID = user.ID
	}
	s.logger.Info("数据库 VACUUM 完成",
		zap.String("adminId", actorID),
		zap.Int64("freedBytes", freedBytes),
		zap.Int64("durationMs", durationMs),
	)
	c.JSON(http.StatusOK, struct {
		BeforeBytes int64 `json:"beforeBytes"`
		AfterBytes  int64 `json:"afterBytes"`
		FreedBytes  int64 `json:"freedBytes"`
		DurationMs  int64 `json:"durationMs"`
	}{
		BeforeBytes: beforeBytes,
		AfterBytes:  afterBytes,
		FreedBytes:  freedBytes,
		DurationMs:  durationMs,
	})
}

// ShutdownHook 是优雅关闭钩子（供实时 hub / SSH / 任务等模块注册）。
type ShutdownHook struct {
	Name string
	Fn   func(context.Context)
}

var shutdownHooks = struct {
	mu    sync.Mutex
	hooks []ShutdownHook
}{}

// RegisterShutdownHook 注册优雅关闭钩子；按名称去重覆盖。
func RegisterShutdownHook(name string, fn func(context.Context)) {
	if name == "" || fn == nil {
		return
	}
	shutdownHooks.mu.Lock()
	defer shutdownHooks.mu.Unlock()
	for i := range shutdownHooks.hooks {
		if shutdownHooks.hooks[i].Name == name {
			shutdownHooks.hooks[i].Fn = fn
			return
		}
	}
	shutdownHooks.hooks = append(shutdownHooks.hooks, ShutdownHook{Name: name, Fn: fn})
}

// RunShutdownHooks 依次执行已注册的关闭钩子。
func RunShutdownHooks(ctx context.Context) {
	shutdownHooks.mu.Lock()
	hooks := append([]ShutdownHook(nil), shutdownHooks.hooks...)
	shutdownHooks.mu.Unlock()
	for _, hook := range hooks {
		hook.Fn(ctx)
	}
}

// ShutdownActiveServers 停止所有已创建服务实例上的后台任务与长连接（优雅关闭使用）。
func ShutdownActiveServers(ctx context.Context, timeoutMs int) bool {
	ok := true
	taskManagerRegistry.Range(func(key, _ any) bool {
		state, isState := key.(*serverState)
		if !isState || state == nil {
			return true
		}
		state.shutdownRealtime("shutdown")
		state.shutdownSSH("shutdown")
		state.shutdownNotificationForwards()
		if !state.shutdownTasks(timeoutMs) {
			ok = false
		}
		return true
	})
	return ok
}

var adminRoutesRegistered sync.Map

// registerAdminRoutes 供 server.go 可选调用；与 registerAdminConfigRoutes 共用幂等保护，
// 无论调用哪一个（或两者都调用）都只会注册一次全部 /api/admin 路由。
func (s *serverState) registerAdminRoutes(api *gin.RouterGroup) {
	s.registerAllAdminRoutes(api)
}

func (s *serverState) registerAllAdminRoutes(api *gin.RouterGroup) {
	if _, loaded := adminRoutesRegistered.LoadOrStore(s, struct{}{}); loaded {
		return
	}
	admin := api.Group("/admin", s.session.requireAuth(), s.session.requireAdmin())
	admin.Use(RequestMetricsMiddleware())

	s.registerAdminConfigCore(admin)
	admin.GET("/overview", s.handleAdminOverview)
	admin.GET("/runtime", s.handleAdminRuntime)
	admin.GET("/metrics", s.handleAdminMetrics)
	admin.GET("/resources", s.handleAdminResources)
	admin.POST("/vacuum", s.session.requireSuperadmin(), s.handleAdminVacuum)
	admin.POST("/server/restart", s.session.requireSuperadmin(), s.handleAdminRestart)
	admin.POST("/secret-key/rotate", s.session.requireSuperadmin(), s.handleAdminRotateSecretKey)

	logs := admin.Group("/logs")
	logs.GET("", s.handleAdminLogs)
	logs.GET("/stats", s.handleAdminLogStats)

	users := admin.Group("/users")
	users.GET("", s.handleAdminListUsers)
	users.POST("", s.handleAdminCreateUser)
	users.POST("/batch", s.handleAdminBatchUsers)
	users.PATCH("/:id/status", s.handleAdminSetUserStatus)
	users.PATCH("/:id/role", s.handleAdminSetUserRole)
	users.POST("/:id/transfer-superadmin", s.handleAdminTransferSuperadmin)
	users.POST("/:id/password", s.handleAdminResetUserPassword)
	users.POST("/:id/2fa/reset", s.handleAdminResetUserTwoFactor)
	users.GET("/:id/sessions", s.handleAdminListUserSessions)
	users.DELETE("/:id/sessions", s.handleAdminRevokeUserSessions)
	users.DELETE("/:id/sessions/:sessionId", s.handleAdminRevokeUserSession)
	users.DELETE("/:id", s.handleAdminDeleteUser)
}
