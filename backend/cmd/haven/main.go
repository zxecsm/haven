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
	"github.com/zxecsm/haven/backend/internal/httpapi"
	"github.com/zxecsm/haven/backend/internal/logging"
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
	logLevel := store.Get().Runtime.LogLevel
	logger, closeLogs, err := logging.New(logging.Options{
		Level:     logLevel,
		LogDir:    paths.LogsDir,
		ToConsole: true,
		ToFile:    true,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "初始化日志失败: %v\n", err)
		return 1
	}
	defer closeLogs()
	defer func() { _ = logger.Sync() }()

	engine := httpapi.New(httpapi.Deps{
		Env:    env,
		Paths:  paths,
		Config: store,
		Logger: logger,
		Web:    web.Handler(web.Options{PublicDir: env.PublicDir}),
	})

	addr := net.JoinHostPort(env.Host, strconv.Itoa(env.Port))
	server := &http.Server{
		Addr:              addr,
		Handler:           engine,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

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
