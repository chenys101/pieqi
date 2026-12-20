//go:build windows

package sandbox

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// lockAuditFile 用 LockFileEx 对审计库锁文件加独占非阻塞锁（单写者进程锁）。
// 句柄关闭或进程崩溃时由内核自动释放；同进程不同句柄同样互斥。
func lockAuditFile(f *os.File) error {
	ol := new(windows.Overlapped)
	return windows.LockFileEx(
		windows.Handle(f.Fd()),
		windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
		0, 1, 0, ol,
	)
}

func unlockAuditFile(f *os.File) error {
	if f == nil {
		return nil
	}
	ol := new(windows.Overlapped)
	return windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, ol)
}

func isAuditLockBusy(err error) bool {
	return errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}
