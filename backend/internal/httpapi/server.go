package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/zxecsm/haven/backend/internal/config"
	"github.com/zxecsm/haven/backend/internal/db"
	"github.com/zxecsm/haven/backend/internal/httpapi/openapi"
	"github.com/zxecsm/haven/backend/internal/library"
)

// Deps 是构建 HTTP 引擎所需依赖。
type Deps struct {
	Env           config.Env
	Paths         config.Paths
	Config        *config.Store
	Logger        *zap.Logger
	Web           http.Handler
	BackgroundCtx context.Context

	// 以下为阶段 1 业务依赖；全部零值安全（未提供时使用安全默认/空实现）。
	DB      *db.DB
	Library *library.Service

	PushToUser              func(userID, topic string, data any)
	PushToUsers             func(userIDs []string, topic string, data any)
	PushToUserExceptSession func(userID, topic string, data any, exceptSessionID string)

	CloseAllSessionConnections func(sessionID, reason string)
	CloseAllUserConnections    func(userID, reason string)
	CloseOtherUserConnections  func(userID, exceptSessionID, reason string)

	FriendIDs func(ctx context.Context, userID string) ([]string, error)
}

type serverState struct {
	deps                       Deps
	env                        config.Env
	paths                      config.Paths
	config                     *config.Store
	logger                     *zap.Logger
	db                         *db.DB
	lib                        *library.Service
	trust                      *trustResolver
	session                    *sessionService
	accountGuard               *accountGuard
	shareGuard                 *accountGuard
	captcha                    *captchaService
	passwordless               *passwordlessService
	apiLimiter                 *memoryRateLimiter
	loginLimiter               *memoryRateLimiter
	captchaLimiter             *memoryRateLimiter
	statusLimiter              *memoryRateLimiter
	passwordlessRequestLimiter *memoryRateLimiter
	subsonicIPLimiter          *memoryRateLimiter
	subsonicAnonCoverLimiter   *memoryRateLimiter
	subsonicUserLimiter        *memoryRateLimiter
	subsonicStreamGate         *streamConcurrencyGate
	subsonicAuth               *subsonicAuthTracker
	realtime                   *realtimeHub
	fileEvents                 *fileChangeNotifier
	fileContentLocks           keyedMutex
	fileContentGate            sync.RWMutex
	searchLocks                keyedMutex
}

func newServerState(deps Deps) *serverState {
	if deps.Logger == nil {
		deps.Logger = zap.NewNop()
	}
	if deps.Config == nil {
		if store, err := config.NewStore(deps.Paths, deps.Env); err == nil {
			deps.Config = store
		}
	}
	if deps.Library == nil && deps.DB != nil {
		deps.Library = &library.Service{DB: deps.DB, Paths: deps.Paths, Config: deps.Config}
	}
	if deps.Library != nil && deps.Library.Config == nil && deps.Config != nil {
		deps.Library.Config = deps.Config
	}
	trustValue := deps.Env.TrustProxy
	if deps.Config != nil {
		if v := deps.Config.Get().Runtime.TrustProxy; v != "" {
			trustValue = v
		}
	}
	state := &serverState{
		deps:   deps,
		env:    deps.Env,
		paths:  deps.Paths,
		config: deps.Config,
		logger: deps.Logger,
		db:     deps.DB,
		lib:    deps.Library,
		trust:  newTrustResolver(trustValue),
	}
	state.realtime = newRealtimeHub(state)
	state.fileEvents = newFileChangeNotifier(func(userID string, data any) {
		state.pushToUser(userID, "files", data)
	}, getFilesRevision)
	state.session = &sessionService{state: state}
	state.accountGuard = newAccountGuard()
	state.shareGuard = newShareGuard()
	state.captcha = newCaptchaService()
	state.passwordless = newPasswordlessService(state)

	state.apiLimiter = newMemoryRateLimiter(func() rateLimitConfig {
		cfg := state.config.Get()
		return rateLimitConfig{
			limit:    cfg.RateLimits.APIPerMinute,
			windowMs: 60_000,
			detail:   "请求过于频繁，请稍后再试",
		}
	}, func(c *gin.Context) string {
		return ipKeyGenerator(requestClientIP(c))
	}, false)

	state.subsonicIPLimiter = newMemoryRateLimiter(func() rateLimitConfig {
		cfg := state.config.Get()
		return rateLimitConfig{
			limit:    cfg.RateLimits.SubsonicPerIPPerMinute,
			windowMs: 60_000,
			detail:   "Subsonic 请求过于频繁，请稍后再试",
		}
	}, func(c *gin.Context) string {
		return ipKeyGenerator(requestClientIP(c))
	}, false)

	state.subsonicAnonCoverLimiter = newMemoryRateLimiter(func() rateLimitConfig {
		cfg := state.config.Get()
		return rateLimitConfig{
			limit:    cfg.RateLimits.SubsonicAnonymousCoverPerMinute,
			windowMs: 60_000,
			detail:   "封面请求过于频繁，请稍后再试",
		}
	}, func(c *gin.Context) string {
		return ipKeyGenerator(requestClientIP(c))
	}, false)

	state.subsonicUserLimiter = newMemoryRateLimiter(func() rateLimitConfig {
		cfg := state.config.Get()
		return rateLimitConfig{
			limit:    cfg.RateLimits.SubsonicAuthenticatedPerMinute,
			windowMs: 60_000,
			detail:   "Subsonic 请求过于频繁，请稍后再试",
		}
	}, func(c *gin.Context) string { return "" }, false)
	state.subsonicStreamGate = newStreamConcurrencyGate()
	state.subsonicAuth = newSubsonicAuthTracker()

	state.loginLimiter = newMemoryRateLimiter(func() rateLimitConfig {
		sec := state.config.Get().Security
		return rateLimitConfig{
			limit:          sec.LoginMaxAttempts,
			windowMs:       int64(sec.LoginWindowMinutes) * 60_000,
			detail:         "登录尝试过于频繁，请稍后再试",
			skipSuccessful: true,
			recreateKey:    fmt.Sprintf("%d:%d", sec.LoginWindowMinutes, sec.LoginMaxAttempts),
		}
	}, func(c *gin.Context) string {
		return ipKeyGenerator(requestClientIP(c))
	}, true)

	state.captchaLimiter = newMemoryRateLimiter(func() rateLimitConfig {
		cfg := state.config.Get()
		return rateLimitConfig{
			limit:    cfg.RateLimits.AuthCaptchaPerMinute,
			windowMs: 60_000,
			detail:   "验证码获取过于频繁，请稍后再试",
		}
	}, func(c *gin.Context) string {
		return ipKeyGenerator(requestClientIP(c))
	}, false)

	state.statusLimiter = newMemoryRateLimiter(func() rateLimitConfig {
		cfg := state.config.Get()
		return rateLimitConfig{
			limit:          cfg.RateLimits.AuthPasswordlessPerMinute,
			windowMs:       60_000,
			detail:         "免密登录请求尝试次数过多，请稍后再试",
			skipSuccessful: true,
		}
	}, passwordlessStatusKey, false)
	// 免密登录请求按 IP 计数所有尝试（含成功），避免成功响应不计入限额而被用来枚举账号/批量推送。
	state.passwordlessRequestLimiter = newMemoryRateLimiter(func() rateLimitConfig {
		cfg := state.config.Get()
		return rateLimitConfig{
			limit:    cfg.RateLimits.AuthPasswordlessPerMinute,
			windowMs: 60_000,
			detail:   "免密登录请求过于频繁，请稍后再试",
		}
	}, func(c *gin.Context) string {
		return ipKeyGenerator(requestClientIP(c))
	}, false)
	return state
}

