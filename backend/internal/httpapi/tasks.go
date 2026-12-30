package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"

	"github.com/zxecsm/haven/backend/internal/utils/id"
	"github.com/zxecsm/haven/backend/internal/utils/timeutil"
)

// 与旧 server/src/modules/tasks/service.ts 保持一致的并发/节流/保留常量。
const (
	taskMaxConcurrent        = 3
	taskMaxLightConcurrent   = 2
	taskMemoryRetentionMs    = 10 * 60 * 1000
	taskEphemeralRetentionMs = 60 * 1000
	taskProgressEmitMs       = 400
	taskProgressPersistMs    = 2000
)

const (
	taskStatusQueued      = "queued"
	taskStatusRunning     = "running"
	taskStatusDone        = "done"
	taskStatusError       = "error"
	taskStatusCancelled   = "cancelled"
	taskStatusInterrupted = "interrupted"
)

// taskView 是任务中心的公开列表项（JSON 字段必须与旧实现一致）。
type taskView struct {
	ID         string `json:"id"`
	App        string `json:"app"`
	Type       string `json:"type"`
	Title      string `json:"title"`
	Detail     string `json:"detail"`
	Status     string `json:"status"`
	FilesDone  int64  `json:"filesDone"`
	FilesTotal *int64 `json:"filesTotal"`
	BytesDone  int64  `json:"bytesDone"`
	BytesTotal *int64 `json:"bytesTotal"`
	ItemsDone  int64  `json:"itemsDone"`
	ItemsTotal *int64 `json:"itemsTotal"`
	Error      string `json:"error"`
	HasResult  bool   `json:"hasResult"`
	Ephemeral  bool   `json:"ephemeral"`
	CreatedAt  int64  `json:"createdAt"`
	StartedAt  *int64 `json:"startedAt"`
	FinishedAt *int64 `json:"finishedAt"`
}

// taskDetailView 是任务详情（包含结果）。
type taskDetailView struct {
	taskView
	Result any `json:"result,omitempty"`
}

// taskProgressUpdate 是绝对覆盖进度。
type taskProgressUpdate struct {
	FilesDone  *int64
	FilesTotal *int64
	BytesDone  *int64
	BytesTotal *int64
	ItemsDone  *int64
	ItemsTotal *int64
	Detail     *string
}

// taskProgressAdd 是累加进度。
type taskProgressAdd struct {
	Files      int64
	Bytes      int64
	Items      int64
	FilesTotal *int64
	BytesTotal *int64
	ItemsTotal *int64
	Detail     *string
}

// taskStartOptions 描述一个新任务。
type taskStartOptions struct {
	App       string
	Type      string
	Title     string
	Ephemeral bool
	// SessionID 用于把任务绑定到外部会话（如 SSH SFTP 会话），会话关闭时一并取消。
	SessionID string
}

var errTaskCancelled = errors.New("任务已取消")

// taskRunContext 是任务执行器拿到的上下文：既可监听取消，也可上报进度。
type taskRunContext struct {
	context.Context
	manager *taskManager
	taskID  string
}

func (tc *taskRunContext) Set(update taskProgressUpdate) {
	if tc == nil || tc.manager == nil {
		return
	}
	m := tc.manager
	m.mu.Lock()
	if t := m.tasks[tc.taskID]; t != nil {
		m.applyUpdateLocked(t, update)
		m.touchLocked(t)
	}
	m.mu.Unlock()
}

func (tc *taskRunContext) Add(update taskProgressAdd) {
	if tc == nil || tc.manager == nil {
		return
	}
	m := tc.manager
	m.mu.Lock()
	if t := m.tasks[tc.taskID]; t != nil {
		filesDone := t.filesDone + update.Files
		bytesDone := t.bytesDone + update.Bytes
		itemsDone := t.itemsDone + update.Items
		m.applyUpdateLocked(t, taskProgressUpdate{
			FilesDone:  &filesDone,
			FilesTotal: update.FilesTotal,
			BytesDone:  &bytesDone,
			BytesTotal: update.BytesTotal,
			ItemsDone:  &itemsDone,
			ItemsTotal: update.ItemsTotal,
			Detail:     update.Detail,
		})
		m.touchLocked(t)
	}
	m.mu.Unlock()
}

