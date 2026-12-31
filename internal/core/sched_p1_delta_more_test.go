package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"pieqi/internal/model"
	"pieqi/internal/sandbox"

	"go.uber.org/zap"
)

func TestDoctorUnhealthyGate_BackoffBoundedAndRecovers(t *testing.T) {
	tr, _, _, _ := newTestTaskRunner(t)
	sb := &model.Task{ID: "sb", SandboxMode: model.SandboxModeSandbox}
	plain := &model.Task{ID: "plain"}

	if err := tr.sandboxDoctorUnhealthyGate(sb); err != nil {
		t.Fatalf("no breaker recorded: %v", err)
	}
	before := time.Now()
	tr.noteDoctorUnhealthy()
	if err := tr.sandboxDoctorUnhealthyGate(sb); err == nil {
		t.Fatal("sandbox candidate must be skipped during doctor-unhealthy backoff window")
	}
	if err := tr.sandboxDoctorUnhealthyGate(plain); err != nil {
		t.Fatalf("non-sandbox candidate must pass: %v", err)
	}
	tr.doctorUnhealthyMu.Lock()
	until := tr.doctorUnhealthyUntil
	tr.doctorUnhealthyMu.Unlock()
	if until.Before(before) {
		t.Fatalf("backoff until=%s before now", until)
	}
	if remaining := until.Sub(time.Now()); remaining <= 0 || remaining > sandboxDoctorUnhealthyBackoff+time.Second {
		t.Fatalf("backoff remaining=%s, want bounded (0,%s]", remaining, sandboxDoctorUnhealthyBackoff)
	}
	if sandboxDoctorUnhealthyBackoff > 5*time.Minute {
		t.Fatalf("doctor unhealthy backoff=%s must stay bounded short window", sandboxDoctorUnhealthyBackoff)
	}

	tr.clearDoctorUnhealthy()
	if err := tr.sandboxDoctorUnhealthyGate(sb); err != nil {
		t.Fatalf("gate must pass after recovery clear: %v", err)
	}
	tr.noteDoctorUnhealthy()
	tr.doctorUnhealthyMu.Lock()
	tr.doctorUnhealthyUntil = time.Now().Add(-time.Second)
	tr.doctorUnhealthyMu.Unlock()
	if err := tr.sandboxDoctorUnhealthyGate(sb); err != nil {
		t.Fatalf("gate must auto-release after window expiry: %v", err)
	}
}

func TestProjectLock_QueueWaitBoundedThenContinues(t *testing.T) {
	root := projectLockTestDir(t)
	project := filepath.Join(root, "proj")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	pl := NewProjectLock(root, zap.NewNop())

	hold, err := pl.Acquire(context.Background(), project, time.Second)
	if err != nil {
		t.Fatalf("holder Acquire: %v", err)
	}

	type waitResult struct {
		err    error
		waited time.Duration
	}
	notified := make(chan struct{}, 1)
	ch := make(chan waitResult, 1)
	go func() {
		start := time.Now()
		h, aerr := pl.AcquireWithWait(context.Background(), project, 2*time.Second, func() {
			select {
			case notified <- struct{}{}:
			default:
			}
		})
		if aerr == nil {
			h.Release()
		}
		ch <- waitResult{err: aerr, waited: time.Since(start)}
	}()
	time.Sleep(80 * time.Millisecond)
	hold.Release()
	res := <-ch
	if res.err != nil {
		t.Fatalf("queued waiter should continue after release: %v", res.err)
	}
	select {
	case <-notified:
	default:
		t.Fatal("onWait callback must fire when lock is occupied")
	}
	if res.waited < 40*time.Millisecond {
		t.Fatalf("waited=%s, want >=40ms (must actually queue, not fail immediately)", res.waited)
	}

	// 上限仍保留：一直占用时超时 fail-closed，不无限挂起。
	hold2, err := pl.Acquire(context.Background(), project, time.Second)
	if err != nil {
		t.Fatalf("holder2 Acquire: %v", err)
	}
	start := time.Now()
	_, err = pl.Acquire(context.Background(), project, 120*time.Millisecond)
	elapsed := time.Since(start)
	hold2.Release()
	if !errors.Is(err, ErrProjectLockTimeout) {
		t.Fatalf("bounded wait err=%v, want ErrProjectLockTimeout", err)
	}
	if elapsed < 100*time.Millisecond || elapsed > 2*time.Second {
		t.Fatalf("bounded wait elapsed=%s, want ~120ms and finite", elapsed)
	}
}

