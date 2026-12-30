package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/zxecsm/haven/backend/internal/config"
	"github.com/zxecsm/haven/backend/internal/db"
	"github.com/zxecsm/haven/backend/internal/utils/id"
)

type taskTestPush struct {
	UserID string
	Topic  string
	Data   any
}

type taskTestEnv struct {
	t      *testing.T
	dir    string
	paths  config.Paths
	env    config.Env
	store  *config.Store
	db     *db.DB
	state  *serverState
	engine *gin.Engine

	mu     sync.Mutex
	pushes []taskTestPush

	user   *db.UserRow
	cookie string
}

type taskTestResponse struct {
	Code   int
	Body   []byte
	Header http.Header
}

type taskTestGate struct {
	ch   chan struct{}
	once sync.Once
}

func taskTestNewGate() *taskTestGate {
	return &taskTestGate{ch: make(chan struct{})}
}

func (g *taskTestGate) close() {
	g.once.Do(func() { close(g.ch) })
}

func (g *taskTestGate) wait(ctx *taskRunContext) error {
	select {
	case <-g.ch:
		return nil
	case <-ctx.Done():
		return ctx.ThrowIfAborted()
	}
}

func taskTestNewEnv(t *testing.T, updateConfig func(*config.FileConfig) error) *taskTestEnv {
	t.Helper()
	dir := t.TempDir()
	paths := config.NewPaths(dir)
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	envCfg := config.Env{
		DataDir:      dir,
		LogLevel:     "silent",
		CookieSecure: "auto",
		TrustProxy:   "off",
	}
	store, err := config.NewStore(paths, envCfg)
	if err != nil {
		t.Fatal(err)
	}
	if updateConfig != nil {
		if _, err := store.Update(updateConfig); err != nil {
			t.Fatal(err)
		}
	}
	database, err := db.Open(paths.DBFile)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.Migrate(context.Background()); err != nil {
		_ = database.Close()
		t.Fatal(err)
	}
	e := &taskTestEnv{t: t, dir: dir, paths: paths, env: envCfg, store: store, db: database}
	user, err := database.Users.Create(context.Background(), db.CreateUserInput{
		ID:           id.New(),
		Username:     "taskuser",
		DisplayName:  "Task User",
		PasswordHash: "x",
		Role:         "member",
	})
	if err != nil {
		_ = database.Close()
		t.Fatal(err)
	}
	e.user = user
	e.state = newServerState(Deps{
		Env:    envCfg,
		Paths:  paths,
		Config: store,
		Logger: zap.NewNop(),
		DB:     database,
		PushToUser: func(userID, topic string, data any) {
			e.mu.Lock()
			defer e.mu.Unlock()
			e.pushes = append(e.pushes, taskTestPush{UserID: userID, Topic: topic, Data: data})
		},
	})
	sess, err := e.state.session.create(context.Background(), user.ID, sessionMeta{UserAgent: "task-test"})
	if err != nil {
		_ = database.Close()
		t.Fatal(err)
	}
	e.cookie = "sid=" + sess.Token
	e.engine = taskTestEngine(e.state)

	t.Cleanup(func() {
		e.state.shutdownTasks(1000)
		if m := e.state.taskManager(); m != nil {
			m.resetMemory()
		}
		_ = database.Close()
	})
	return e
}

func taskTestEngine(state *serverState) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(
		RequestIDMiddleware(),
		ErrorMiddleware(zap.NewNop()),
		BodyParserMiddleware(),
		state.session.attachUser(),
	)
	api := engine.Group("/api")
	state.registerTaskRoutes(api)
	return engine
}

func taskTestDo(engine *gin.Engine, method, path, cookie string, body any) *taskTestResponse {
	var reader io.Reader
	contentType := ""
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			panic(err)
		}
		reader = bytes.NewReader(data)
		contentType = "application/json"
	}
	req := httptest.NewRequest(method, path, reader)
	if req.Body == nil {
		req.Body = http.NoBody
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	res := rec.Result()
	resBody, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	return &taskTestResponse{Code: res.StatusCode, Body: resBody, Header: res.Header}
}

func (e *taskTestEnv) do(method, path string, body any) *taskTestResponse {
	return taskTestDo(e.engine, method, path, e.cookie, body)
}

func (r *taskTestResponse) decode(t *testing.T, dst any) {
	t.Helper()
	if err := json.Unmarshal(r.Body, dst); err != nil {
		t.Fatalf("decode json: %v body=%s", err, r.Body)
	}
}

func (r *taskTestResponse) mapBody(t *testing.T) map[string]any {
	t.Helper()
	var out map[string]any
	r.decode(t, &out)
	return out
}

func (r *taskTestResponse) problem(t *testing.T) ProblemDetails {
	t.Helper()
	var out ProblemDetails
	r.decode(t, &out)
	return out
}

func taskTestWait(t *testing.T, timeout time.Duration, check func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if check() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s (timeout %v)", msg, timeout)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (e *taskTestEnv) waitStatus(userID, taskID, want string) *taskDetailView {
	e.t.Helper()
	var got *taskDetailView
	taskTestWait(e.t, 2*time.Second, func() bool {
		got = e.state.getTaskDetail(userID, taskID)
		return got != nil && got.Status == want
	}, "task status "+want)
	return got
}

func taskTestStartDoneTask(e *taskTestEnv, title string, result any) *taskView {
	e.t.Helper()
	view := e.state.taskStart(e.user.ID, taskStartOptions{App: "files", Type: "copy", Title: title}, func(ctx *taskRunContext) (any, error) {
		return result, nil
	})
	if view == nil {
		e.t.Fatal("taskStart returned nil")
	}
	return view
}

func (e *taskTestEnv) snapshotPushes() []taskTestPush {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]taskTestPush(nil), e.pushes...)
}

func (e *taskTestEnv) pushesFor(topic string) []taskTestPush {
	all := e.snapshotPushes()
	var out []taskTestPush
	for _, p := range all {
		if p.Topic == topic {
			out = append(out, p)
		}
	}
	return out
}

func (e *taskTestEnv) taskViewsPushed() []taskView {
	all := e.snapshotPushes()
	var out []taskView
	for _, p := range all {
		if p.Topic != "tasks" {
			continue
		}
		if payload, ok := p.Data.(taskPushPayload); ok {
			out = append(out, payload.Task)
		}
	}
	return out
}

func (e *taskTestEnv) hasMemoryTask(taskID string) bool {
	m := e.state.taskManager()
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.tasks[taskID]
	return ok
}