// ThrowIfAborted 在任务已被取消时返回错误「任务已取消」。
func (tc *taskRunContext) ThrowIfAborted() error {
	if tc == nil {
		return nil
	}
	if tc.Context != nil && tc.Context.Err() != nil {
		return errTaskCancelled
	}
	return nil
}

type taskRecord struct {
	id          string
	userID      string
	app         string
	typeName    string
	title       string
	detail      string
	status      string
	filesDone   int64
	filesTotal  *int64
	bytesDone   int64
	bytesTotal  *int64
	itemsDone   int64
	itemsTotal  *int64
	errMsg      string
	result      any
	hasResult   bool
	ephemeral   bool
	lightweight bool
	sessionID   string
	createdAt   int64
	startedAt   *int64
	finishedAt  *int64

	runner          func(ctx *taskRunContext) (any, error)
	ctx             context.Context
	cancel          context.CancelFunc
	cancelRequested bool
	emitTimer       *time.Timer
	persistTimer    *time.Timer
	retentionTimer  *time.Timer
}

type taskPushPayload struct {
	Task taskView `json:"task"`
}

type taskManager struct {
	state    *serverState
	mu       sync.Mutex
	initOnce sync.Once
	tasks    map[string]*taskRecord
	queues   map[string][]string
	running  map[string]map[string]struct{}

	progressEmitInterval    time.Duration
	progressPersistInterval time.Duration
	memoryRetention         time.Duration
	ephemeralRetention      time.Duration
}

// per-state 任务管理器，保证并行测试/多 serverState 之间不共享任务。
var taskManagerRegistry sync.Map // map[*serverState]*taskManager

func (s *serverState) taskManager() *taskManager {
	if s == nil {
		return nil
	}
	if v, ok := taskManagerRegistry.Load(s); ok {
		return v.(*taskManager)
	}
	created := &taskManager{
		state:                   s,
		tasks:                   make(map[string]*taskRecord),
		queues:                  make(map[string][]string),
		running:                 make(map[string]map[string]struct{}),
		progressEmitInterval:    taskProgressEmitMs * time.Millisecond,
		progressPersistInterval: taskProgressPersistMs * time.Millisecond,
		memoryRetention:         taskMemoryRetentionMs * time.Millisecond,
		ephemeralRetention:      taskEphemeralRetentionMs * time.Millisecond,
	}
	actual, loaded := taskManagerRegistry.LoadOrStore(s, created)
	if loaded {
		return actual.(*taskManager)
	}
	return created
}

func taskNowMs() int64 { return timeutil.NowMs() }

func taskI64Ptr(v int64) *int64 { return &v }

func taskStrPtr(v string) *string { return &v }

func taskCloneI64(v *int64) *int64 {
	if v == nil {
		return nil
	}
	out := *v
	return &out
}

func taskToView(t *taskRecord) taskView {
	return taskView{
		ID:         t.id,
		App:        t.app,
		Type:       t.typeName,
		Title:      t.title,
		Detail:     t.detail,
		Status:     t.status,
		FilesDone:  t.filesDone,
		FilesTotal: taskCloneI64(t.filesTotal),
		BytesDone:  t.bytesDone,
		BytesTotal: taskCloneI64(t.bytesTotal),
		ItemsDone:  t.itemsDone,
		ItemsTotal: taskCloneI64(t.itemsTotal),
		Error:      t.errMsg,
		HasResult:  t.hasResult,
		Ephemeral:  t.ephemeral,
		CreatedAt:  t.createdAt,
		StartedAt:  taskCloneI64(t.startedAt),
		FinishedAt: taskCloneI64(t.finishedAt),
	}
}