func TestRepoSessionLock_QueueWaitBoundedThenContinuesWithMetric(t *testing.T) {
	tr := &TaskRunner{}
	logger, logs := newPoolMetricsLogger()
	tr.logger = logger
	tr.installPoolMetricsHooks()
	t.Cleanup(func() { sandbox.SetRepoSessionLockWaitObserver(nil) })

	set := sandbox.NewRepoSessionLockSet(t.TempDir())
	path := t.TempDir()
	hold, err := set.Acquire(context.Background(), path, "holder", time.Second)
	if err != nil {
		t.Fatalf("holder Acquire: %v", err)
	}
	type waitResult struct {
		err    error
		waited time.Duration
	}
	ch := make(chan waitResult, 1)
	go func() {
		start := time.Now()
		l, aerr := set.Acquire(context.Background(), path, "waiter", 2*time.Second)
		if aerr == nil {
			_ = l.Release()
		}
		ch <- waitResult{err: aerr, waited: time.Since(start)}
	}()
	time.Sleep(80 * time.Millisecond)
	if err := hold.Release(); err != nil {
		t.Fatalf("holder Release: %v", err)
	}
	res := <-ch
	if res.err != nil {
		t.Fatalf("queued waiter should continue after release: %v", res.err)
	}
	if res.waited < 40*time.Millisecond {
		t.Fatalf("waited=%s, want >=40ms (must queue while locked)", res.waited)
	}
	point, ms := poolMetricValue(t, logs, MetricRepoLockWait)
	if point["task"] != "waiter" || ms < 40 {
		t.Fatalf("repo_lock_wait metric=%v ms=%d, want task=waiter and >=40ms (observable wait)", point, ms)
	}

	// 上限仍保留：busy 超时有界返回结构化错误，不无限挂起。
	hold2, err := set.Acquire(context.Background(), path, "holder2", time.Second)
	if err != nil {
		t.Fatalf("holder2 Acquire: %v", err)
	}
	start := time.Now()
	_, err = set.Acquire(context.Background(), path, "third", 120*time.Millisecond)
	elapsed := time.Since(start)
	_ = hold2.Release()
	if sandbox.RepoSessionErrorCode(err) != sandbox.RepoSessionCodeBusy {
		t.Fatalf("bounded wait err=%v code=%q, want %s", err, sandbox.RepoSessionErrorCode(err), sandbox.RepoSessionCodeBusy)
	}
	if elapsed < 100*time.Millisecond || elapsed > 2*time.Second {
		t.Fatalf("bounded wait elapsed=%s, want ~120ms and finite", elapsed)
	}
}

func TestIsInfraTaskFailure_DerivedFromSingleTable(t *testing.T) {
	cases := []struct {
		name string
		task *model.Task
		want bool
	}{
		{"nil", nil, false},
		{"test fail", &model.Task{Error: "test report: FAIL"}, false},
		{"sandbox init class", &model.Task{SandboxMode: model.SandboxModeSandbox, Error: "test report: FAIL", FailureClass: model.FailureClassSandboxInitFailed}, true},
		{"sandbox denied class", &model.Task{SandboxMode: model.SandboxModeSandbox, Error: "test report: FAIL", FailureClass: model.FailureClassSandboxDenied}, true},
		{"doctor text", &model.Task{Error: "sandbox wiring failed [sandbox_doctor_unhealthy]: x"}, true},
		{"lock text", &model.Task{Error: "project lock timeout: repo"}, true},
		{"network text", &model.Task{Error: "dial tcp 127.0.0.1:443: connect: connection refused"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isInfraTaskFailure(tc.task); got != tc.want {
				t.Fatalf("isInfraTaskFailure=%v want %v", got, tc.want)
			}
		})
	}
}