func taskTestNotifyCount(t *testing.T, env *taskTestEnv, taskID string) int {
	t.Helper()
	var count int
	if err := env.db.SQL.QueryRow(
		"SELECT COUNT(*) FROM notification WHERE user_id = ? AND ref_id = ?",
		env.user.ID, taskID,
	).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func TestTaskQueueConcurrencyLimits(t *testing.T) {
	env := taskTestNewEnv(t, nil)
	gates := make([]*taskTestGate, 5)
	for i := range gates {
		gates[i] = taskTestNewGate()
		defer gates[i].close()
	}

	views := make([]*taskView, 5)
	for i := 0; i < 5; i++ {
		index := i
		gate := gates[i]
		views[i] = env.state.taskStart(env.user.ID, taskStartOptions{
			App:   "files",
			Type:  "copy",
			Title: fmt.Sprintf("复制-%d", index),
		}, func(ctx *taskRunContext) (any, error) {
			if err := gate.wait(ctx); err != nil {
				return nil, err
			}
			return map[string]any{"index": index}, nil
		})
		if views[i] == nil {
			t.Fatalf("taskStart %d returned nil", i)
		}
	}

	wantInitial := []string{taskStatusRunning, taskStatusRunning, taskStatusRunning, taskStatusQueued, taskStatusQueued}
	for i, want := range wantInitial {
		if views[i].Status != want {
			t.Fatalf("task %d initial status=%s want %s", i, views[i].Status, want)
		}
	}

	listRes := env.do(http.MethodGet, "/api/tasks", nil)
	if listRes.Code != http.StatusOK {
		t.Fatalf("list status=%d body=%s", listRes.Code, listRes.Body)
	}
	listBody := listRes.mapBody(t)
	if active, ok := listBody["active"].(float64); !ok || int(active) != 5 {
		t.Fatalf("active=%v want 5 (3 running + 2 queued)", listBody["active"])
	}

	gates[0].close()
	env.waitStatus(env.user.ID, views[0].ID, taskStatusDone)
	env.waitStatus(env.user.ID, views[3].ID, taskStatusRunning)
	if got := env.state.getTaskDetail(env.user.ID, views[4].ID); got == nil || got.Status != taskStatusQueued {
		t.Fatalf("task 4 should still be queued: %+v", got)
	}

	gates[1].close()
	env.waitStatus(env.user.ID, views[1].ID, taskStatusDone)
	env.waitStatus(env.user.ID, views[4].ID, taskStatusRunning)

	gates[2].close()
	gates[3].close()
	gates[4].close()
	for i := 0; i < 5; i++ {
		env.waitStatus(env.user.ID, views[i].ID, taskStatusDone)
	}
}

func TestTaskLightTasksUseSeparateConcurrencyLimit(t *testing.T) {
	env := taskTestNewEnv(t, nil)

	heavyGates := make([]*taskTestGate, 3)
	for i := range heavyGates {
		heavyGates[i] = taskTestNewGate()
		defer heavyGates[i].close()
	}
	for i := 0; i < 3; i++ {
		gate := heavyGates[i]
		view := env.state.taskStart(env.user.ID, taskStartOptions{App: "files", Type: "copy", Title: fmt.Sprintf("重任务%d", i)}, func(ctx *taskRunContext) (any, error) {
			if err := gate.wait(ctx); err != nil {
				return nil, err
			}
			return nil, nil
		})
		if view == nil || view.Status != taskStatusRunning {
			t.Fatalf("heavy task %d not running: %+v", i, view)
		}
	}

	lightGates := make([]*taskTestGate, 3)
	for i := range lightGates {
		lightGates[i] = taskTestNewGate()
		defer lightGates[i].close()
	}
	lightViews := make([]*taskView, 3)
	for i := 0; i < 3; i++ {
		gate := lightGates[i]
		lightViews[i] = env.state.taskStart(env.user.ID, taskStartOptions{
			App:       "files",
			Type:      "search",
			Title:     fmt.Sprintf("搜索%d", i),
			Ephemeral: true,
		}, func(ctx *taskRunContext) (any, error) {
			if err := gate.wait(ctx); err != nil {
				return nil, err
			}
			return map[string]any{"ok": true}, nil
		})
		if lightViews[i] == nil || !lightViews[i].Ephemeral {
			t.Fatalf("light task %d invalid: %+v", i, lightViews[i])
		}
	}
	if lightViews[0].Status != taskStatusRunning || lightViews[1].Status != taskStatusRunning || lightViews[2].Status != taskStatusQueued {
		t.Fatalf("light initial statuses=%s,%s,%s want running,running,queued",
			lightViews[0].Status, lightViews[1].Status, lightViews[2].Status)
	}

	lightGates[0].close()
	env.waitStatus(env.user.ID, lightViews[0].ID, taskStatusDone)
	env.waitStatus(env.user.ID, lightViews[2].ID, taskStatusRunning)

	lightGates[1].close()
	lightGates[2].close()
	for _, v := range lightViews {
		env.waitStatus(env.user.ID, v.ID, taskStatusDone)
	}

	for _, v := range lightViews {
		var count int
		if err := env.db.SQL.QueryRow("SELECT COUNT(*) FROM task WHERE id = ?", v.ID).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("ephemeral task %s was persisted", v.ID)
		}
	}

	for _, g := range heavyGates {
		g.close()
	}
	heavyViews := env.state.listTasks(env.user.ID)
	for _, v := range heavyViews {
		if v.Type == "copy" && (v.Status == taskStatusQueued || v.Status == taskStatusRunning) {
			env.waitStatus(env.user.ID, v.ID, taskStatusDone)
		}
	}
}

