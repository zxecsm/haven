// Haven 后端入口：单个静态二进制，内嵌前端产物。
package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"go.uber.org/zap"

	"github.com/zxecsm/haven/backend/internal/config"
	"github.com/zxecsm/haven/backend/internal/db"
	"github.com/zxecsm/haven/backend/internal/httpapi"
	"github.com/zxecsm/haven/backend/internal/library"
	"github.com/zxecsm/haven/backend/internal/logging"
	"github.com/zxecsm/haven/backend/internal/utils/batch"
	"github.com/zxecsm/haven/backend/internal/utils/console"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
	"github.com/zxecsm/haven/backend/internal/web"
)

const version = "1.0.0"

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	command := "serve"
	if len(args) > 0 {
		command = args[0]
	}
	switch command {
	case "serve":
		return serve()
	case "healthcheck":
		return healthcheck()
	case "version", "--version", "-v":
		fmt.Println("haven", version)
		return 0
	case "seed-demo", "set-superadmin":
		fmt.Fprintf(os.Stderr, "子命令 %s 将在后续阶段实现（见 docs/go-migration-progress.md）\n", command)
		return 2
	default:
		fmt.Fprintf(os.Stderr, "用法: haven [serve|healthcheck|version|seed-demo|set-superadmin]\n未知子命令: %s\n", command)
		return 2
	}
}

func purgeExpiredSessions(ctx context.Context, d *db.DB, store *config.Store) {
	now := timeutil.NowMs()
	maxLifetime := int64(store.Get().Sessions.MaxLifetimeDays) * 24 * 60 * 60 * 1000
	_, _ = d.Sessions.PurgeExpired(ctx, now)
	_, _ = d.Sessions.PurgeOlderThan(ctx, now-maxLifetime)
}

func serve() int {
	env := config.LoadEnv()
	paths := config.NewPaths(env.DataDir)
	if err := paths.Ensure(); err != nil {
		fmt.Fprintf(os.Stderr, "初始化数据目录失败: %v\n", err)
		return 1
	}
	store, err := config.NewStore(paths, env)
	if err != nil {
		fmt.Fprintf(os.Stderr, "加载配置失败: %v\n", err)
		return 1
	}
	startupCfg := store.Get()
	logger, closeLogs, err := logging.New(logging.Options{
		Level:         startupCfg.Runtime.LogLevel,
		LogDir:        paths.LogsDir,
		ToConsole:     true,
		ToFile:        true,
		MaxFileMb:     startupCfg.Logs.MaxFileMb,
		RetentionDays: startupCfg.Logs.RetentionDays,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "初始化日志失败: %v\n", err)
		return 1
	}
	defer closeLogs()
	defer func() { _ = logger.Sync() }()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	database, err := db.Open(paths.DBFile)
	if err != nil {
		logger.Error("打开数据库失败", zap.Error(err))
		return 1
	}
	defer func() {
		if err := database.Close(); err != nil {
			logger.Warn("关闭数据库失败", zap.Error(err))
		}
	}()
	if _, err := database.Migrate(ctx); err != nil {
		logger.Error("数据库迁移失败", zap.Error(err))
		return 1
	}
	created, err := db.EnsureInitialUser(ctx, database, env.AdminPassword, os.Stdout, console.IsPlain(os.Stdout))
	if err != nil {
		logger.Error("初始化管理员失败", zap.Error(err))
		return 1
	}
	if created {
		logger.Info("已创建初始管理员", zap.String("username", "admin"))
	}
	purgeExpiredSessions(ctx, database, store)
	go func() {
		ticker := time.NewTicker(30 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				purgeExpiredSessions(ctx, database, store)
			}
		}
	}()

	batch.SetBulkLimitProvider(func() int { return store.Get().Limits.Bulk })
	lib := &library.Service{DB: database, Paths: paths}

	engine := httpapi.New(httpapi.Deps{
		Env:           env,
		Paths:         paths,
		Config:        store,
		Logger:        logger,
		Web:           web.Handler(web.Options{PublicDir: env.PublicDir, Config: store}),
		BackgroundCtx: ctx,
		DB:            database,
		Library:       lib,
	})

	addr := net.JoinHostPort(env.Host, strconv.Itoa(env.Port))
	server := &http.Server{
		Addr:              addr,
		Handler:           engine,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("Haven starting",
			zap.String("version", version),
			zap.String("addr", addr),
			zap.String("dataDir", paths.DataDir),
		)
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		if err != nil {
			logger.Error("HTTP 服务异常退出", zap.Error(err))
			return 1
		}
	case <-ctx.Done():
		logger.Info("收到退出信号，优雅关闭中")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			logger.Warn("HTTP 优雅关闭超时", zap.Error(err))
			_ = server.Close()
		}
	}
	return 0
}

func healthcheck() int {
	env := config.LoadEnv()
	host := env.Host
	if host == "" || host == "::" || host == "0.0.0.0" || host == "[::]" {
		host = "127.0.0.1"
	}
	host = strings.Trim(host, "[]")
	targets := []string{net.JoinHostPort(host, strconv.Itoa(env.Port))}
	if host != "127.0.0.1" {
		targets = append(targets, net.JoinHostPort("127.0.0.1", strconv.Itoa(env.Port)))
	}
	for _, target := range targets {
		conn, err := net.DialTimeout("tcp", target, 3*time.Second)
		if err == nil {
			_ = conn.Close()
			return 0
		}
	}
	return 1
}