func taskStopTimer(timer **time.Timer) {
	if *timer != nil {
		(*timer).Stop()
		*timer = nil
	}
}

func (s *serverState) taskLogWarn(msg string, fields ...zap.Field) {
	if s != nil && s.logger != nil {
		s.logger.Warn(msg, fields...)
	}
}

func (s *serverState) taskLogDebug(msg string, fields ...zap.Field) {
	if s != nil && s.logger != nil {
		s.logger.Debug(msg, fields...)
	}
}

func (s *serverState) taskHistoryLimit() int {
	if s != nil && s.config != nil {
		if v := s.config.Get().Limits.Tasks.History; v > 0 {
			return v
		}
	}
	return 100
}

func (s *serverState) taskNotificationsLimit() int {
	if s != nil && s.config != nil {
		if v := s.config.Get().Limits.Notifications.Max; v > 0 {
			return v
		}
	}
	return 1000
}

func (m *taskManager) emitLocked(t *taskRecord) {
	view := taskToView(t)
	m.emitView(t.userID, view)
}

func (m *taskManager) emitView(userID string, view taskView) {
	defer func() {
		if rec := recover(); rec != nil {
			if m.state != nil {
				m.state.taskLogWarn("任务进度推送失败", zap.String("taskId", view.ID), zap.Any("panic", rec))
			}
		}
	}()
	if m.state != nil {
		m.state.pushToUser(userID, "tasks", taskPushPayload{Task: view})
	}
}

func (m *taskManager) flushEmitLocked(t *taskRecord) {
	taskStopTimer(&t.emitTimer)
	m.emitLocked(t)
}

func (m *taskManager) writeRowLocked(t *taskRecord) taskDBWrite {
	var result *string
	if t.hasResult {
		data, err := json.Marshal(t.result)
		if err != nil {
			m.state.taskLogWarn("任务状态写入失败", zap.String("taskId", t.id), zap.Error(err))
			nullJSON := "null"
			result = &nullJSON
		} else {
			encoded := string(data)
			result = &encoded
		}
	}
	return taskDBWrite{
		ID:         t.id,
		UserID:     t.userID,
		App:        t.app,
		Type:       t.typeName,
		Title:      t.title,
		Detail:     t.detail,
		Status:     t.status,
		FilesDone:  t.filesDone,
		FilesTotal: t.filesTotal,
		BytesDone:  t.bytesDone,
		BytesTotal: t.bytesTotal,
		ItemsDone:  t.itemsDone,
		ItemsTotal: t.itemsTotal,
		Error:      t.errMsg,
		Result:     result,
		CreatedAt:  t.createdAt,
		StartedAt:  t.startedAt,
		FinishedAt: t.finishedAt,
	}
}

func (m *taskManager) touchLocked(t *taskRecord) {
	if t.status != taskStatusRunning {
		return
	}
	if t.emitTimer == nil {
		taskID := t.id
		var timer *time.Timer
		timer = time.AfterFunc(m.progressEmitInterval, func() {
			m.mu.Lock()
			cur := m.tasks[taskID]
			if cur == nil || cur.emitTimer != timer {
				m.mu.Unlock()
				return
			}
			cur.emitTimer = nil
			m.emitLocked(cur)
			m.mu.Unlock()
		})
		t.emitTimer = timer
	}
	if !t.ephemeral && t.persistTimer == nil {
		taskID := t.id
		var timer *time.Timer
		timer = time.AfterFunc(m.progressPersistInterval, func() {
			m.mu.Lock()
			cur := m.tasks[taskID]
			if cur == nil || cur.persistTimer != timer {
				m.mu.Unlock()
				return
			}
			cur.persistTimer = nil
			write := m.writeRowLocked(cur)
			m.mu.Unlock()
			m.persistWrite(write)
		})
		t.persistTimer = timer
	}
}

