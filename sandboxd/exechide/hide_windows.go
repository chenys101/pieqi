//go:build windows

package exechide

import (
	"os/exec"
	"syscall"
)

// CREATE_NO_WINDOW：控制台子系统进程不弹黑窗。
const createNoWindow = 0x08000000

// Command 给后台子进程打上"不弹控制台窗口"。
func Command(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags |= createNoWindow
}
