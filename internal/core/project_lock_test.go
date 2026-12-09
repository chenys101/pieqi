package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"pieqi/internal/model"

	"go.uber.org/zap"
)

// projectLockTestDir 建临时目录。与 newTestTaskStore 同口径落在仓库 build/：
// 沙箱常写不了系统 Temp，t.TempDir 会直接 Access denied。
func projectLockTestDir(t *testing.T) string {
	t.Helper()
	base := os.Getenv("PIEQI_TEST_TMP")
	if base == "" {
		wd, err := os.Getwd()
		if err != nil {
			t.Fatalf("cwd: %v", err)
		}
		base = filepath.Clean(filepath.Join(wd, "..", "..", "build"))
	}
	dir, err := os.MkdirTemp(base, "pieqi-lock-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// TestProjectLockSerializesSameProject 覆盖 AC-6.1：同一 ProjectPath 的两个 turn
// 串行执行，第二个必须等第一个释放后才开始，完成顺序与获取顺序一致。
func TestProjectLockSerializesSameProject(t *testing.T) {
	root := projectLockTestDir(t)
	project := filepath.Join(root, "proj")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatalf("mkdir project: %v", err)
	}
	pl := NewProjectLock(root, zap.NewNop())

	tr, store, _, _ := newTestTaskRunner(t)
	tr.SetProjectLock(pl, 5*time.Second)
	newBotTask := func(prompt string) *model.Task {
		task, err := store.Create(&model.Task{
			ProjectID: "proj", ProjectPath: project, OriginBotID: "bot-a",
			Source: model.SourceIM, Prompt: prompt,
		})
		if err != nil {
			t.Fatalf("create task: %v", err)
		}
		return task
	}
	taskA := newBotTask("turn a")
	taskB := newBotTask("turn b")

	var mu sync.Mutex
	var order []string
	var aHolding atomic.Bool

	startedA := make(chan struct{})
	doneA := make(chan struct{})
	go func() {
		defer close(doneA)
		if !tr.acquireTurnLock(taskA) {
			t.Errorf("turn-a acquireTurnLock = false")
			return
		}
		aHolding.Store(true)
		mu.Lock()
		order = append(order, "turn-a")
		mu.Unlock()
		close(startedA)
		time.Sleep(150 * time.Millisecond)
		aHolding.Store(false)
		tr.releaseTurnLock(taskA.ID)
	}()

	<-startedA
	// A 仍在持有：B 现在去拿必须等（若实现是进程内 mutex 或没真正加锁，这里会立刻成功）。
	if !tr.acquireTurnLock(taskB) {
		t.Fatal("turn-b acquireTurnLock = false")
	}
	if aHolding.Load() {
		t.Fatal("turn-b acquired the lock while turn-a still held it")
	}
	mu.Lock()
	order = append(order, "turn-b")
	mu.Unlock()
	tr.releaseTurnLock(taskB.ID)
	<-doneA

	mu.Lock()
	got := strings.Join(order, ",")
	mu.Unlock()
	if got != "turn-a,turn-b" {
		t.Fatalf("order = %q, want %q", got, "turn-a,turn-b")
	}
}

// TestProjectLockSkipsNonBotTask 记录 design §5.5 的回滚边界：锁只服务 bot 对话
// 任务（在 ProjectPath 原地执行）；面板任务各有独立 worktree，不得被串行化。
func TestProjectLockSkipsNonBotTask(t *testing.T) {
	root := projectLockTestDir(t)
	project := filepath.Join(root, "proj")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatalf("mkdir project: %v", err)
	}
	pl := NewProjectLock(root, zap.NewNop())
	tr, store, _, _ := newTestTaskRunner(t)
	tr.SetProjectLock(pl, 3*time.Second)

	botTask, err := store.Create(&model.Task{
		ProjectID: "proj", ProjectPath: project, OriginBotID: "bot-a", Prompt: "bot",
	})
	if err != nil {
		t.Fatalf("create bot task: %v", err)
	}
	panelTask, err := store.Create(&model.Task{ProjectID: "proj", ProjectPath: project, Prompt: "panel"})
	if err != nil {
		t.Fatalf("create panel task: %v", err)
	}
	if !tr.acquireTurnLock(botTask) {
		t.Fatal("bot task should acquire project lock")
	}
	defer tr.releaseTurnLock(botTask.ID)
	if !tr.acquireTurnLock(panelTask) {
		t.Fatal("panel task must not wait on the project lock")
	}
	if h := tr.turnLocks[panelTask.ID]; h != nil {
		t.Fatal("panel task must not hold a project lock")
	}
}