func TestTaskProgressPersistenceAndRoutes(t *testing.T) {
	env := taskTestNewEnv(t, nil)
	m := env.state.taskManager()
	m.progressEmitInterval = 20 * time.Millisecond
	m.progressPersistInterval = 20 * time.Millisecond

	ready := make(chan struct{})
	release := make(chan struct{})
	view := env.state.taskStart(env.user.ID, taskStartOptions{App: "files", Type: "copy", Title: "复制进度"}, func(ctx *taskRunContext) (any, error) {
		ctx.Set(taskProgressUpdate{
			FilesTotal: taskI64Ptr(10),
			BytesTotal: taskI64Ptr(1000),
			ItemsTotal: taskI64Ptr(2),
			FilesDone:  taskI64Ptr(3),
			BytesDone:  taskI64Ptr(300),
			ItemsDone:  taskI64Ptr(1),
			Detail:     taskStrPtr("复制中"),
		})
		longDetail := strings.Repeat("长", 600)
		ctx.Add(taskProgressAdd{
			Files:  2,
			Bytes:  100,
			Items:  1,
			Detail: taskStrPtr(longDetail),
		})
		close(ready)
		<-release
		return map[string]any{"copied": []string{"/task-source.txt"}}, nil
	})
	if view == nil || view.Status != taskStatusRunning || view.StartedAt == nil || view.CreatedAt <= 0 {
		t.Fatalf("started view unexpected: %+v", view)
	}
	<-ready

	detail := env.state.getTaskDetail(env.user.ID, view.ID)
	if detail == nil {
		t.Fatal("running task detail missing")
	}
	if detail.FilesDone != 5 || detail.BytesDone != 400 || detail.ItemsDone != 2 {
		t.Fatalf("progress counters=%d/%d/%d want 5/400/2", detail.FilesDone, detail.BytesDone, detail.ItemsDone)
	}
	if detail.FilesTotal == nil || *detail.FilesTotal != 10 || detail.BytesTotal == nil || *detail.BytesTotal != 1000 || detail.ItemsTotal == nil || *detail.ItemsTotal != 2 {
		t.Fatalf("progress totals wrong: %+v", detail.taskView)
	}
	if got := len([]rune(detail.Detail)); got != 500 {
		t.Fatalf("detail length=%d want 500", got)
	}
	if !strings.HasPrefix(detail.Detail, "长长长") {
		t.Fatalf("detail content unexpected: %q", detail.Detail)
	}

	taskTestWait(t, 2*time.Second, func() bool {
		row, err := taskRepoFind(env.db, env.user.ID, view.ID)
		if err != nil || row == nil {
			return false
		}
		return row.Status == taskStatusRunning && row.FilesDone == 5 && row.BytesDone == 400 && row.Detail != ""
	}, "throttled progress persisted while running")

	taskTestWait(t, 2*time.Second, func() bool {
		views := env.taskViewsPushed()
		for _, pushed := range views {
			if pushed.ID == view.ID && pushed.Status == taskStatusRunning && pushed.FilesDone == 5 {
				return true
			}
		}
		return false
	}, "throttled progress emitted while running")

	close(release)
	done := env.waitStatus(env.user.ID, view.ID, taskStatusDone)
	if done.FinishedAt == nil || done.Detail != "" || !done.HasResult {
		t.Fatalf("done detail unexpected: %+v", done.taskView)
	}
	if got, ok := done.Result.(map[string]any); !ok {
		t.Fatalf("done result type=%T want map", done.Result)
	} else {
		switch arr := got["copied"].(type) {
		case []string:
			if len(arr) != 1 || arr[0] != "/task-source.txt" {
				t.Fatalf("done result=%+v", got)
			}
		case []any:
			if len(arr) != 1 || arr[0] != "/task-source.txt" {
				t.Fatalf("done result=%+v", got)
			}
		default:
			t.Fatalf("done result copied type=%T", got["copied"])
		}
	}

	res := env.do(http.MethodGet, "/api/tasks/"+view.ID, nil)
	if res.Code != http.StatusOK {
		t.Fatalf("get task status=%d body=%s", res.Code, res.Body)
	}
	body := res.mapBody(t)
	if body["status"] != taskStatusDone || body["hasResult"] != true || body["ephemeral"] != false {
		t.Fatalf("get task body unexpected: %+v", body)
	}
	if body["filesDone"].(float64) != 5 || body["filesTotal"].(float64) != 10 {
		t.Fatalf("get task progress unexpected: %+v", body)
	}
	result, ok := body["result"].(map[string]any)
	if !ok {
		t.Fatalf("get task result missing: %+v", body)
	}
	copied, ok := result["copied"].([]any)
	if !ok || len(copied) != 1 || copied[0] != "/task-source.txt" {
		t.Fatalf("get task result unexpected: %+v", result)
	}

	list := env.do(http.MethodGet, "/api/tasks", nil)
	if list.Code != http.StatusOK {
		t.Fatalf("list status=%d", list.Code)
	}
	listBody := list.mapBody(t)
	if listBody["active"].(float64) != 0 {
		t.Fatalf("active=%v want 0", listBody["active"])
	}
	items := listBody["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("list items len=%d want 1", len(items))
	}

	invalid := env.do(http.MethodGet, "/api/tasks/not-a-ulid", nil)
	if invalid.Code != http.StatusBadRequest {
		t.Fatalf("invalid id status=%d body=%s", invalid.Code, invalid.Body)
	}
	problem := invalid.problem(t)
	if problem.Code != "VALIDATION_FAILED" || problem.Detail != "参数：任务 ID 不正确" {
		t.Fatalf("invalid id problem=%+v", problem)
	}

	missingID := id.New()
	missing := env.do(http.MethodGet, "/api/tasks/"+missingID, nil)
	if missing.Code != http.StatusNotFound || missing.problem(t).Detail != "任务不存在或已过期" {
		t.Fatalf("missing detail status=%d body=%s", missing.Code, missing.Body)
	}
	missingCancel := env.do(http.MethodPost, "/api/tasks/"+missingID+"/cancel", nil)
	if missingCancel.Code != http.StatusNotFound || missingCancel.problem(t).Detail != "任务不存在或已结束" {
		t.Fatalf("missing cancel status=%d body=%s", missingCancel.Code, missingCancel.Body)
	}
	missingDelete := env.do(http.MethodDelete, "/api/tasks/"+missingID, nil)
	if missingDelete.Code != http.StatusNotFound || missingDelete.problem(t).Detail != "任务不存在或仍在运行" {
		t.Fatalf("missing delete status=%d body=%s", missingDelete.Code, missingDelete.Body)
	}

	unauth := taskTestDo(env.engine, http.MethodGet, "/api/tasks", "", nil)
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauth list status=%d", unauth.Code)
	}

	row, err := taskRepoFind(env.db, env.user.ID, view.ID)
	if err != nil || row == nil {
		t.Fatalf("persisted row missing: %v", err)
	}
	if row.Status != taskStatusDone || !row.Result.Valid || !strings.Contains(row.Result.String, "task-source.txt") {
		t.Fatalf("persisted row unexpected: %+v result=%+v", row, row.Result)
	}
}

