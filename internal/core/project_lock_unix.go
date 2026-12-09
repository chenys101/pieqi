//go:build unix

package core

import (
	"errors"
	"os"
	"syscall"
)

// lockFileExclusive 对打开的文件描述符加独占非阻塞锁（AC-6.4）。
//
// 用 flock(2) 而不是 fcntl(2) POSIX 记录锁：flock 随 open file description
// 存续，句柄关闭即释放；且不需要像 fcntl 那样处理「关闭同进程任意 fd 就丢锁」
// 的陷阱。LOCK_NB 让抢不到立即返回 EWOULDBLOCK，交给上层轮询。
func lockFileExclusive(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}

// unlockFile 显式解锁（与 lockFileExclusive 对称）。
func unlockFile(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
}

// isLockBusy 区分「锁已被别人持有」与真正的系统错误。抢锁失败要重试，
// 打开/权限类错误必须立刻上报，不能当成忙等。
func isLockBusy(err error) bool {
	return errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN)
}
