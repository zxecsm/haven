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
	_ "time/tzdata" // 静态二进制内嵌时区数据，运行时无需系统 tzdata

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

const version = console.Version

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
	case "seed-demo":
		return runSeedDemo(args[1:])
	case "set-superadmin":
		return runSetSuperadmin(args[1:])
	case "reset-2fa":
		return runResetTwoFactor(args[1:])
	case "help", "--help", "-h":
		printUsage(os.Stdout)
		return 0
	default:
		printUsage(os.Stderr)
		fmt.Fprintf(os.Stderr, "未知子命令: %s\n", command)
		return 2
	}
}

func printUsage(w *os.File) {
	fmt.Fprintln(w, "用法: haven [serve|healthcheck|version|seed-demo|set-superadmin|reset-2fa]")
	fmt.Fprintln(w, "  serve [--...]                 启动服务")
	fmt.Fprintln(w, "  healthcheck                   健康检查（TCP 探测）")
	fmt.Fprintln(w, "  version                       显示版本")
	fmt.Fprintln(w, "  seed-demo [--force]           生成演示测试数据（默认只执行一次）")
	fmt.Fprintln(w, "  set-superadmin <username>     将指定启用用户设为超级管理员（仅当不存在超级管理员时）")
	fmt.Fprintln(w, "  reset-2fa <username> [--yes]  清空指定用户的两步验证与恢复码并删除其全部会话")
}

func purgeExpiredSessions(ctx context.Context, d *db.DB, store *config.Store) {
	now := timeutil.NowMs()
	maxLifetime := int64(store.Get().Sessions.MaxLifetimeDays) * 24 * 60 * 60 * 1000
	_, _ = d.Sessions.PurgeExpired(ctx, now)
	_, _ = d.Sessions.PurgeOlderThan(ctx, now-maxLifetime)
}

// startupAccessURLs 生成启动摘要里可访问的地址列表（对齐旧 Node 服务的展示方式）。
func startupAccessURLs(host string, port int) []string {
	portText := strconv.Itoa(port)
	seen := make(map[string]bool, 4)
	urls := make([]string, 0, 4)
	add := func(h string) {
		if h == "" {
			return
		}
		url := "http://" + net.JoinHostPort(h, portText)
		if seen[url] {
			return
		}
		seen[url] = true
		urls = append(urls, url)
	}

	wildcard := host == "" || host == "0.0.0.0" || host == "::" || host == "[::]"
	if !wildcard {
		add(strings.Trim(host, "[]"))
		return urls
	}
	add("localhost")
	add("127.0.0.1")
	interfaces, err := net.Interfaces()
	if err != nil {
		return urls
	}
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addresses, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addresses {
			var ip net.IP
			switch value := addr.(type) {
			case *net.IPNet:
				ip = value.IP
			case *net.IPAddr:
				ip = value.IP
			}
			if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
				continue
			}
			add(ip.String())
		}
	}
	return urls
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

	signalCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithCancel(signalCtx)
	defer cancel()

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
	httpapi.CleanupLogs(paths.LogsDir, startupCfg.Logs.RetentionDays)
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
	go func() {
		ticker := time.NewTicker(24 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				httpapi.CleanupLogs(paths.LogsDir, store.Get().Logs.RetentionDays)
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
		Web:           web.Handler(web.Options{Config: store}),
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

	restartCh := make(chan struct{}, 1)
	httpapi.SetRestartHandler(func() {
		// 给 202 响应留出写回时间，再由进程管理器（Docker/systemd）重新拉起
		go func() {
			time.Sleep(800 * time.Millisecond)
			select {
			case restartCh <- struct{}{}:
			default:
			}
		}()
	})
	defer httpapi.ResetRestartStateForTest()

	listener, err := net.Listen("tcp", addr)
	if err != nil {
		logger.Error("HTTP 服务启动失败", zap.Error(err))
		return 1
	}
	details := []string{"访问地址"}
	for _, url := range startupAccessURLs(env.Host, env.Port) {
		details = append(details, "  "+url)
	}
	details = append(details, "数据目录", "  "+paths.DataDir)
	fmt.Fprint(os.Stdout, console.StartupSummary("后端已启动", details, console.IsPlain(os.Stdout)))

	errCh := make(chan error, 1)
	go func() {
		logger.Info("Haven starting",
			zap.String("version", version),
			zap.String("addr", addr),
			zap.String("dataDir", paths.DataDir),
		)
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	shutdown := func(reason string, exitCode int) int {
		logger.Info("优雅关闭中", zap.String("reason", reason))
		cancel()
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer shutdownCancel()
		httpapi.RunShutdownHooks(shutdownCtx)
		if !httpapi.ShutdownActiveServers(shutdownCtx, 3000) {
			logger.Warn("部分后台任务未能在超时前停止")
		}
		if err := server.Shutdown(shutdownCtx); err != nil {
			logger.Warn("HTTP 优雅关闭超时", zap.Error(err))
			_ = server.Close()
		}
		return exitCode
	}

	select {
	case err := <-errCh:
		if err != nil {
			logger.Error("HTTP 服务异常退出", zap.Error(err))
			return 1
		}
		return 0
	case <-ctx.Done():
		return shutdown("signal", 0)
	case <-restartCh:
		logger.Warn("管理员请求重启服务")
		// 与旧 server.ts 一致：正常退出码 0，由 Docker/systemd 自动拉起
		return shutdown("restart", 0)
	}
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