func TestTaskProgressDetailCanBeCleared(t *testing.T) {
	env := taskTestNewEnv(t, nil)
	m := env.state.taskManager()
	m.progressEmitInterval = 15 * time.Millisecond
	m.progressPersistInterval = 15 * time.Millisecond

	detailSet := make(chan struct{})
	clearNow := make(chan struct{})
	release := make(chan struct{})
	view := env.state.taskStart(env.user.ID, taskStartOptions{App: "files", Type: "copy", Title: "清空说明"}, func(ctx *taskRunContext) (any, error) {
		ctx.Set(taskProgressUpdate{Detail: taskStrPtr("处理中")})
		close(detailSet)
		<-clearNow
		ctx.Set(taskProgressUpdate{Detail: taskStrPtr("")})
		<-release
		return nil, nil
	})
	if view == nil {
		t.Fatal("taskStart nil")
	}
	<-detailSet
	taskTestWait(t, 2*time.Second, func() bool {
		row, err := taskRepoFind(env.db, env.user.ID, view.ID)
		return err == nil && row != nil && row.Status == taskStatusRunning && row.Detail == "处理中"
	}, "initial progress detail should persist")

	close(clearNow)
	taskTestWait(t, 2*time.Second, func() bool {
		detail := env.state.getTaskDetail(env.user.ID, view.ID)
		return detail != nil && detail.Status == taskStatusRunning && detail.Detail == ""
	}, "empty detail should clear in-memory task detail")
	taskTestWait(t, 2*time.Second, func() bool {
		row, err := taskRepoFind(env.db, env.user.ID, view.ID)
		return err == nil && row != nil && row.Status == taskStatusRunning && row.Detail == ""
	}, "empty detail should persist")

	close(release)
	env.waitStatus(env.user.ID, view.ID, taskStatusDone)
}

func TestTaskProgressThrottle(t *testing.T) {
	env := taskTestNewEnv(t, nil)
	m := env.state.taskManager()
	m.progressEmitInterval = 30 * time.Millisecond
	m.progressPersistInterval = 30 * time.Millisecond

	ready := make(chan struct{})
	release := make(chan struct{})
	view := env.state.taskStart(env.user.ID, taskStartOptions{App: "files", Type: "copy", Title: "节流"}, func(ctx *taskRunContext) (any, error) {
		for i := 0; i < 10; i++ {
			ctx.Set(taskProgressUpdate{
				FilesDone: taskI64Ptr(int64(i + 1)),
				Detail:    taskStrPtr(fmt.Sprintf("u%d", i)),
			})
		}
		close(ready)
		<-release
		return nil, nil
	})
	if view == nil {
		t.Fatal("taskStart nil")
	}
	<-ready

	taskTestWait(t, 2*time.Second, func() bool {
		for _, pushed := range env.taskViewsPushed() {
			if pushed.ID == view.ID && pushed.Status == taskStatusRunning && pushed.Detail == "u9" && pushed.FilesDone == 10 {
				return true
			}
		}
		return false
	}, "throttled emit did not fire with latest progress")

	for _, pushed := range env.taskViewsPushed() {
		if pushed.ID != view.ID || pushed.Status != taskStatusRunning {
			continue
		}
		if strings.HasPrefix(pushed.Detail, "u") && pushed.Detail != "u9" {
			t.Fatalf("unexpected intermediate progress emit: %+v", pushed)
		}
	}

	taskTestWait(t, 2*time.Second, func() bool {
		row, err := taskRepoFind(env.db, env.user.ID, view.ID)
		if err != nil || row == nil {
			return false
		}
		return row.Status == taskStatusRunning && row.FilesDone == 10 && row.Detail == "u9"
	}, "throttled persist did not store latest progress")

	close(release)
	done := env.waitStatus(env.user.ID, view.ID, taskStatusDone)
	if done.Detail != "" || done.FilesDone != 10 || done.HasResult {
		t.Fatalf("done detail unexpected: %+v", done.taskView)
	}
}

