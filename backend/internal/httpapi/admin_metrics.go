package httpapi

import (
	"math"
	"net/http"
	"os"
	"runtime"
	"sort"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	gocpu "github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/mem"
	"github.com/shirou/gopsutil/v4/process"
)

const adminMetricsTrackedKey = "haven.admin.metricsTracked"

type adminRequestSnapshot struct {
	StartedAt int64   `json:"startedAt"`
	Total     int64   `json:"total"`
	InFlight  int64   `json:"inFlight"`
	Status2xx int64   `json:"status2xx"`
	Status3xx int64   `json:"status3xx"`
	Status4xx int64   `json:"status4xx"`
	Status5xx int64   `json:"status5xx"`
	ErrorRate float64 `json:"errorRate"`
	AvgMs     float64 `json:"avgMs"`
	P95Ms     float64 `json:"p95Ms"`
}

type adminMetricSample struct {
	Time       int64   `json:"time"`
	CPU        float64 `json:"cpu"`
	Memory     int64   `json:"memory"`
	HostCPU    float64 `json:"hostCpu"`
	HostMemory int64   `json:"hostMemory"`
	HostSwap   int64   `json:"hostSwap"`
	Disk       int64   `json:"disk"`
	Requests   int64   `json:"requests"`
	Errors     int64   `json:"errors"`
}

type adminDiskUsage struct {
	Path  string  `json:"path"`
	Total int64   `json:"total"`
	Free  int64   `json:"free"`
	Used  int64   `json:"used"`
	Usage float64 `json:"usage"`
}

type adminResourceSnapshot struct {
	At           int64           `json:"at"`
	TotalMem     int64           `json:"totalMem"`
	AvailableMem int64           `json:"availableMem"`
	SwapTotal    int64           `json:"swapTotal"`
	SwapFree     int64           `json:"swapFree"`
	CPUUsage     float64         `json:"cpuUsage"`
	Disk         *adminDiskUsage `json:"disk"`
}

var adminMetricsState = struct {
	mu     sync.Mutex
	sample struct {
		durations  []float64
		total      int64
		inFlight   int64
		status2xx  int64
		status3xx  int64
		status4xx  int64
		status5xx  int64
		errorTotal int64
		startedAt  int64
		samples    []adminMetricSample
		lastTotal  int64
		lastErrors int64
		procLastAt int64
		procUser   float64
		procSystem float64
		procSeeded bool
	}
}{}

func init() {
	adminMetricsState.sample.startedAt = time.Now().UnixMilli()
}

// RequestMetricsMiddleware 统计请求量、状态码与耗时；可按请求幂等挂载。
func RequestMetricsMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if _, ok := c.Get(adminMetricsTrackedKey); ok {
			c.Next()
			return
		}
		c.Set(adminMetricsTrackedKey, true)
		start := time.Now()
		adminMetricsState.mu.Lock()
		adminMetricsState.sample.inFlight++
		adminMetricsState.mu.Unlock()

		c.Next()

		duration := float64(time.Since(start).Microseconds()) / 1000.0
		status := c.Writer.Status()
		adminMetricsState.mu.Lock()
		s := &adminMetricsState.sample
		if s.inFlight > 0 {
			s.inFlight--
		}
		s.total++
		switch {
		case status >= 500:
			s.status5xx++
			s.errorTotal++
		case status >= 400:
			s.status4xx++
		case status >= 300:
			s.status3xx++
		default:
			s.status2xx++
		}
		s.durations = append(s.durations, duration)
		if len(s.durations) > 1000 {
			s.durations = s.durations[len(s.durations)-1000:]
		}
		adminMetricsState.mu.Unlock()
	}
}

func adminRequestSnapshotLocked() adminRequestSnapshot {
	s := &adminMetricsState.sample
	durations := append([]float64(nil), s.durations...)
	sort.Float64s(durations)
	var sum float64
	for _, v := range durations {
		sum += v
	}
	p95 := 0.0
	if len(durations) > 0 {
		idx := int(math.Floor(float64(len(durations)) * 0.95))
		if idx >= len(durations) {
			idx = len(durations) - 1
		}
		if idx < 0 {
			idx = 0
		}
		p95 = durations[idx]
	}
	avg := 0.0
	if len(durations) > 0 {
		avg = sum / float64(len(durations))
	}
	errorRate := 0.0
	if s.total > 0 {
		errorRate = float64(s.status5xx) / float64(s.total)
	}
	return adminRequestSnapshot{
		StartedAt: s.startedAt,
		Total:     s.total,
		InFlight:  s.inFlight,
		Status2xx: s.status2xx,
		Status3xx: s.status3xx,
		Status4xx: s.status4xx,
		Status5xx: s.status5xx,
		ErrorRate: errorRate,
		AvgMs:     avg,
		P95Ms:     p95,
	}
}

func adminRequestSnapshotNow() adminRequestSnapshot {
	adminMetricsState.mu.Lock()
	defer adminMetricsState.mu.Unlock()
	return adminRequestSnapshotLocked()
}