// TestProjectLockReleasedOnWaitingInput 覆盖 AC-6.2：turn 进入 waiting_input
// 即释放锁，第二个 turn 随即开始执行（不必等第一个完成）。
func TestProjectLockReleasedOnWaitingInput(t *testing.T) {
	tr, store, _, _ := newTestTaskRunner(t)
	root := projectLockTestDir(t)
	pl := NewProjectLock(root, zap.NewNop())
	tr.SetProjectLock(pl, 3*time.Second)

	project := filepath.Join(root, "proj")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatalf("mkdir project: %v", err)
	}
	newBotTask := func(prompt string) *model.Task {
		task, err := store.Create(&model.Task{
			ProjectID: "proj", ProjectPath: project, OriginBotID: "bot-a",
			Source: model.SourceIM, Prompt: prompt,
		})
		if err != nil {
			t.Fatalf("create task: %v", err)
		}
		return task
	}
	taskA := newBotTask("turn a")
	taskB := newBotTask("turn b")

	// A 开始执行并持有项目锁。
	if !tr.acquireTurnLock(taskA) {
		t.Fatal("turn-a should acquire project lock")
	}
	// A 还在跑：锁确实被占着（B 拿不到）。
	if h, err := pl.Acquire(context.Background(), project, 120*time.Millisecond); err == nil {
		h.Release()
		t.Fatal("lock must still be held while turn-a is running")
	} else if !errors.Is(err, ErrProjectLockTimeout) {
		t.Fatalf("unexpected acquire error: %v", err)
	}

	// A 进入 waiting_input（approval）：状态落盘后应立即释放。
	tr.setWaitingInput(taskA.ID, "req-1", "Bash", "ls")
	first, ok := store.Get(taskA.ID)
	if !ok || first.Status != model.TaskWaitingInput {
		t.Fatalf("firstStatus = %v, want waiting_input", first.Status)
	}

	// B 必须能立刻拿到锁 —— 不能等 A 完成（A 的进程还活在审批上）。
	secondStarted := make(chan struct{})
	go func() {
		if tr.acquireTurnLock(taskB) {
			close(secondStarted)
		}
	}()
	select {
	case <-secondStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("secondStarted = false: lock not released on waiting_input")
	}
	if cur, _ := store.Get(taskA.ID); cur.Status != model.TaskWaitingInput {
		t.Errorf("firstStatus changed to %v while turn-b started", cur.Status)
	}
	tr.releaseTurnLock(taskB.ID)
}

// TestProjectLockParallelDifferentProjects 覆盖 AC-6.3：不同 ProjectPath 的两个
// turn 并行，总耗时不超过单次的 1.5 倍。
func TestProjectLockParallelDifferentProjects(t *testing.T) {
	root := projectLockTestDir(t)
	pl := NewProjectLock(root, zap.NewNop())
	p1 := filepath.Join(root, "p1")
	p2 := filepath.Join(root, "p2")
	for _, p := range []string{p1, p2} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", p, err)
		}
	}

	const work = 200 * time.Millisecond
	hold := func(project string) {
		h, err := pl.Acquire(context.Background(), project, 5*time.Second)
		if err != nil {
			t.Errorf("acquire %s: %v", project, err)
			return
		}
		time.Sleep(work)
		h.Release()
	}

	// 预热（建目录 / 首次 open 的开销不计入比较）。
	hold(p1)

	start := time.Now()
	hold(p1)
	single := time.Since(start)

	start = time.Now()
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); hold(p1) }()
	go func() { defer wg.Done(); hold(p2) }()
	wg.Wait()
	elapsed := time.Since(start)

	if elapsed >= single*3/2 {
		t.Fatalf("elapsed = %v, single = %v; want elapsed < single*1.5 (different projects must not block each other)", elapsed, single)
	}
}

// TestProjectLockUsesOSFileLock 覆盖 AC-6.4：锁必须是 OS 级文件锁，不是进程内 mutex。
// 验法是源码观测（requirement.md UC-6 AC-6.4）：平台分叉文件里必须出现真正的系统锁调用。
func TestProjectLockUsesOSFileLock(t *testing.T) {
	cases := []struct {
		file string
		want []string
	}{
		{"project_lock_unix.go", []string{"Flock", "LOCK_EX", "LOCK_NB"}},
		{"project_lock_windows.go", []string{"LockFileEx", "LOCKFILE_EXCLUSIVE_LOCK", "golang.org/x/sys/windows"}},
	}
	for _, c := range cases {
		raw, err := os.ReadFile(c.file)
		if err != nil {
			t.Fatalf("read %s: %v", c.file, err)
		}
		src := string(raw)
		for _, want := range c.want {
			if !strings.Contains(src, want) {
				t.Errorf("%s does not contain %q (must use an OS file lock)", c.file, want)
			}
		}
	}
}
