package httpapi_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"go.uber.org/zap"

	"github.com/zxecsm/haven/backend/internal/config"
	"github.com/zxecsm/haven/backend/internal/httpapi"
)

// BenchmarkHealth 测量健康检查最小请求开销（含中间件）。
func BenchmarkHealth(b *testing.B) {
	paths := config.NewPaths(b.TempDir())
	_ = paths.Ensure()
	env := config.Env{LogLevel: "silent", CookieSecure: "auto", TrustProxy: "off"}
	store, _ := config.NewStore(paths, env)
	engine := httpapi.New(httpapi.Deps{
		Env:    env,
		Paths:  paths,
		Config: store,
		Logger: zap.NewNop(),
	})
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("status = %d", rec.Code)
		}
	}
}
