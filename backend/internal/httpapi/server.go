package httpapi

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/zxecsm/haven/backend/internal/config"
	"github.com/zxecsm/haven/backend/internal/httpapi/openapi"
)

// Deps 是构建 HTTP 引擎所需依赖。
type Deps struct {
	Env    config.Env
	Paths  config.Paths
	Config *config.Store
	Logger *zap.Logger
	Web    http.Handler
}

// New 组装 Gin 引擎并注册全部路由。
func New(deps Deps) *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	engine := gin.New()
	engine.HandleMethodNotAllowed = true
	engine.RedirectTrailingSlash = false
	engine.RemoveExtraSlash = false
	engine.MaxMultipartMemory = 0 // 不使用会缓存整表单的 ParseMultipartForm

	configureTrustProxy(engine, deps.Env.TrustProxy)

	engine.Use(
		RequestIDMiddleware(),
		AccessLogMiddleware(deps.Logger),
		RecoveryMiddleware(deps.Logger),
		SecurityHeadersMiddleware(),
		ErrorMiddleware(deps.Logger),
	)

	api := engine.Group("/api")
	registerHealth(api)

	// /api 未匹配路由返回 problem+json
	engine.NoMethod(NotFoundAPIMiddleware())
	engine.NoRoute(func(c *gin.Context) {
		if c.Request.URL.Path == "/api" || strings.HasPrefix(c.Request.URL.Path, "/api/") {
			NotFoundAPIMiddleware()(c)
			return
		}
		if deps.Web != nil {
			deps.Web.ServeHTTP(c.Writer, c.Request)
			return
		}
		c.Status(http.StatusNotFound)
	})
	return engine
}

func configureTrustProxy(engine *gin.Engine, value string) {
	hops, list := config.TrustProxyMode(value)
	if len(list) > 0 {
		_ = engine.SetTrustedProxies(list)
		return
	}
	if hops > 0 {
		// 信任全部直连代理；精确的跳数解析在阶段 1 的中间件中实现
		_ = engine.SetTrustedProxies([]string{"0.0.0.0/0", "::/0"})
		return
	}
	_ = engine.SetTrustedProxies(nil)
	engine.ForwardedByClientIP = false
}

func registerHealth(api *gin.RouterGroup) {
	api.GET("/health", func(c *gin.Context) {
		c.JSON(http.StatusOK, openapi.HealthResponse{
			Status: "ok",
			Time:   nowMs(),
		})
	})
}
