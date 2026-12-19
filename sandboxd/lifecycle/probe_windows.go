//go:build windows

package lifecycle

import (
	"os/user"
	"syscall"
)

const (
	processQueryLimitedInformation = 0x1000
	stillActive                    = 259
)

// CurrentUser 返回当前 Windows 登录用户（DOMAIN\user 或 user）。
func (OSProbe) CurrentUser() (string, error) {
	u, err := user.Current()
	if err != nil {
		return "", err
	}
	return u.Username, nil
}

// CurrentPID 返回当前进程 PID。
func (OSProbe) CurrentPID() int { return syscall.Getpid() }

// ProcessAlive 只查询进程是否存在（不修改任何系统状态）。
func (OSProbe) ProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := syscall.OpenProcess(processQueryLimitedInformation, false, uint32(pid))
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	var code uint32
	if err := syscall.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == stillActive
}