func TestTaskCancelQueuedAndRunning(t *testing.T) {
	env := taskTestNewEnv(t, nil)
	gates := make([]*taskTestGate, 4)
	for i := range gates {
		gates[i] = taskTestNewGate()
		defer gates[i].close()
	}
	views := make([]*taskView, 4)
	for i := 0; i < 4; i++ {
		gate := gates[i]
		index := i
		views[i] = env.state.taskStart(env.user.ID, taskStartOptions{App: "files", Type: "move", Title: fmt.Sprintf("move-%d", index)}, func(ctx *taskRunContext) (any, error) {
			if err := gate.wait(ctx); err != nil {
				return nil, err
			}
			return nil, nil
		})
	}
	if views[3].Status != taskStatusQueued {
		t.Fatalf("task 3 should be queued, got %s", views[3].Status)
	}

	cancelRes := env.do(http.MethodPost, "/api/tasks/"+views[3].ID+"/cancel", nil)
	if cancelRes.Code != http.StatusOK {
		t.Fatalf("cancel queued status=%d body=%s", cancelRes.Code, cancelRes.Body)
	}
	cancelBody := cancelRes.mapBody(t)
	if cancelBody["status"] != taskStatusCancelled || cancelBody["finishedAt"] == nil {
		t.Fatalf("cancel queued body unexpected: %+v", cancelBody)
	}
	row, err := taskRepoFind(env.db, env.user.ID, views[3].ID)
	if err != nil || row == nil || row.Status != taskStatusCancelled || row.FinishedAt == nil {
		t.Fatalf("queued cancel not persisted: row=%+v err=%v", row, err)
	}

	gates[0].close()
	env.waitStatus(env.user.ID, views[0].ID, taskStatusDone)
	time.Sleep(50 * time.Millisecond)
	if got := env.state.getTaskDetail(env.user.ID, views[3].ID); got == nil || got.Status != taskStatusCancelled {
		t.Fatalf("cancelled queued task changed status: %+v", got)
	}

	// 运行中的任务不能删除；取消后状态为 cancelled（即使 runner 返回错误）。
	runningGate := taskTestNewGate()
	defer runningGate.close()
	runningStarted := make(chan struct{})
	running := env.state.taskStart(env.user.ID, taskStartOptions{App: "files", Type: "copy", Title: "运行中取消"}, func(ctx *taskRunContext) (any, error) {
		close(runningStarted)
		select {
		case <-runningGate.ch:
			return nil, errors.New("runner failed after cancel")
		case <-ctx.Done():
			return nil, errors.New("runner observed cancel")
		}
	})
	<-runningStarted
	delRunning := env.do(http.MethodDelete, "/api/tasks/"+running.ID, nil)
	if delRunning.Code != http.StatusNotFound || delRunning.problem(t).Detail != "任务不存在或仍在运行" {
		t.Fatalf("delete running status=%d body=%s", delRunning.Code, delRunning.Body)
	}
	runCancelRes := env.do(http.MethodPost, "/api/tasks/"+running.ID+"/cancel", nil)
	if runCancelRes.Code != http.StatusOK {
		t.Fatalf("cancel running status=%d body=%s", runCancelRes.Code, runCancelRes.Body)
	}
	runCancelBody := runCancelRes.mapBody(t)
	if runCancelBody["status"] != taskStatusRunning || runCancelBody["detail"] != "正在取消…" {
		t.Fatalf("cancel running body unexpected: %+v", runCancelBody)
	}
	cancelled := env.waitStatus(env.user.ID, running.ID, taskStatusCancelled)
	if cancelled.Error != "" || cancelled.FinishedAt == nil || cancelled.Detail != "" {
		t.Fatalf("cancelled running detail unexpected: %+v", cancelled.taskView)
	}
	if taskTestNotifyCount(t, env, running.ID) != 0 {
		t.Fatal("cancelled task must not create failure notification")
	}

	// runner 通过 ThrowIfAborted 退出也会标记 cancelled。
	throwGate := taskTestNewGate()
	defer throwGate.close()
	throwStarted := make(chan struct{})
	throwTask := env.state.taskStart(env.user.ID, taskStartOptions{App: "files", Type: "size", Title: "ThrowIfAborted"}, func(ctx *taskRunContext) (any, error) {
		close(throwStarted)
		select {
		case <-throwGate.ch:
			return nil, nil
		case <-ctx.Done():
			return nil, ctx.ThrowIfAborted()
		}
	})
	<-throwStarted
	env.do(http.MethodPost, "/api/tasks/"+throwTask.ID+"/cancel", nil)
	env.waitStatus(env.user.ID, throwTask.ID, taskStatusCancelled)

	// 已取消任务可以删除。
	delDone := env.do(http.MethodDelete, "/api/tasks/"+views[3].ID, nil)
	if delDone.Code != http.StatusNoContent {
		t.Fatalf("delete cancelled status=%d body=%s", delDone.Code, delDone.Body)
	}
	afterDelete := env.do(http.MethodGet, "/api/tasks/"+views[3].ID, nil)
	if afterDelete.Code != http.StatusNotFound {
		t.Fatalf("get deleted status=%d", afterDelete.Code)
	}

	gates[1].close()
	gates[2].close()
	env.waitStatus(env.user.ID, views[1].ID, taskStatusDone)
	env.waitStatus(env.user.ID, views[2].ID, taskStatusDone)
}

func TestTaskErrorSanitizationAndFailureNotification(t *testing.T) {
	env := taskTestNewEnv(t, nil)
	taskID := ""
	view := env.state.taskStart(env.user.ID, taskStartOptions{App: "files", Type: "copy", Title: "失败任务标题"}, func(ctx *taskRunContext) (any, error) {
		return nil, fmt.Errorf("open %s/secret: %s", env.dir, strings.Repeat("x", 1500))
	})
	if view == nil {
		t.Fatal("taskStart nil")
	}
	taskID = view.ID
	done := env.waitStatus(env.user.ID, taskID, taskStatusError)
	if done.HasResult || done.FinishedAt == nil {
		t.Fatalf("error detail unexpected: %+v", done.taskView)
	}
	if strings.Contains(done.Error, env.dir) {
		t.Fatalf("error leaked data dir: %q", done.Error)
	}
	if !strings.Contains(done.Error, "open [data]/secret") {
		t.Fatalf("error not sanitized as expected: %q", done.Error)
	}
	if got := len([]rune(done.Error)); got > 1000 {
		t.Fatalf("error length=%d > 1000", got)
	}

	var kind, title, body, app, payload, dedupeKey, refType, refID string
	if err := env.db.SQL.QueryRow(`SELECT kind, title, body, app, payload, dedupe_key, ref_type, ref_id
       FROM notification WHERE user_id = ? AND ref_id = ?`, env.user.ID, taskID).Scan(
		&kind, &title, &body, &app, &payload, &dedupeKey, &refType, &refID,
	); err != nil {
		t.Fatalf("query failure notification: %v", err)
	}
	if kind != "task" || title != "任务失败" || app != "tasks" || dedupeKey != "task-failed:"+taskID || refType != "task" || refID != taskID {
		t.Fatalf("notification fields unexpected: kind=%s title=%s app=%s dedupe=%s ref=%s/%s",
			kind, title, app, dedupeKey, refType, refID)
	}
	if !strings.HasPrefix(body, "失败任务标题：open [data]/secret") {
		t.Fatalf("notification body unexpected: %q", body)
	}
	var payloadObj map[string]any
	if err := json.Unmarshal([]byte(payload), &payloadObj); err != nil {
		t.Fatalf("payload json: %v", err)
	}
	if payloadObj["taskId"] != taskID || payloadObj["taskType"] != "copy" {
		t.Fatalf("notification payload unexpected: %+v", payloadObj)
	}

	notifyPushes := env.pushesFor("notify")
	if len(notifyPushes) != 1 {
		t.Fatalf("notify pushes=%d want 1", len(notifyPushes))
	}
	event, ok := notifyPushes[0].Data.(notificationNotifyEvent)
	if !ok {
		t.Fatalf("notify push type=%T", notifyPushes[0].Data)
	}
	if event.Notification.Kind != "task" || event.Notification.Title != "任务失败" || event.Notification.RefID != taskID {
		t.Fatalf("notify push event unexpected: %+v", event.Notification)
	}
	if event.Notification.Payload["taskId"] != taskID {
		t.Fatalf("notify push payload unexpected: %+v", event.Notification.Payload)
	}

	// 同一任务未读去重合并，不新增第二行。
	err := env.state.taskNotifyFailure(&taskRecord{
		id:       taskID,
		userID:   env.user.ID,
		typeName: "copy",
		title:    "失败任务标题",
		errMsg:   "第二次失败",
	})
	if err != nil {
		t.Fatalf("dedupe notify failure: %v", err)
	}
	if count := taskTestNotifyCount(t, env, taskID); count != 1 {
		t.Fatalf("dedupe notification count=%d want 1", count)
	}
	if err := env.db.SQL.QueryRow("SELECT body FROM notification WHERE user_id = ? AND ref_id = ?", env.user.ID, taskID).Scan(&body); err != nil {
		t.Fatal(err)
	}
	if body != "失败任务标题：第二次失败" {
		t.Fatalf("updated notification body=%q", body)
	}
}