func (m *taskManager) applyUpdateLocked(t *taskRecord, update taskProgressUpdate) {
	if update.FilesDone != nil {
		v := *update.FilesDone
		if v < 0 {
			v = 0
		}
		t.filesDone = v
	}
	if update.FilesTotal != nil {
		t.filesTotal = taskCloneI64(update.FilesTotal)
	}
	if update.BytesDone != nil {
		v := *update.BytesDone
		if v < 0 {
			v = 0
		}
		t.bytesDone = v
	}
	if update.BytesTotal != nil {
		t.bytesTotal = taskCloneI64(update.BytesTotal)
	}
	if update.ItemsDone != nil {
		v := *update.ItemsDone
		if v < 0 {
			v = 0
		}
		t.itemsDone = v
	}
	if update.ItemsTotal != nil {
		t.itemsTotal = taskCloneI64(update.ItemsTotal)
	}
	if update.Detail != nil {
		t.detail = truncateString(*update.Detail, 500)
	}
}

func (m *taskManager) startLocked(t *taskRecord) bool {
	if t.status != taskStatusQueued {
		return false
	}
	t.status = taskStatusRunning
	t.startedAt = taskI64Ptr(taskNowMs())
	ctx, cancel := context.WithCancel(context.Background())
	t.ctx = ctx
	t.cancel = cancel
	active := m.running[t.userID]
	if active == nil {
		active = make(map[string]struct{})
		m.running[t.userID] = active
	}
	active[t.id] = struct{}{}
	m.flushEmitLocked(t)
	return true
}

func (m *taskManager) scheduleLocked(userID string) []string {
	active := m.running[userID]
	if active == nil {
		active = make(map[string]struct{})
		m.running[userID] = active
	}
	queue := m.queues[userID]
	var launch []string

	for len(queue) > 0 {
		heavyRunning := 0
		lightRunning := 0
		for taskID := range active {
			t := m.tasks[taskID]
			if t == nil || t.status != taskStatusRunning {
				continue
			}
			if t.lightweight {
				lightRunning++
			} else {
				heavyRunning++
			}
		}

		// 找到第一个当前有空闲名额的任务类型，避免队首轻任务堵住后面可执行的重任务。
		idx := -1
		for i, taskID := range queue {
			t := m.tasks[taskID]
			if t == nil || t.status != taskStatusQueued {
				idx = i
				break
			}
			if t.lightweight {
				if lightRunning < taskMaxLightConcurrent {
					idx = i
					break
				}
			} else if heavyRunning < taskMaxConcurrent {
				idx = i
				break
			}
		}
		if idx < 0 {
			break
		}

		taskID := queue[idx]
		queue = append(queue[:idx], queue[idx+1:]...)
		t := m.tasks[taskID]
		if t == nil || t.status != taskStatusQueued {
			continue
		}
		if m.startLocked(t) {
			launch = append(launch, taskID)
		}
	}

	if len(queue) == 0 {
		delete(m.queues, userID)
	} else {
		m.queues[userID] = queue
	}
	return launch
}

func (m *taskManager) launch(taskIDs []string) {
	for _, taskID := range taskIDs {
		go m.executeTask(taskID)
	}
}

func (m *taskManager) armRetentionLocked(t *taskRecord, wait time.Duration) {
	taskStopTimer(&t.retentionTimer)
	taskID := t.id
	var timer *time.Timer
	timer = time.AfterFunc(wait, func() {
		m.mu.Lock()
		cur := m.tasks[taskID]
		if cur == nil || cur.retentionTimer != timer {
			m.mu.Unlock()
			return
		}
		cur.retentionTimer = nil
		delete(m.tasks, taskID)
		m.mu.Unlock()
	})
	t.retentionTimer = timer
}

func (m *taskManager) finalizeLocked(t *taskRecord) ([]string, taskDBWrite) {
	if active := m.running[t.userID]; active != nil {
		delete(active, t.id)
	}
	if t.status == taskStatusRunning {
		t.status = taskStatusError
	}
	t.finishedAt = taskI64Ptr(taskNowMs())
	t.detail = ""

	m.flushEmitLocked(t)
	taskStopTimer(&t.persistTimer)
	write := m.writeRowLocked(t)
	if t.cancel != nil {
		t.cancel()
		t.cancel = nil
	}
	launch := m.scheduleLocked(t.userID)

	m.armRetentionLocked(t, m.retentionDelay(t))
	return launch, write
}

