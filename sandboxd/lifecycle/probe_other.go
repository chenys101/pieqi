//go:build !windows

package lifecycle

import (
	"errors"
	"os"
	"os/user"
	"syscall"
)

// CurrentUser 返回当前登录用户。
func (OSProbe) CurrentUser() (string, error) {
	u, err := user.Current()
	if err != nil {
		return "", err
	}
	return u.Username, nil
}

// CurrentPID 返回当前进程 PID。
func (OSProbe) CurrentPID() int { return os.Getpid() }

// ProcessAlive 只查询进程是否存在（signal 0）。
func (OSProbe) ProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	err = p.Signal(syscall.Signal(0))
	if err == nil {
		return true
	}
	return errors.Is(err, syscall.EPERM)
}