func TestTaskHistoryTrimAndClearFinished(t *testing.T) {
	env := taskTestNewEnv(t, func(cfg *config.FileConfig) error {
		cfg.Limits.Tasks.History = 3
		return nil
	})
	views := make([]*taskView, 0, 5)
	for i := 0; i < 5; i++ {
		view := taskTestStartDoneTask(env, fmt.Sprintf("历史-%d", i), map[string]any{"n": i})
		views = append(views, view)
		env.waitStatus(env.user.ID, view.ID, taskStatusDone)
		time.Sleep(3 * time.Millisecond)
	}

	var dbCount int
	if err := env.db.SQL.QueryRow("SELECT COUNT(*) FROM task WHERE user_id = ?", env.user.ID).Scan(&dbCount); err != nil {
		t.Fatal(err)
	}
	if dbCount != 3 {
		t.Fatalf("db task count=%d want 3", dbCount)
	}
	for _, old := range views[:2] {
		row, err := taskRepoFind(env.db, env.user.ID, old.ID)
		if err != nil {
			t.Fatal(err)
		}
		if row != nil {
			t.Fatalf("trimmed task %s still in DB", old.ID)
		}
	}
	for _, kept := range views[2:] {
		row, err := taskRepoFind(env.db, env.user.ID, kept.ID)
		if err != nil || row == nil {
			t.Fatalf("kept task %s missing from DB: %v", kept.ID, err)
		}
	}
	listRes := env.do(http.MethodGet, "/api/tasks", nil)
	if listRes.Code != http.StatusOK {
		t.Fatalf("list status=%d", listRes.Code)
	}
	items := listRes.mapBody(t)["items"].([]any)
	if len(items) != 3 {
		t.Fatalf("list items=%d want 3", len(items))
	}
	if items[0].(map[string]any)["id"] != views[4].ID {
		t.Fatalf("newest task not first: %+v", items[0])
	}

	clearRes := env.do(http.MethodDelete, "/api/tasks/finished", nil)
	if clearRes.Code != http.StatusOK {
		t.Fatalf("clear finished status=%d", clearRes.Code)
	}
	if removed := clearRes.mapBody(t)["removed"].(float64); int(removed) != 3 {
		t.Fatalf("clear removed=%v want 3", removed)
	}
	if err := env.db.SQL.QueryRow("SELECT COUNT(*) FROM task WHERE user_id = ?", env.user.ID).Scan(&dbCount); err != nil {
		t.Fatal(err)
	}
	if dbCount != 0 {
		t.Fatalf("after clear db task count=%d", dbCount)
	}
	if list := env.state.listTasks(env.user.ID); len(list) != 0 {
		t.Fatalf("after clear list len=%d want 0", len(list))
	}

	one := taskTestStartDoneTask(env, "保留", nil)
	two := taskTestStartDoneTask(env, "删除", map[string]any{"ok": true})
	env.waitStatus(env.user.ID, one.ID, taskStatusDone)
	env.waitStatus(env.user.ID, two.ID, taskStatusDone)

	del := env.do(http.MethodDelete, "/api/tasks/"+two.ID, nil)
	if del.Code != http.StatusNoContent || len(del.Body) != 0 {
		t.Fatalf("delete done status=%d body=%s", del.Code, del.Body)
	}
	if got := env.do(http.MethodGet, "/api/tasks/"+two.ID, nil); got.Code != http.StatusNotFound {
		t.Fatalf("get deleted status=%d", got.Code)
	}
	if list := env.do(http.MethodGet, "/api/tasks", nil).mapBody(t)["items"].([]any); len(list) != 1 {
		t.Fatalf("list after delete len=%d want 1", len(list))
	}
	clearOne := env.do(http.MethodDelete, "/api/tasks/finished", nil)
	if clearOne.Code != http.StatusOK || int(clearOne.mapBody(t)["removed"].(float64)) != 1 {
		t.Fatalf("clear one status=%d body=%s", clearOne.Code, clearOne.Body)
	}
}

func TestTaskInterruptedStartupAndDBRestart(t *testing.T) {
	env := taskTestNewEnv(t, nil)
	doneView := taskTestStartDoneTask(env, "重启前已完成", map[string]any{"copied": []string{"/a"}})
	env.waitStatus(env.user.ID, doneView.ID, taskStatusDone)
	env.state.taskManager().resetMemory()

	now := time.Now().UnixMilli()
	staleRunning := id.New()
	staleQueued := id.New()
	staleDone := id.New()
	insertStale := func(row taskDBWrite) {
		t.Helper()
		if err := taskRepoInsert(env.db, row); err != nil {
			t.Fatal(err)
		}
	}
	insertStale(taskDBWrite{
		ID: staleRunning, UserID: env.user.ID, App: "files", Type: "copy", Title: "重启前运行",
		Status: taskStatusRunning, FilesDone: 3, BytesDone: 1024,
		CreatedAt: now - 2000, StartedAt: taskI64Ptr(now - 2000),
	})
	insertStale(taskDBWrite{
		ID: staleQueued, UserID: env.user.ID, App: "files", Type: "move", Title: "重启前排队",
		Status: taskStatusQueued, CreatedAt: now - 1500,
	})
	insertStale(taskDBWrite{
		ID: staleDone, UserID: env.user.ID, App: "files", Type: "copy", Title: "历史已完成",
		Status: taskStatusDone, CreatedAt: now - 1000, StartedAt: taskI64Ptr(now - 1000), FinishedAt: taskI64Ptr(now - 500),
	})

	state2 := newServerState(Deps{
		Env:    env.env,
		Paths:  env.paths,
		Config: env.store,
		Logger: zap.NewNop(),
		DB:     env.db,
		PushToUser: func(userID, topic string, data any) {
			env.mu.Lock()
			defer env.mu.Unlock()
			env.pushes = append(env.pushes, taskTestPush{UserID: userID, Topic: topic, Data: data})
		},
	})
	t.Cleanup(func() {
		state2.shutdownTasks(1000)
		if m := state2.taskManager(); m != nil {
			m.resetMemory()
		}
	})
	state2.initTaskManager()
	state2.initTaskManager() // 幂等

	for _, staleID := range []string{staleRunning, staleQueued} {
		row, err := taskRepoFind(env.db, env.user.ID, staleID)
		if err != nil || row == nil {
			t.Fatalf("stale row %s missing: %v", staleID, err)
		}
		if row.Status != taskStatusInterrupted || row.FinishedAt == nil {
			t.Fatalf("stale row %s not interrupted: %+v", staleID, row)
		}
	}
	rowDone, err := taskRepoFind(env.db, env.user.ID, staleDone)
	if err != nil || rowDone == nil || rowDone.Status != taskStatusDone {
		t.Fatalf("done row changed by markInterrupted: %+v err=%v", rowDone, err)
	}
	if n := state2.markInterruptedTasks(); n != 0 {
		t.Fatalf("second markInterrupted=%d want 0", n)
	}

	engine2 := taskTestEngine(state2)
	getDone := taskTestDo(engine2, http.MethodGet, "/api/tasks/"+doneView.ID, env.cookie, nil)
	if getDone.Code != http.StatusOK {
		t.Fatalf("restart get done status=%d body=%s", getDone.Code, getDone.Body)
	}
	doneBody := getDone.mapBody(t)
	if doneBody["status"] != taskStatusDone || doneBody["hasResult"] != true {
		t.Fatalf("restart get done body unexpected: %+v", doneBody)
	}
	if result, ok := doneBody["result"].(map[string]any); !ok || result["copied"] == nil {
		t.Fatalf("restart get done result unexpected: %+v", doneBody["result"])
	}
	getStale := taskTestDo(engine2, http.MethodGet, "/api/tasks/"+staleRunning, env.cookie, nil)
	if getStale.Code != http.StatusOK {
		t.Fatalf("restart get stale status=%d body=%s", getStale.Code, getStale.Body)
	}
	staleBody := getStale.mapBody(t)
	if staleBody["status"] != taskStatusInterrupted || staleBody["finishedAt"] == nil || staleBody["ephemeral"] != false {
		t.Fatalf("restart get stale body unexpected: %+v", staleBody)
	}
	listRes := taskTestDo(engine2, http.MethodGet, "/api/tasks", env.cookie, nil)
	if listRes.Code != http.StatusOK {
		t.Fatalf("restart list status=%d", listRes.Code)
	}
	if items := listRes.mapBody(t)["items"].([]any); len(items) < 4 {
		t.Fatalf("restart list items=%d want >=4", len(items))
	}
}