func (m *taskManager) retentionDelay(t *taskRecord) time.Duration {
	if t != nil && t.ephemeral {
		return m.ephemeralRetention
	}
	return m.memoryRetention
}

func (m *taskManager) persistWrite(w taskDBWrite) {
	if m.state == nil || m.state.db == nil {
		return
	}
	if err := taskRepoUpdate(m.state.db, w); err != nil {
		m.state.taskLogWarn("任务状态写入失败", zap.String("taskId", w.ID), zap.Error(err))
	}
}

func (m *taskManager) executeTask(taskID string) {
	m.mu.Lock()
	t := m.tasks[taskID]
	if t == nil || t.status != taskStatusRunning {
		m.mu.Unlock()
		return
	}
	ctx := t.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	runner := t.runner
	runCtx := &taskRunContext{Context: ctx, manager: m, taskID: taskID}
	m.mu.Unlock()

	var result any
	var runErr error
	func() {
		defer func() {
			if rec := recover(); rec != nil {
				if err, ok := rec.(error); ok {
					runErr = err
				} else {
					runErr = fmt.Errorf("%v", rec)
				}
			}
		}()
		if runner == nil {
			runErr = errors.New("任务执行器为空")
			return
		}
		result, runErr = runner(runCtx)
	}()

	m.mu.Lock()
	t = m.tasks[taskID]
	if t == nil {
		m.mu.Unlock()
		return
	}
	aborted := (ctx != nil && ctx.Err() != nil) || t.cancelRequested
	notifyFailure := false
	if aborted {
		t.status = taskStatusCancelled
	} else if runErr != nil {
		if errors.Is(runErr, errTaskCancelled) || runErr.Error() == errTaskCancelled.Error() {
			t.status = taskStatusCancelled
		} else {
			t.status = taskStatusError
			raw := runErr.Error()
			dataDir := ""
			if m.state != nil {
				dataDir = m.state.env.DataDir
				if dataDir == "" {
					dataDir = m.state.paths.DataDir
				}
			}
			if dataDir != "" {
				raw = strings.ReplaceAll(raw, dataDir, "[data]")
			}
			t.errMsg = truncateString(raw, 1000)
			notifyFailure = true
		}
	} else {
		t.status = taskStatusDone
	}
	// 取消/失败时如果执行器返回了部分结果（如清理报告），一并保留方便前端展示。
	if result != nil && (t.status == taskStatusDone || t.status == taskStatusCancelled || t.status == taskStatusError) {
		t.result = result
		t.hasResult = true
	}

	launch, write := m.finalizeLocked(t)
	m.mu.Unlock()
	m.persistWrite(write)
	if notifyFailure {
		m.notifyFailureTask(t)
	}
	m.launch(launch)
}

func (m *taskManager) notifyFailureTask(t *taskRecord) {
	if !id.IsUlid(t.userID) {
		return
	}
	if m.state == nil {
		return
	}
	if err := m.state.taskNotifyFailure(t); err != nil {
		m.state.taskLogDebug("任务失败通知发送失败", zap.String("taskId", t.id), zap.Error(err))
	}
}

