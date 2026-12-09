//go:build windows

package core

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// lockFileExclusive 用 LockFileEx 对整段 1 字节加独占非阻塞锁（AC-6.4）。
//
// 选 LockFileEx 而不是进程内 mutex：Windows 的字节范围锁由内核维护，
// 同一文件被另一个进程（甚至同进程的另一个句柄）打开时同样会冲突，
// 崩溃 / 关闭句柄由系统自动解锁。
//
// LOCKFILE_FAIL_IMMEDIATELY 等价于 Unix 的 LOCK_NB：抢不到立刻返回
// ERROR_LOCK_VIOLATION，由上层轮询。
func lockFileExclusive(f *os.File) error {
	ol := new(windows.Overlapped)
	return windows.LockFileEx(
		windows.Handle(f.Fd()),
		windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
		0, 1, 0, ol,
	)
}

// unlockFile 释放同一字节范围的锁。
func unlockFile(f *os.File) error {
	ol := new(windows.Overlapped)
	return windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, ol)
}

// isLockBusy 只把「区域已被锁」当忙：权限 / 句柄失效等错误必须立刻抛出去。
func isLockBusy(err error) bool {
	return errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}