func TestTaskEphemeralAndMemoryRetention(t *testing.T) {
	env := taskTestNewEnv(t, nil)
	m := env.state.taskManager()
	m.ephemeralRetention = 40 * time.Millisecond
	m.memoryRetention = 50 * time.Millisecond

	ephView := env.state.taskStart(env.user.ID, taskStartOptions{
		App: "files", Type: "size", Title: "目录大小", Ephemeral: true,
	}, func(ctx *taskRunContext) (any, error) {
		return map[string]any{"bytes": 123}, nil
	})
	if ephView == nil || !ephView.Ephemeral {
		t.Fatalf("ephemeral view unexpected: %+v", ephView)
	}
	done := env.waitStatus(env.user.ID, ephView.ID, taskStatusDone)
	if !done.Ephemeral || !done.HasResult {
		t.Fatalf("ephemeral done unexpected: %+v", done.taskView)
	}
	row, err := taskRepoFind(env.db, env.user.ID, ephView.ID)
	if err != nil || row != nil {
		t.Fatalf("ephemeral task persisted: row=%+v err=%v", row, err)
	}
	clear := env.do(http.MethodDelete, "/api/tasks/finished", nil)
	if clear.Code != http.StatusOK || int(clear.mapBody(t)["removed"].(float64)) != 0 {
		t.Fatalf("clear ephemeral status=%d body=%s", clear.Code, clear.Body)
	}
	if got := env.do(http.MethodGet, "/api/tasks/"+ephView.ID, nil); got.Code != http.StatusNotFound {
		t.Fatalf("ephemeral task not cleared: %d", got.Code)
	}

	// 临时任务完成后经过短保留时间从内存移除。
	eph2 := env.state.taskStart(env.user.ID, taskStartOptions{
		App: "files", Type: "search", Title: "搜索临时", Ephemeral: true,
	}, func(ctx *taskRunContext) (any, error) {
		return []string{"/a"}, nil
	})
	env.waitStatus(env.user.ID, eph2.ID, taskStatusDone)
	taskTestWait(t, 2*time.Second, func() bool { return !env.hasMemoryTask(eph2.ID) }, "ephemeral retention cleanup")
	if got := env.state.getTaskDetail(env.user.ID, eph2.ID); got != nil {
		t.Fatalf("ephemeral complete task should expire entirely: %+v", got)
	}

	// 持久化任务内存回收后仍可从数据库读取。
	persisted := taskTestStartDoneTask(env, "持久化保留", map[string]any{"saved": true})
	env.waitStatus(env.user.ID, persisted.ID, taskStatusDone)
	taskTestWait(t, 2*time.Second, func() bool { return !env.hasMemoryTask(persisted.ID) }, "persistent memory retention cleanup")
	fromDB := env.state.getTaskDetail(env.user.ID, persisted.ID)
	if fromDB == nil || fromDB.Status != taskStatusDone || !fromDB.HasResult {
		t.Fatalf("persisted task not readable from DB after memory retention: %+v", fromDB)
	}
	if _, ok := fromDB.Result.(map[string]any); !ok {
		t.Fatalf("persisted result type=%T want map", fromDB.Result)
	}
}

func TestTaskQueuedEphemeralCancelUsesEphemeralRetention(t *testing.T) {
	env := taskTestNewEnv(t, nil)
	m := env.state.taskManager()
	m.ephemeralRetention = 40 * time.Millisecond
	m.memoryRetention = 800 * time.Millisecond

	gates := make([]*taskTestGate, taskMaxConcurrent)
	for i := range gates {
		gates[i] = taskTestNewGate()
		defer gates[i].close()
		gate := gates[i]
		view := env.state.taskStart(env.user.ID, taskStartOptions{
			App: "files", Type: "copy", Title: fmt.Sprintf("占用-%d", i),
		}, func(ctx *taskRunContext) (any, error) {
			if err := gate.wait(ctx); err != nil {
				return nil, err
			}
			return nil, nil
		})
		if view == nil || view.Status != taskStatusRunning {
			t.Fatalf("blocking task %d not running: %+v", i, view)
		}
	}

	queued := env.state.taskStart(env.user.ID, taskStartOptions{
		App: "files", Type: "copy", Title: "排队临时任务", Ephemeral: true,
	}, func(ctx *taskRunContext) (any, error) {
		return nil, nil
	})
	if queued == nil || queued.Status != taskStatusQueued {
		t.Fatalf("ephemeral task should be queued: %+v", queued)
	}
	cancelRes := env.do(http.MethodPost, "/api/tasks/"+queued.ID+"/cancel", nil)
	if cancelRes.Code != http.StatusOK {
		t.Fatalf("cancel queued ephemeral status=%d body=%s", cancelRes.Code, cancelRes.Body)
	}
	if body := cancelRes.mapBody(t); body["status"] != taskStatusCancelled {
		t.Fatalf("cancel queued ephemeral body unexpected: %+v", body)
	}
	taskTestWait(t, 500*time.Millisecond, func() bool {
		return !env.hasMemoryTask(queued.ID)
	}, "cancelled queued ephemeral task should expire with ephemeral retention")
}