func (m *taskManager) cancelTaskLocked(userID, taskID string) (*taskView, *taskDBWrite) {
	t := m.tasks[taskID]
	if t == nil || t.userID != userID {
		return nil, nil
	}

	switch t.status {
	case taskStatusQueued:
		if queue := m.queues[userID]; queue != nil {
			idx := -1
			for i, queuedID := range queue {
				if queuedID == taskID {
					idx = i
					break
				}
			}
			if idx >= 0 {
				queue = append(queue[:idx], queue[idx+1:]...)
			}
			if len(queue) == 0 {
				delete(m.queues, userID)
			} else {
				m.queues[userID] = queue
			}
		}
		t.status = taskStatusCancelled
		t.cancelRequested = true
		t.finishedAt = taskI64Ptr(taskNowMs())
		m.flushEmitLocked(t)
		taskStopTimer(&t.persistTimer)
		write := m.writeRowLocked(t)
		m.armRetentionLocked(t, m.retentionDelay(t))
		view := taskToView(t)
		return &view, &write
	case taskStatusRunning:
		t.detail = "正在取消…"
		t.cancelRequested = true
		if t.cancel != nil {
			t.cancel()
		}
		m.flushEmitLocked(t)
		view := taskToView(t)
		return &view, nil
	default:
		view := taskToView(t)
		return &view, nil
	}
}

// cancelSessionTasks 取消绑定到指定外部会话的所有排队中/进行中任务。
func (m *taskManager) cancelSessionTasks(sessionID string) {
	if m == nil || sessionID == "" {
		return
	}
	writes := make([]taskDBWrite, 0)
	m.mu.Lock()
	for _, t := range m.tasks {
		if t.sessionID != sessionID {
			continue
		}
		if t.status != taskStatusQueued && t.status != taskStatusRunning {
			continue
		}
		if _, write := m.cancelTaskLocked(t.userID, t.id); write != nil {
			writes = append(writes, *write)
		}
	}
	m.mu.Unlock()
	for _, write := range writes {
		m.persistWrite(write)
	}
}

