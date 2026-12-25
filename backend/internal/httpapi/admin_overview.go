package httpapi

import (
	"context"
	"math"
	"net/http"
	"os"
	"runtime"
	"time"

	"github.com/gin-gonic/gin"
	gocpu "github.com/shirou/gopsutil/v4/cpu"
	gohost "github.com/shirou/gopsutil/v4/host"
	goload "github.com/shirou/gopsutil/v4/load"
	gomem "github.com/shirou/gopsutil/v4/mem"
	goprocess "github.com/shirou/gopsutil/v4/process"
)

type adminOverviewServer struct {
	Hostname  string `json:"hostname"`
	Platform  string `json:"platform"`
	Distro    string `json:"distro"`
	Release   string `json:"release"`
	Kernel    string `json:"kernel"`
	Arch      string `json:"arch"`
	Node      string `json:"node"`
	Version   string `json:"version"`
	Env       string `json:"env"`
	PID       int    `json:"pid"`
	Uptime    int64  `json:"uptime"`
	StartedAt int64  `json:"startedAt"`
	DataDir   string `json:"dataDir"`
}

type adminOverviewProcess struct {
	CPU          float64 `json:"cpu"`
	RSS          int64   `json:"rss"`
	HeapUsed     int64   `json:"heapUsed"`
	HeapTotal    int64   `json:"heapTotal"`
	External     int64   `json:"external"`
	ArrayBuffers int64   `json:"arrayBuffers"`
}

type adminOverviewHostCPU struct {
	Model string    `json:"model"`
	Cores int       `json:"cores"`
	Usage float64   `json:"usage"`
	Load  []float64 `json:"load"`
}

type adminOverviewHostMemory struct {
	Total     int64   `json:"total"`
	Free      int64   `json:"free"`
	Used      int64   `json:"used"`
	Usage     float64 `json:"usage"`
	SwapTotal int64   `json:"swapTotal"`
	SwapUsed  int64   `json:"swapUsed"`
	SwapFree  int64   `json:"swapFree"`
	SwapUsage float64 `json:"swapUsage"`
}

type adminOverviewHost struct {
	CPU    adminOverviewHostCPU    `json:"cpu"`
	Memory adminOverviewHostMemory `json:"memory"`
}

type adminOverviewDatabase struct {
	FileSize  int64 `json:"fileSize"`
	WalSize   int64 `json:"walSize"`
	PageCount int64 `json:"pageCount"`
	PageSize  int64 `json:"pageSize"`
	FreePages int64 `json:"freePages"`
}

type adminOverviewUsers struct {
	Total    int64 `json:"total"`
	Active   int64 `json:"active"`
	Disabled int64 `json:"disabled"`
	Admins   int64 `json:"admins"`
}

type adminOverviewApp struct {
	Users                   adminOverviewUsers `json:"users"`
	OnlineUsers             int64              `json:"onlineUsers"`
	Connections             int64              `json:"connections"`
	Sessions                int64              `json:"sessions"`
	Notes                   int64              `json:"notes"`
	NotesTrashed            int64              `json:"notesTrashed"`
	Notebooks               int64              `json:"notebooks"`
	Images                  int64              `json:"images"`
	ImagesTrashed           int64              `json:"imagesTrashed"`
	Bookmarks               int64              `json:"bookmarks"`
	BookmarkGroups          int64              `json:"bookmarkGroups"`
	BookmarksTrashed        int64              `json:"bookmarksTrashed"`
	MusicTracks             int64              `json:"musicTracks"`
	MusicPlaylists          int64              `json:"musicPlaylists"`
	MusicTracksTrashed      int64              `json:"musicTracksTrashed"`
	MusicPlaylistsTrashed   int64              `json:"musicPlaylistsTrashed"`
	Wallpapers              int64              `json:"wallpapers"`
	WallpapersTrashed       int64              `json:"wallpapersTrashed"`
	Shares                  int64              `json:"shares"`
	RemindersPending        int64              `json:"remindersPending"`
	RemindersCompleted      int64              `json:"remindersCompleted"`
	Notifications           int64              `json:"notifications"`
	TasksRunning            int64              `json:"tasksRunning"`
	TasksQueued             int64              `json:"tasksQueued"`
	TasksDone               int64              `json:"tasksDone"`
	TasksFailed             int64              `json:"tasksFailed"`
	LibraryBlobs            int64              `json:"libraryBlobs"`
	LibraryBytes            int64              `json:"libraryBytes"`
	LibraryReclaimableBlobs int64              `json:"libraryReclaimableBlobs"`
	LibraryReclaimableBytes int64              `json:"libraryReclaimableBytes"`
}

type adminOverview struct {
	GeneratedAt int64                 `json:"generatedAt"`
	Server      adminOverviewServer   `json:"server"`
	Process     adminOverviewProcess  `json:"process"`
	Host        adminOverviewHost     `json:"host"`
	Disk        *adminDiskUsage       `json:"disk"`
	Database    adminOverviewDatabase `json:"database"`
	App         adminOverviewApp      `json:"app"`
	Requests    adminRequestSnapshot  `json:"requests"`
	Series      []adminMetricSample   `json:"series"`
	Logs        adminLogStatsResult   `json:"logs"`
}