func apiPathLimiter(limiter *memoryRateLimiter) gin.HandlerFunc {
	mw := limiter.Middleware()
	return func(c *gin.Context) {
		if c.Request == nil || !pathIsAPI(c.Request.URL.Path) {
			return
		}
		// 公开 API 使用管理后台配置的独立限流器，不再叠加全局兜底限流。
		if publicAPITokenPath(c.Request.URL.Path) {
			return
		}
		mw(c)
	}
}

// New 组装 Gin 引擎并注册全部路由。
func New(deps Deps) *gin.Engine {
	engine, _ := newEngine(deps)
	return engine
}

func newEngine(deps Deps) (*gin.Engine, *serverState) {
	state := newServerState(deps)
	if deps.Logger == nil {
		deps.Logger = state.logger
	}

	gin.SetMode(gin.ReleaseMode)
	engine := gin.New()
	engine.HandleMethodNotAllowed = false
	// 兼容旧版 Express 行为：集合根路径带尾斜杠时自动重定向到无斜杠形式。
	engine.RedirectTrailingSlash = true
	engine.RemoveExtraSlash = false
	engine.MaxMultipartMemory = 0 // 不使用会缓存整表单的 ParseMultipartForm

	engine.Use(
		RequestIDMiddleware(),
		AccessLogMiddleware(deps.Logger),
		TrustMiddleware(state.trust),
		RequestMetricsMiddleware(),
		SecurityHeadersMiddleware(),
		CompressionMiddleware(),
		RecoveryMiddleware(deps.Logger),
		ErrorMiddleware(deps.Logger),
		BodyParserMiddleware(),
		state.session.attachUser(),
		apiPathLimiter(state.apiLimiter),
		VerifyOriginMiddleware(),
		state.tokenPolicyMiddleware(),
		PublicAPIHeadersMiddleware(),
	)

	state.registerRealtimeRoutes(engine)
	if state.db != nil && state.config != nil {
		state.registerTerminalWS(engine)
	}

	api := engine.Group("/api")
	registerHealth(api)
	if state.db != nil && state.config != nil {
		state.initTaskManager()
		state.registerAuthRoutes(api)
		state.registerUserRoutes(api)
		state.registerSystemRoutes(api)
		state.registerNoteRoutes(api)
		state.registerNotebookRoutes(api)
		state.registerClipboardRoutes(api)
		state.registerReminderRoutes(api)
		state.registerBookmarkRoutes(api)
		state.registerBookmarkGroupRoutes(api)
		state.registerSearchRoutes(api)
		state.registerChatRoutes(api)
		state.registerShareRoutes(api)
		state.registerPublicShareRoutes(api)
		state.registerImageRoutes(api)
		state.registerWallpaperRoutes(api)
		state.registerMusicRoutes(api)
		state.registerAdminConfigRoutes(api)
		state.registerNotificationRoutes(api)
		state.registerNotifyReceiveRoutes(api.Group("/s"))
		state.registerPublicAPIRoutes(api)
		state.registerTaskRoutes(api)
		state.registerUploadRoutes(api)
		state.registerLibraryRoutes(api)
		state.registerFileRoutes(api)
		state.registerSSHRoutes(api)
		state.registerPublicImageRoute(engine)
		state.registerSubsonicRoutes(engine)
		state.initPresenceNotifications()
	}
	if deps.BackgroundCtx != nil && state.db != nil && state.config != nil {
		state.startReminderScheduler(deps.BackgroundCtx)
		state.startBackgroundMaintenance(deps.BackgroundCtx)
		// 每 5 秒采样一次请求指标，供管理后台曲线图使用（对齐旧版）。
		go func() {
			ticker := time.NewTicker(5 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-deps.BackgroundCtx.Done():
					return
				case <-ticker.C:
					ensureAdminMetricSample(state)
				}
			}
		}()
	}
	if deps.BackgroundCtx != nil {
		go func() {
			<-deps.BackgroundCtx.Done()
			state.shutdownRealtime("shutdown")
		}()
	}

	engine.NoRoute(func(c *gin.Context) {
		if c.Request != nil && pathIsAPI(c.Request.URL.Path) {
			NotFoundAPIMiddleware()(c)
			return
		}
		if deps.Web != nil {
			deps.Web.ServeHTTP(c.Writer, c.Request)
			return
		}
		c.Status(http.StatusNotFound)
	})
	return engine, state
}

