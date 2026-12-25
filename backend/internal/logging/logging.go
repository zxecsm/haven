// Package logging 基于 zap + lumberjack 提供滚动 JSON 日志。
package logging

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"gopkg.in/natefinch/lumberjack.v2"
)

// Options 控制日志输出。
type Options struct {
	Level         string
	LogDir        string
	ToConsole     bool
	ToFile        bool
	MaxFileMb     int // 单个日志文件上限（MB），<=0 时使用 10
	RetentionDays int // 日志保留天数，<=0 时使用 14
}

func zapLevel(level string) (zapcore.Level, bool) {
	switch strings.ToLower(level) {
	case "trace", "debug":
		return zapcore.DebugLevel, true
	case "info":
		return zapcore.InfoLevel, true
	case "warn":
		return zapcore.WarnLevel, false
	case "error", "fatal":
		return zapcore.ErrorLevel, false
	case "silent":
		return zapcore.FatalLevel + 1, false
	default:
		return zapcore.InfoLevel, true
	}
}

// New 创建 logger 与关闭函数。文件输出使用 lumberjack：按配置限制单文件大小与保留天数，
// 最多保留 60 个历史文件、不压缩（与原 Node 日志策略一致）。
func New(opts Options) (*zap.Logger, func(), error) {
	level, withCaller := zapLevel(opts.Level)
	maxFileMb := opts.MaxFileMb
	if maxFileMb <= 0 {
		maxFileMb = 10
	}
	retentionDays := opts.RetentionDays
	if retentionDays <= 0 {
		retentionDays = 14
	}
	encCfg := zap.NewProductionEncoderConfig()
	encCfg.TimeKey = "time"
	encCfg.EncodeTime = zapcore.ISO8601TimeEncoder

	enc := zapcore.NewJSONEncoder(encCfg)
	var writers []zapcore.WriteSyncer
	var closers []io.Closer

	if opts.ToConsole || !opts.ToFile {
		writers = append(writers, zapcore.Lock(os.Stderr))
	}
	if opts.ToFile && opts.LogDir != "" {
		if err := os.MkdirAll(opts.LogDir, 0o700); err == nil {
			rotator := &lumberjack.Logger{
				Filename:   filepath.Join(opts.LogDir, "haven.log"),
				MaxSize:    maxFileMb,
				MaxBackups: 60,
				MaxAge:     retentionDays,
				Compress:   false,
			}
			closers = append(closers, rotator)
			writers = append(writers, zapcore.AddSync(rotator))
		} else if len(writers) == 0 {
			writers = append(writers, zapcore.Lock(os.Stderr))
		}
	}

	core := zapcore.NewCore(enc, zapcore.NewMultiWriteSyncer(writers...), level)
	buildOpts := []zap.Option{zap.AddCallerSkip(0)}
	if withCaller {
		buildOpts = append(buildOpts, zap.AddCaller())
	}
	logger := zap.New(core, buildOpts...).With(zap.String("app", "haven"))
	closeFn := func() {
		_ = logger.Sync()
		for _, c := range closers {
			if err := c.Close(); err != nil {
				_, _ = fmt.Fprintf(os.Stderr, "close log file: %v\n", err)
			}
		}
	}
	return logger, closeFn, nil
}