func adminFileSize(path string) int64 {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return info.Size()
}

func adminQueryInt(ctx context.Context, s *serverState, pragma string) int64 {
	var value int64
	if err := s.db.SQL.QueryRowContext(ctx, pragma).Scan(&value); err != nil {
		return 0
	}
	return value
}

func (s *serverState) buildAdminOverview(ctx context.Context) (*adminOverview, error) {
	now := time.Now().UnixMilli()
	res := adminComputeResourceSnapshot(s)
	series := adminMetricSeries(s)
	latest := adminMetricSample{}
	if len(series) > 0 {
		latest = series[len(series)-1]
	}

	var memStats runtime.MemStats
	runtime.ReadMemStats(&memStats)
	processRSS := latest.Memory
	if processRSS == 0 {
		if proc, err := goprocess.NewProcess(int32(os.Getpid())); err == nil && proc != nil {
			if info, err := proc.MemoryInfo(); err == nil && info != nil {
				processRSS = int64(info.RSS)
			}
		}
	}
	if processRSS == 0 {
		processRSS = int64(memStats.Sys)
	}

	hostInfo, _ := gohost.Info()
	hostname := ""
	platform := ""
	kernelVersion := ""
	arch := ""
	if hostInfo != nil {
		hostname = hostInfo.Hostname
		platform = hostInfo.Platform
		kernelVersion = hostInfo.KernelVersion
		arch = hostInfo.KernelArch
	}
	if hostname == "" {
		hostname, _ = os.Hostname()
	}
	if platform == "" {
		platform = runtime.GOOS
	}
	if kernelVersion == "" {
		kernelVersion = runtime.GOOS
	}
	if arch == "" {
		arch = runtime.GOARCH
	}

	cpuModel := "CPU"
	if infos, err := gocpu.Info(); err == nil && len(infos) > 0 && infos[0].ModelName != "" {
		cpuModel = infos[0].ModelName
	}
	loadValues := make([]float64, 0, 3)
	if avg, err := goload.Avg(); err == nil && avg != nil {
		loadValues = append(loadValues, avg.Load1, avg.Load5, avg.Load15)
	}

	totalMem := res.TotalMem
	availableMem := res.AvailableMem
	if totalMem == 0 {
		if vm, err := gomem.VirtualMemory(); err == nil && vm != nil {
			totalMem = int64(vm.Total)
			availableMem = int64(vm.Available)
			if res.SwapTotal == 0 {
				res.SwapTotal = int64(vm.SwapTotal)
				res.SwapFree = int64(vm.SwapFree)
			}
		}
	}
	usedMem := maxInt64(0, totalMem-availableMem)
	memUsage := 0.0
	if totalMem > 0 {
		memUsage = float64(usedMem) / float64(totalMem)
	}
	swapUsed := maxInt64(0, res.SwapTotal-res.SwapFree)
	swapUsage := 0.0
	if res.SwapTotal > 0 {
		swapUsage = float64(swapUsed) / float64(res.SwapTotal)
	}

	diskSnapshot := res.Disk
	if diskSnapshot == nil && s.paths.DataDir != "" {
		diskSnapshot = adminDiskUsageForPath(s.paths.DataDir)
	}

	app := adminOverviewApp{
		Users:       adminOverviewUsers{},
		OnlineUsers: int64(len(s.adminOnlineUserIDs())),
		Connections: int64(s.adminOnlineConnectionCount()),
	}
	if err := s.db.SQL.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM user),
		(SELECT COUNT(*) FROM user WHERE status = 'active'),
		(SELECT COUNT(*) FROM user WHERE status = 'disabled'),
		(SELECT COUNT(*) FROM user WHERE role = 'admin' OR is_superadmin = 1),
		(SELECT COUNT(*) FROM session),
		(SELECT COUNT(*) FROM note WHERE status = 'active'),
		(SELECT COUNT(*) FROM note WHERE status = 'trashed'),
		(SELECT COUNT(*) FROM notebook WHERE deleted_at IS NULL),
		(SELECT COUNT(*) FROM image_host WHERE deleted_at IS NULL),
		(SELECT COUNT(*) FROM image_host WHERE deleted_at IS NOT NULL),
		(SELECT COUNT(*) FROM bookmark WHERE deleted_at IS NULL),
		(SELECT COUNT(*) FROM bmk_group),
		(SELECT COUNT(*) FROM bookmark WHERE deleted_at IS NOT NULL),
		(SELECT COUNT(*) FROM music_track WHERE deleted_at IS NULL),
		(SELECT COUNT(*) FROM music_playlist WHERE deleted_at IS NULL),
		(SELECT COUNT(*) FROM music_track WHERE deleted_at IS NOT NULL),
		(SELECT COUNT(*) FROM music_playlist WHERE deleted_at IS NOT NULL),
		(SELECT COUNT(*) FROM wallpaper WHERE deleted_at IS NULL),
		(SELECT COUNT(*) FROM wallpaper WHERE deleted_at IS NOT NULL),
		(SELECT COUNT(*) FROM share WHERE revoked_at IS NULL),
		(SELECT COUNT(*) FROM reminder WHERE done_at IS NULL),
		(SELECT COUNT(*) FROM reminder WHERE done_at IS NOT NULL),
		(SELECT COUNT(*) FROM notification),
		(SELECT COUNT(*) FROM task WHERE status = 'running'),
		(SELECT COUNT(*) FROM task WHERE status = 'queued'),
		(SELECT COUNT(*) FROM task WHERE status = 'done'),
		(SELECT COUNT(*) FROM task WHERE status IN ('error', 'cancelled', 'interrupted')),
		(SELECT COUNT(*) FROM library_blob),
		(SELECT COALESCE(SUM(size), 0) FROM library_blob)`).Scan(
		&app.Users.Total,
		&app.Users.Active,
		&app.Users.Disabled,
		&app.Users.Admins,
		&app.Sessions,
		&app.Notes,
		&app.NotesTrashed,
		&app.Notebooks,
		&app.Images,
		&app.ImagesTrashed,
		&app.Bookmarks,
		&app.BookmarkGroups,
		&app.BookmarksTrashed,
		&app.MusicTracks,
		&app.MusicPlaylists,
		&app.MusicTracksTrashed,
		&app.MusicPlaylistsTrashed,
		&app.Wallpapers,
		&app.WallpapersTrashed,
		&app.Shares,
		&app.RemindersPending,
		&app.RemindersCompleted,
		&app.Notifications,
		&app.TasksRunning,
		&app.TasksQueued,
		&app.TasksDone,
		&app.TasksFailed,
		&app.LibraryBlobs,
		&app.LibraryBytes,
	); err != nil {
		return nil, err
	}
	if s.lib != nil {
		if reclaimable, err := s.lib.ReclaimableStatsContext(ctx); err == nil {
			app.LibraryReclaimableBlobs = reclaimable.Blobs
			app.LibraryReclaimableBytes = reclaimable.Bytes
		}
	}

	uptime := int64(math.Round(float64(now-adminProcessStartedAt) / 1000.0))
	if uptime < 0 {
		uptime = 0
	}
	nodeEnv := s.env.NodeEnv
	if nodeEnv == "" {
		nodeEnv = os.Getenv("NODE_ENV")
	}
	if nodeEnv == "" {
		nodeEnv = "development"
	}
	dataDir := s.env.DataDir
	if dataDir == "" {
		dataDir = s.paths.DataDir
	}

	external := int64(memStats.Sys) - int64(memStats.HeapSys)
	if external < 0 {
		external = 0
	}

	out := &adminOverview{
		GeneratedAt: now,
		Server: adminOverviewServer{
			Hostname:  hostname,
			Platform:  platform,
			Distro:    platform,
			Release:   kernelVersion,
			Kernel:    kernelVersion,
			Arch:      arch,
			Node:      runtime.Version(),
			Version:   "1.0.0",
			Env:       nodeEnv,
			PID:       os.Getpid(),
			Uptime:    uptime,
			StartedAt: now - uptime*1000,
			DataDir:   dataDir,
		},
		Process: adminOverviewProcess{
			CPU:          latest.CPU,
			RSS:          processRSS,
			HeapUsed:     int64(memStats.HeapAlloc),
			HeapTotal:    int64(memStats.HeapSys),
			External:     external,
			ArrayBuffers: 0,
		},
		Host: adminOverviewHost{
			CPU: adminOverviewHostCPU{
				Model: cpuModel,
				Cores: runtime.NumCPU(),
				Usage: res.CPUUsage,
				Load:  loadValues,
			},
			Memory: adminOverviewHostMemory{
				Total:     totalMem,
				Free:      availableMem,
				Used:      usedMem,
				Usage:     memUsage,
				SwapTotal: res.SwapTotal,
				SwapUsed:  swapUsed,
				SwapFree:  res.SwapFree,
				SwapUsage: swapUsage,
			},
		},
		Disk: diskSnapshot,
		Database: adminOverviewDatabase{
			FileSize:  adminFileSize(s.paths.DBFile),
			WalSize:   adminFileSize(s.paths.DBFile + "-wal"),
			PageCount: adminQueryInt(ctx, s, "PRAGMA page_count"),
			PageSize:  adminQueryInt(ctx, s, "PRAGMA page_size"),
			FreePages: adminQueryInt(ctx, s, "PRAGMA freelist_count"),
		},
		App:      app,
		Requests: adminRequestSnapshotNow(),
		Series:   series,
		Logs:     adminLogStatsForDir(s.paths.LogsDir),
	}
	return out, nil
}

func (s *serverState) handleAdminOverview(c *gin.Context) {
	overview, err := s.buildAdminOverview(c.Request.Context())
	if err != nil {
		abortWithError(c, err)
		return
	}
	if !isSuperadminUser(currentUserFrom(c)) {
		overview.Server.DataDir = ""
		if overview.Disk != nil {
			trimmed := *overview.Disk
			trimmed.Path = ""
			overview.Disk = &trimmed
		}
	}
	c.JSON(http.StatusOK, overview)
}
