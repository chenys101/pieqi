//go:build !windows

package main

import "errors"

// spawnSandboxdDetached 仅在 Windows 宿主支持控制面自愈拉起。
func spawnSandboxdDetached(bin, cfgPath, logPath string) error {
	return errors.New("sandboxd self-heal launch is supported on Windows only")
}
