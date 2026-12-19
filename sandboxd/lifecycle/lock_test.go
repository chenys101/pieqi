package lifecycle

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestSingleInstanceLockAndStalePIDRecovery(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "lifecycle.lock")
	probe := &FakeProbe{User: "tester", PID: 100, Alive: map[int]bool{100: true}}

	first, err := AcquireLock(path, probe)
	if err != nil {
		t.Fatalf("AcquireLock first: %v", err)
	}
	if _, err := AcquireLock(path, probe); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("second AcquireLock err=%v, want ErrAlreadyRunning", err)
	}
	if err := first.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}
	if err := first.Release(); err != nil {
		t.Fatalf("Release idempotent: %v", err)
	}
	second, err := AcquireLock(path, probe)
	if err != nil {
		t.Fatalf("AcquireLock after release: %v", err)
	}
	if err := second.Release(); err != nil {
		t.Fatalf("Release second: %v", err)
	}

	// 陈旧 PID：锁存在但 PID 已死 → 回收并获取。
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatalf("mkdir stale lock: %v", err)
	}
	if err := os.WriteFile(filepath.Join(path, "owner.json"), []byte(`{"pid":999,"token":"stale","created_at":"2026-12-16T00:00:00Z"}`), 0o600); err != nil {
		t.Fatalf("write stale owner: %v", err)
	}
	stale, err := AcquireLock(path, probe)
	if err != nil {
		t.Fatalf("AcquireLock steal stale: %v", err)
	}
	owner, err := readLockOwner(path)
	if err != nil || owner.PID != 100 || owner.Token == "stale" {
		t.Fatalf("new owner = %+v err=%v", owner, err)
	}
	if err := stale.Release(); err != nil {
		t.Fatalf("release stale steal: %v", err)
	}

	// 损坏锁（空目录）→ 回收并获取。
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatalf("mkdir corrupt lock: %v", err)
	}
	corrupt, err := AcquireLock(path, probe)
	if err != nil {
		t.Fatalf("AcquireLock corrupt lock: %v", err)
	}
	if err := corrupt.Release(); err != nil {
		t.Fatalf("release corrupt steal: %v", err)
	}

	// 非本 token 的 Release 不得删除他人锁。
	held, err := AcquireLock(path, probe)
	if err != nil {
		t.Fatalf("AcquireLock held: %v", err)
	}
	wrong := &InstanceLock{path: path, token: "wrong-token"}
	if err := wrong.Release(); !errors.Is(err, ErrLockNotOwned) {
		t.Fatalf("wrong Release err=%v, want ErrLockNotOwned", err)
	}
	if !lockExists(path) {
		t.Fatal("wrong release removed lock")
	}
	if err := held.Release(); err != nil {
		t.Fatalf("held Release: %v", err)
	}
}

func TestSingleInstanceLockConcurrentAcquire(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "lifecycle.lock")
	probe := &FakeProbe{User: "tester", PID: 100, Alive: map[int]bool{100: true}}
	const n = 24
	start := make(chan struct{})
	var wg sync.WaitGroup
	locks := make(chan *InstanceLock, n)
	already := make(chan error, n)
	other := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			l, err := AcquireLock(path, probe)
			if err == nil {
				locks <- l
				return
			}
			if errors.Is(err, ErrAlreadyRunning) {
				already <- err
				return
			}
			other <- err
		}()
	}
	close(start)
	wg.Wait()
	close(locks)
	close(already)
	close(other)
	if len(other) != 0 {
		t.Fatalf("unexpected errors: %v", other)
	}
	acquired := 0
	var winner *InstanceLock
	for l := range locks {
		acquired++
		winner = l
	}
	if acquired != 1 {
		t.Fatalf("acquired %d locks, want exactly 1", acquired)
	}
	if len(already) != n-1 {
		t.Fatalf("ErrAlreadyRunning count = %d, want %d", len(already), n-1)
	}
	if err := winner.Release(); err != nil {
		t.Fatalf("winner release: %v", err)
	}
	again, err := AcquireLock(path, probe)
	if err != nil {
		t.Fatalf("acquire after winner release: %v", err)
	}
	_ = again.Release()
}