func (s *serverState) registerAuthRoutes(api *gin.RouterGroup) {
	auth := api.Group("/auth")
	auth.GET("/bootstrap", s.handleBootstrap)
	auth.GET("/captcha", s.captchaLimiter.Middleware(), s.handleCaptcha)
	auth.POST("/login", s.loginLimiter.Middleware(), s.handleLogin)
	auth.POST("/register", s.loginLimiter.Middleware(), s.handleRegister)
	auth.POST("/logout", s.handleLogout)
	auth.POST("/passwordless/request", s.passwordlessRequestLimiter.Middleware(), s.handlePasswordlessRequest)
	auth.POST("/passwordless/status", s.statusLimiter.Middleware(), s.handlePasswordlessStatus)
	auth.POST("/passwordless/approve", s.session.requireAuth(), s.handlePasswordlessApprove)
	auth.POST("/passwordless/deny", s.session.requireAuth(), s.handlePasswordlessDeny)
}

func (s *serverState) registerUserRoutes(api *gin.RouterGroup) {
	users := api.Group("/users", s.session.requireAuth())
	users.GET("/me", s.handleMe)
	users.GET("/limits", s.handleLimits)
	users.PATCH("/me", s.handleUpdateProfile)
	users.POST("/password", s.handleChangePassword)
	users.POST("/delete-account", s.handleDeleteAccount)
	users.POST("/2fa/setup", s.handleTwoFactorSetup)
	users.POST("/2fa/enable", s.handleTwoFactorEnable)
	users.POST("/2fa/disable", s.handleTwoFactorDisable)
	users.GET("/2fa/recovery-codes", s.handleTwoFactorRecoveryCodes)
	users.POST("/2fa/recovery-codes/regenerate", s.handleTwoFactorRegenerateRecoveryCodes)
	users.GET("/sessions", s.handleListSessions)
	users.DELETE("/sessions/batch", s.handleRevokeSessionsBatch)
	users.DELETE("/sessions", s.handleRevokeSessions)
	users.DELETE("/sessions/:id", s.handleRevokeSession)
	users.GET("/tokens", s.handleListAPITokens)
	users.POST("/tokens", s.handleCreateAPIToken)
	users.DELETE("/tokens/batch", s.handleRevokeAPITokensBatch)
	users.DELETE("/tokens", s.handleRevokeAllAPITokens)
	users.DELETE("/tokens/:id", s.handleRevokeAPIToken)
	users.POST("/avatar", s.handleUploadAvatar)
	users.DELETE("/avatar", s.handleRemoveAvatar)
	users.GET("/avatar/:userId", s.handleGetAvatar)
}

func (s *serverState) registerSystemRoutes(api *gin.RouterGroup) {
	system := api.Group("/system", s.session.requireAuth())
	system.GET("/settings", s.handleGetSystemSettings)
	system.PATCH("/settings", s.handlePatchSystemSettings)
}

func registerHealth(api *gin.RouterGroup) {
	api.GET("/health", func(c *gin.Context) {
		c.JSON(http.StatusOK, openapi.HealthResponse{
			Status: "ok",
			Time:   nowMs(),
		})
	})
}