func TestTaskWaitCancelUserAndShutdown(t *testing.T) {
	env := taskTestNewEnv(t, nil)
	user2, err := env.db.Users.Create(context.Background(), db.CreateUserInput{
		ID:           id.New(),
		Username:     "taskuser2",
		DisplayName:  "Task User 2",
		PasswordHash: "x",
		Role:         "member",
	})
	if err != nil {
		t.Fatal(err)
	}

	makeBlocked := func(userID string, title string) (*taskView, *taskTestGate) {
		gate := taskTestNewGate()
		view := env.state.taskStart(userID, taskStartOptions{App: "files", Type: "copy", Title: title}, func(ctx *taskRunContext) (any, error) {
			if err := gate.wait(ctx); err != nil {
				return nil, err
			}
			return nil, nil
		})
		if view == nil || view.Status != taskStatusRunning {
			t.Fatalf("blocked task %s not running: %+v", title, view)
		}
		return view, gate
	}

	var user1Views []*taskView
	var gates []*taskTestGate
	defer func() {
		for _, g := range gates {
			g.close()
		}
	}()
	for i := 0; i < 3; i++ {
		view, gate := makeBlocked(env.user.ID, fmt.Sprintf("u1-%d", i))
		user1Views = append(user1Views, view)
		gates = append(gates, gate)
	}
	user2View, user2Gate := makeBlocked(user2.ID, "u2-0")
	gates = append(gates, user2Gate)

	if env.state.waitForUserTasks(env.user.ID, 20) {
		t.Fatal("waitForUserTasks should time out while tasks are running")
	}
	if env.state.waitForUserTasks(env.user.ID, 0) {
		t.Fatal("waitForUserTasks timeout 0 should be false")
	}
	if !env.state.cancelUserTasksAndWait(env.user.ID, 2000) {
		t.Fatal("cancelUserTasksAndWait should stop user1 tasks")
	}
	for _, v := range user1Views {
		got := env.state.getTaskDetail(env.user.ID, v.ID)
		if got == nil || got.Status != taskStatusCancelled {
			t.Fatalf("user1 task %s status=%+v want cancelled", v.ID, got)
		}
	}
	gotUser2 := env.state.getTaskDetail(user2.ID, user2View.ID)
	if gotUser2 == nil || gotUser2.Status != taskStatusRunning {
		t.Fatalf("user2 task should still be running: %+v", gotUser2)
	}
	if env.state.waitForUserTasks(user2.ID, 20) {
		t.Fatal("user2 still pending, wait should be false")
	}
	if !env.state.shutdownTasks(2000) {
		t.Fatal("shutdownTasks should stop all tasks")
	}
	gotUser2 = env.state.getTaskDetail(user2.ID, user2View.ID)
	if gotUser2 == nil || gotUser2.Status != taskStatusCancelled {
		t.Fatalf("user2 task after shutdown status=%+v want cancelled", gotUser2)
	}
	if !env.state.shutdownTasks(100) {
		t.Fatal("shutdownTasks with no pending should return true")
	}
	if !env.state.waitForUserTasks(env.user.ID, 10) {
		t.Fatal("no pending user tasks should wait true")
	}
}

func TestTaskMemoryOnlyAndNilStateSafety(t *testing.T) {
	state := newServerState(Deps{Env: config.Env{LogLevel: "silent"}})
	t.Cleanup(func() {
		state.shutdownTasks(100)
		if m := state.taskManager(); m != nil {
			m.resetMemory()
		}
	})
	userID := id.New()
	view := state.taskStart(userID, taskStartOptions{App: "system", Type: "memory", Title: "纯内存任务"}, func(ctx *taskRunContext) (any, error) {
		ctx.Set(taskProgressUpdate{FilesDone: taskI64Ptr(1), FilesTotal: taskI64Ptr(2), Detail: taskStrPtr("内存")})
		return "ok", nil
	})
	if view == nil || view.Status != taskStatusRunning {
		t.Fatalf("memory-only start view unexpected: %+v", view)
	}
	if !state.waitForUserTasks(userID, 2000) {
		t.Fatal("memory-only task did not finish")
	}
	detail := state.getTaskDetail(userID, view.ID)
	if detail == nil || detail.Status != taskStatusDone || detail.Result != "ok" {
		t.Fatalf("memory-only detail unexpected: %+v", detail)
	}
	if list := state.listTasks(userID); len(list) != 1 {
		t.Fatalf("memory-only list len=%d want 1", len(list))
	}
	if !state.removeTask(userID, view.ID) {
		t.Fatal("memory-only remove finished should succeed")
	}
	if got := state.getTaskDetail(userID, view.ID); got != nil {
		t.Fatalf("removed memory-only task still visible: %+v", got)
	}
	if !state.shutdownTasks(100) {
		t.Fatal("shutdown memory-only state should succeed")
	}

	var nilState *serverState
	if nilState.taskStart(userID, taskStartOptions{App: "system", Type: "x", Title: "nil"}, func(ctx *taskRunContext) (any, error) {
		return nil, nil
	}) != nil {
		t.Fatal("nil state taskStart should return nil")
	}
	if len(nilState.listTasks(userID)) != 0 {
		t.Fatal("nil state listTasks should be empty")
	}
	if !nilState.waitForUserTasks(userID, 0) || !nilState.cancelUserTasksAndWait(userID, 0) || !nilState.shutdownTasks(0) {
		t.Fatal("nil state waits should return true")
	}
	if nilState.markInterruptedTasks() != 0 {
		t.Fatal("nil state markInterruptedTasks should be 0")
	}
	nilState.initTaskManager()
}