// waitSessionTasks 等待绑定到指定会话的任务退出执行器，最多等待 timeout。
func (m *taskManager) waitSessionTasks(sessionID string, timeout time.Duration) {
	if m == nil || sessionID == "" {
		return
	}
	deadline := time.Now().Add(timeout)
	for {
		m.mu.Lock()
		active := false
		for _, t := range m.tasks {
			if t.sessionID == sessionID &&
				(t.status == taskStatusQueued || t.status == taskStatusRunning) {
				active = true
				break
			}
		}
		m.mu.Unlock()
		if !active || time.Now().After(deadline) {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// taskStart 在后台启动一个任务；受每用户重任务/轻任务并发与队列约束。
func (s *serverState) taskStart(userID string, opts taskStartOptions, runner func(ctx *taskRunContext) (any, error)) *taskView {
	m := s.taskManager()
	if m == nil {
		return nil
	}
	ephemeral := opts.Ephemeral
	lightweight := ephemeral && (opts.Type == "search" || opts.Type == "search-scan" || opts.Type == "size")
	t := &taskRecord{
		id:          id.New(),
		userID:      userID,
		app:         opts.App,
		typeName:    opts.Type,
		title:       opts.Title,
		status:      taskStatusQueued,
		ephemeral:   ephemeral,
		lightweight: lightweight,
		sessionID:   opts.SessionID,
		createdAt:   taskNowMs(),
		runner:      runner,
	}
	// 先在不持锁的状态下写入任务历史，避免数据库 I/O 阻塞所有任务列表/进度更新。
	if !ephemeral && s.db != nil && m.state != nil {
		write := m.writeRowLocked(t)
		if err := taskRepoInsert(s.db, write); err != nil {
			s.taskLogWarn("任务记录写入失败", zap.String("taskId", t.id), zap.Error(err))
		} else if err := taskRepoTrim(s.db, userID, s.taskHistoryLimit()); err != nil {
			s.taskLogWarn("任务记录写入失败", zap.String("taskId", t.id), zap.Error(err))
		}
	}

	m.mu.Lock()
	m.tasks[t.id] = t
	m.queues[userID] = append(m.queues[userID], t.id)
	launch := m.scheduleLocked(userID)
	m.flushEmitLocked(t)
	view := taskToView(t)
	m.mu.Unlock()

	m.launch(launch)
	return &view
}

func (s *serverState) listTasks(userID string) []taskView {
	m := s.taskManager()
	if m == nil {
		return []taskView{}
	}
	limit := s.taskHistoryLimit()
	merged := make(map[string]taskView)
	if s.db != nil {
		rows, err := taskRepoList(s.db, userID, limit)
		if err != nil {
			s.taskLogWarn("任务历史读取失败", zap.Error(err))
		} else {
			for _, row := range rows {
				merged[row.ID] = taskRowToView(row)
			}
		}
	}
	m.mu.Lock()
	for _, t := range m.tasks {
		if t.userID == userID {
			merged[t.id] = taskToView(t)
		}
	}
	m.mu.Unlock()

	out := make([]taskView, 0, len(merged))
	for _, v := range merged {
		out = append(out, v)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt > out[j].CreatedAt
		}
		return out[i].ID > out[j].ID
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func (s *serverState) getTaskDetail(userID, taskID string) *taskDetailView {
	m := s.taskManager()
	if m == nil {
		return nil
	}
	m.mu.Lock()
	if t := m.tasks[taskID]; t != nil && t.userID == userID {
		detail := &taskDetailView{taskView: taskToView(t)}
		if t.hasResult {
			detail.Result = t.result
		}
		m.mu.Unlock()
		return detail
	}
	m.mu.Unlock()

	if s.db == nil {
		return nil
	}
	row, err := taskRepoFind(s.db, userID, taskID)
	if err != nil {
		s.taskLogWarn("任务详情读取失败", zap.String("taskId", taskID), zap.Error(err))
		return nil
	}
	if row == nil {
		return nil
	}
	return taskRowToDetail(row)
}

func (s *serverState) cancelTask(userID, taskID string) *taskView {
	m := s.taskManager()
	if m == nil {
		return nil
	}
	m.mu.Lock()
	view, write := m.cancelTaskLocked(userID, taskID)
	m.mu.Unlock()
	if write != nil {
		m.persistWrite(*write)
	}
	return view
}

func (s *serverState) removeTask(userID, taskID string) bool {
	m := s.taskManager()
	if m == nil {
		return false
	}
	m.mu.Lock()
	removed := false
	if t := m.tasks[taskID]; t != nil && t.userID == userID {
		if t.status == taskStatusQueued || t.status == taskStatusRunning {
			m.mu.Unlock()
			return false
		}
		taskStopTimer(&t.emitTimer)
		taskStopTimer(&t.persistTimer)
		taskStopTimer(&t.retentionTimer)
		delete(m.tasks, taskID)
		removed = true
	}
	m.mu.Unlock()

	if s.db != nil {
		n, err := taskRepoRemove(s.db, userID, taskID)
		if err != nil {
			s.taskLogWarn("任务删除失败", zap.String("taskId", taskID), zap.Error(err))
			return removed
		}
		return n > 0 || removed
	}
	return removed
}

func (s *serverState) clearFinishedTasks(userID string) int {
	m := s.taskManager()
	if m == nil {
		return 0
	}
	m.mu.Lock()
	for taskID, t := range m.tasks {
		if t.userID != userID {
			continue
		}
		if t.status == taskStatusQueued || t.status == taskStatusRunning {
			continue
		}
		taskStopTimer(&t.emitTimer)
		taskStopTimer(&t.persistTimer)
		taskStopTimer(&t.retentionTimer)
		delete(m.tasks, taskID)
	}
	m.mu.Unlock()

	if s.db == nil {
		return 0
	}
	n, err := taskRepoClearFinished(s.db, userID)
	if err != nil {
		s.taskLogWarn("任务历史清理失败", zap.Error(err))
		return 0
	}
	return int(n)
}

func (m *taskManager) hasPendingUser(userID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.tasks {
		if t.userID != userID {
			continue
		}
		if t.status == taskStatusQueued || t.status == taskStatusRunning {
			return true
		}
	}
	return false
}

func (m *taskManager) hasAnyPending() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.tasks {
		if t.status == taskStatusQueued || t.status == taskStatusRunning {
			return true
		}
	}
	return false
}

func taskWaitUntil(check func() bool, timeoutMs int) bool {
	if check() {
		return true
	}
	deadline := time.Now().Add(time.Duration(timeoutMs) * time.Millisecond)
	for {
		if check() {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		sleep := 50 * time.Millisecond
		if remaining := time.Until(deadline); remaining < sleep {
			sleep = remaining
		}
		if sleep <= 0 {
			return false
		}
		time.Sleep(sleep)
	}
}

// waitForUserTasks 等待某用户的任务全部停止；超时返回 false。
func (s *serverState) waitForUserTasks(userID string, timeoutMs int) bool {
	m := s.taskManager()
	if m == nil {
		return true
	}
	return taskWaitUntil(func() bool { return !m.hasPendingUser(userID) }, timeoutMs)
}

// cancelUserTasksAndWait 取消该用户所有排队/运行中的任务并等待停止。
func (s *serverState) cancelUserTasksAndWait(userID string, timeoutMs int) bool {
	m := s.taskManager()
	if m != nil {
		m.mu.Lock()
		var ids []string
		for _, t := range m.tasks {
			if t.userID != userID {
				continue
			}
			if t.status == taskStatusQueued || t.status == taskStatusRunning {
				ids = append(ids, t.id)
			}
		}
		var writes []taskDBWrite
		for _, taskID := range ids {
			if _, write := m.cancelTaskLocked(userID, taskID); write != nil {
				writes = append(writes, *write)
			}
		}
		m.mu.Unlock()
		for _, write := range writes {
			m.persistWrite(write)
		}
	}
	return s.waitForUserTasks(userID, timeoutMs)
}

// shutdownTasks 停止所有后台任务（优雅关闭时使用）。
func (s *serverState) shutdownTasks(timeoutMs int) bool {
	m := s.taskManager()
	if m == nil {
		return true
	}
	m.mu.Lock()
	type pendingTask struct{ userID, id string }
	var pending []pendingTask
	for _, t := range m.tasks {
		if t.status == taskStatusQueued || t.status == taskStatusRunning {
			pending = append(pending, pendingTask{userID: t.userID, id: t.id})
		}
	}
	var writes []taskDBWrite
	for _, p := range pending {
		if _, write := m.cancelTaskLocked(p.userID, p.id); write != nil {
			writes = append(writes, *write)
		}
	}
	m.mu.Unlock()
	for _, write := range writes {
		m.persistWrite(write)
	}
	return taskWaitUntil(func() bool { return !m.hasAnyPending() }, timeoutMs)
}

// markInterruptedTasks 把数据库中上次未完成的任务标成中断。
func (s *serverState) markInterruptedTasks() int {
	if s == nil || s.db == nil {
		return 0
	}
	n, err := taskRepoMarkInterrupted(s.db, taskNowMs())
	if err != nil {
		s.taskLogWarn("中断任务标记失败", zap.Error(err))
		return 0
	}
	return int(n)
}

// initTaskManager 初始化任务管理器并把上次未完成的任务标成中断（幂等）。
func (s *serverState) initTaskManager() {
	m := s.taskManager()
	if m == nil {
		return
	}
	m.initOnce.Do(func() {
		if s.db != nil {
			s.markInterruptedTasks()
		}
	})
}

// resetMemory 仅测试用：清空内存任务并停止定时器（模拟服务重启后的内存状态）。
func (m *taskManager) resetMemory() {
	if m == nil {
		return
	}
	m.mu.Lock()
	for _, t := range m.tasks {
		taskStopTimer(&t.emitTimer)
		taskStopTimer(&t.persistTimer)
		taskStopTimer(&t.retentionTimer)
		if t.cancel != nil {
			t.cancel()
			t.cancel = nil
		}
	}
	m.tasks = make(map[string]*taskRecord)
	m.queues = make(map[string][]string)
	m.running = make(map[string]map[string]struct{})
	m.mu.Unlock()
}
