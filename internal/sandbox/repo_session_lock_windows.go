//go:build windows

package sandbox

import (
	"errors"
	"os"
	"sync/atomic"
	"time"

	"golang.org/x/sys/windows"
)

// RepoSessionLockWaitFunc 观察一次「开始等仓库会话锁 → 拿到锁」的窗口，
// taskID 是持锁任务，start/end 是等待前后时刻。
//
// 指标口径（repo_lock_wait：单位 ms、未等待不打点；project_slot_wait 在 core
// 的会话槽观测点）只定义在 internal/core/sandbox_pool_metrics.go，本层只提供
// 原始时刻，不换算、不打点。
type RepoSessionLockWaitFunc func(taskID string, start, end time.Time)

var repoSessionLockWaitObserver atomic.Value // RepoSessionLockWaitFunc

// SetRepoSessionLockWaitObserver 安装等锁观测；nil = 关闭（不改变锁语义）。
func SetRepoSessionLockWaitObserver(fn RepoSessionLockWaitFunc) {
	if fn == nil {
		fn = func(string, time.Time, time.Time) {}
	}
	repoSessionLockWaitObserver.Store(fn)
}

// notifyRepoSessionLockWait 只在真实争用后拿到锁时调用（见 Acquire）。
func notifyRepoSessionLockWait(taskID string, start, end time.Time) {
	if v := repoSessionLockWaitObserver.Load(); v != nil {
		v.(RepoSessionLockWaitFunc)(taskID, start, end)
	}
}

// lockRepoSessionFile locks byte 0 exclusively and non-blocking; holder
// metadata lives after byte 16 so it can be read while the lock is held.
func lockRepoSessionFile(f *os.File) error {
	ol := new(windows.Overlapped)
	return windows.LockFileEx(
		windows.Handle(f.Fd()),
		windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
		0, 1, 0, ol,
	)
}

func unlockRepoSessionFile(f *os.File) error {
	if f == nil {
		return nil
	}
	ol := new(windows.Overlapped)
	return windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, ol)
}

func isRepoSessionLockBusy(err error) bool {
	return errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}
