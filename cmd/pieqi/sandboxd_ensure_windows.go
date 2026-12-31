//go:build windows

package main

import (
	"os"
	"os/exec"
	"syscall"
)

// Windows CreateProcess 标志：脱离调用方控制台与 Job，避免父进程/会话结束连坐。
const (
	createBreakawayFromJob = 0x01000000
	createNewProcessGroup  = 0x00000200
	detachedProcess        = 0x00000008
)

// spawnSandboxdDetached 以分离进程启动 sandboxd（不继承父进程生命周期）；
// stdout/stderr 追加写 logPath。父 Job 不允许 breakaway 时退回不带 BREAKAWAY 的分离启动。
func spawnSandboxdDetached(bin, cfgPath, logPath string) error {
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer logFile.Close()

	start := func(flags uint32) error {
		cmd := exec.Command(bin, "run", "--config", cfgPath)
		cmd.Stdout = logFile
		cmd.Stderr = logFile
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: flags}
		if err := cmd.Start(); err != nil {
			return err
		}
		// 脱离父进程生命周期：不等待，释放句柄（Windows 无僵尸进程回收问题）。
		return cmd.Process.Release()
	}

	flags := uint32(createNewProcessGroup | detachedProcess | createBreakawayFromJob)
	if err := start(flags); err != nil {
		if err2 := start(uint32(createNewProcessGroup | detachedProcess)); err2 != nil {
			return err
		}
	}
	return nil
}
