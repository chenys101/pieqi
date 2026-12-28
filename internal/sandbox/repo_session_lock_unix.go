//go:build unix

package sandbox

import (
	"errors"
	"os"
	"sync/atomic"
	"syscall"
	"time"
)

// RepoSessionLockWaitFunc 观察一次「开始等仓库会话锁 → 拿到锁」的窗口。
// 指标口径见 internal/core/sandbox_pool_metrics.go（repo_lock_wait）。
type RepoSessionLockWaitFunc func(taskID string, start, end time.Time)

var repoSessionLockWaitObserver atomic.Value // RepoSessionLockWaitFunc

// SetRepoSessionLockWaitObserver 安装等锁观测；nil = 关闭（不改变锁语义）。
func SetRepoSessionLockWaitObserver(fn RepoSessionLockWaitFunc) {
	if fn == nil {
		fn = func(string, time.Time, time.Time) {}
	}
	repoSessionLockWaitObserver.Store(fn)
}

func notifyRepoSessionLockWait(taskID string, start, end time.Time) {
	if v := repoSessionLockWaitObserver.Load(); v != nil {
		v.(RepoSessionLockWaitFunc)(taskID, start, end)
	}
}

func lockRepoSessionFile(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}

func unlockRepoSessionFile(f *os.File) error {
	if f == nil {
		return nil
	}
	return syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
}

func isRepoSessionLockBusy(err error) bool {
	return errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN)
}