func adminDiskUsageForPath(path string) *adminDiskUsage {
	usage, err := disk.Usage(path)
	if err != nil || usage == nil {
		return nil
	}
	total := int64(usage.Total)
	free := int64(usage.Free)
	used := int64(usage.Used)
	if used < 0 {
		used = 0
	}
	denom := used + free
	ratio := 0.0
	if denom > 0 {
		ratio = float64(used) / float64(denom)
	} else if usage.UsedPercent > 0 {
		ratio = usage.UsedPercent / 100
	}
	return &adminDiskUsage{
		Path:  path,
		Total: total,
		Free:  free,
		Used:  used,
		Usage: ratio,
	}
}

func adminComputeResourceSnapshot(s *serverState) adminResourceSnapshot {
	out := adminResourceSnapshot{At: time.Now().UnixMilli()}
	if vm, err := mem.VirtualMemory(); err == nil && vm != nil {
		out.TotalMem = int64(vm.Total)
		out.AvailableMem = int64(vm.Available)
		if out.AvailableMem == 0 {
			out.AvailableMem = int64(vm.Free)
		}
		out.SwapTotal = int64(vm.SwapTotal)
		out.SwapFree = int64(vm.SwapFree)
	}
	if pct, err := gocpu.Percent(0, false); err == nil && len(pct) > 0 {
		out.CPUUsage = pct[0]
	}
	if s != nil && s.paths.DataDir != "" {
		out.Disk = adminDiskUsageForPath(s.paths.DataDir)
	}
	return out
}

func adminProcessStatsLocked(s *serverState) (cpuPercent float64, rss int64, res adminResourceSnapshot) {
	res = adminComputeResourceSnapshot(s)
	now := time.Now().UnixMilli()
	proc, err := process.NewProcess(int32(os.Getpid()))
	if err == nil && proc != nil {
		if times, err := proc.Times(); err == nil && times != nil {
			total := times.User + times.System
			state := &adminMetricsState.sample
			if state.procSeeded && now > state.procLastAt {
				elapsedMs := float64(now - state.procLastAt)
				delta := total - (state.procUser + state.procSystem)
				if elapsedMs > 0 && delta > 0 {
					cpuPercent = delta * 1000.0 / elapsedMs * 100.0
				}
			}
			state.procUser = times.User
			state.procSystem = times.System
			state.procLastAt = now
			state.procSeeded = true
		}
		if info, err := proc.MemoryInfo(); err == nil && info != nil {
			rss = int64(info.RSS)
		}
	}
	if rss == 0 {
		rss = adminFallbackRSS()
	}
	return cpuPercent, rss, res
}

func appendAdminMetricSampleLocked(s *serverState) {
	now := time.Now().UnixMilli()
	state := &adminMetricsState.sample
	cpuPercent, rss, res := adminProcessStatsLocked(s)
	req := adminRequestSnapshotLocked()
	sample := adminMetricSample{
		Time:       now,
		CPU:        math.Max(0, cpuPercent),
		Memory:     rss,
		HostCPU:    res.CPUUsage,
		HostMemory: maxInt64(0, res.TotalMem-res.AvailableMem),
		HostSwap:   maxInt64(0, res.SwapTotal-res.SwapFree),
		Requests:   maxInt64(0, req.Total-state.lastTotal),
		Errors:     maxInt64(0, state.errorTotal-state.lastErrors),
	}
	if res.Disk != nil {
		sample.Disk = res.Disk.Used
	}
	state.samples = append(state.samples, sample)
	if len(state.samples) > 120 {
		state.samples = state.samples[len(state.samples)-120:]
	}
	state.lastTotal = req.Total
	state.lastErrors = state.errorTotal
}

func ensureAdminMetricSample(s *serverState) {
	now := time.Now().UnixMilli()
	adminMetricsState.mu.Lock()
	defer adminMetricsState.mu.Unlock()
	samples := adminMetricsState.sample.samples
	if len(samples) == 0 || now-samples[len(samples)-1].Time >= 5000 {
		appendAdminMetricSampleLocked(s)
	}
}

func adminMetricSeries(s *serverState) []adminMetricSample {
	ensureAdminMetricSample(s)
	adminMetricsState.mu.Lock()
	defer adminMetricsState.mu.Unlock()
	out := make([]adminMetricSample, len(adminMetricsState.sample.samples))
	copy(out, adminMetricsState.sample.samples)
	return out
}

func adminFallbackRSS() int64 {
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	return int64(stats.Sys)
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func (s *serverState) handleAdminMetrics(c *gin.Context) {
	series := adminMetricSeries(s)
	requests := adminRequestSnapshotNow()
	c.JSON(http.StatusOK, struct {
		adminRequestSnapshot
		Requests adminRequestSnapshot `json:"requests"`
		Series   []adminMetricSample  `json:"series"`
	}{adminRequestSnapshot: requests, Requests: requests, Series: series})
}

func (s *serverState) handleAdminResources(c *gin.Context) {
	c.JSON(http.StatusOK, adminComputeResourceSnapshot(s))
}
