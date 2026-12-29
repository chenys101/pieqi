//go:build windows

package winwinsta

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	helperExitLaunchFailed = 125
	winstaAllAccess        = 0x000F037F
	desktopAllAccess       = 0x000F01FF
	createNoWindow         = 0x08000000
	startfUseStdHandles    = 0x00000100
	infiniteWait           = 0xFFFFFFFF
)

var (
	moduser32   = syscall.NewLazyDLL("user32.dll")
	modkernel32 = syscall.NewLazyDLL("kernel32.dll")

	procGetProcessWindowStation  = moduser32.NewProc("GetProcessWindowStation")
	procGetUserObjectInformation = moduser32.NewProc("GetUserObjectInformationW")
	procCreateWindowStationW     = moduser32.NewProc("CreateWindowStationW")
	procCloseWindowStation       = moduser32.NewProc("CloseWindowStation")
	procSetProcessWindowStation  = moduser32.NewProc("SetProcessWindowStation")
	procCreateDesktopW           = moduser32.NewProc("CreateDesktopW")
	procCloseDesktop             = moduser32.NewProc("CloseDesktop")
	procCreateProcessW           = modkernel32.NewProc("CreateProcessW")
	procWaitForSingleObject      = modkernel32.NewProc("WaitForSingleObject")
	procGetExitCodeProcess       = modkernel32.NewProc("GetExitCodeProcess")
)

type securityAttributes struct {
	length             uint32
	securityDescriptor uintptr
	inheritHandle      uint32
}

type startupInfoW struct {
	cb              uint32
	lpReserved      *uint16
	lpDesktop       *uint16
	lpTitle         *uint16
	dwX             uint32
	dwY             uint32
	dwXSize         uint32
	dwYSize         uint32
	dwXCountChars   uint32
	dwYCountChars   uint32
	dwFillAttribute uint32
	dwFlags         uint32
	wShowWindow     uint16
	cbReserved2     uint16
	lpReserved2     uintptr
	hStdInput       syscall.Handle
	hStdOutput      syscall.Handle
	hStdError       syscall.Handle
}

type processInformation struct {
	hProcess    syscall.Handle
	hThread     syscall.Handle
	dwProcessId uint32
	dwThreadId  uint32
}

// privateDesktop owns a private non-interactive window station + desktop.
type privateDesktop struct {
	// path is the lpDesktop value for the child ("<winsta>\\<desktop>").
	path  string
	close func()
}

// RunHelper executes the launcher helper. It returns the child's exit code, or
// 2 on bad usage and 125 when the private window station / process launch fails.
func RunHelper(args []string) int {
	sid, exe, exeArgs, ok := parseHelperArgs(args)
	if !ok || strings.TrimSpace(exe) == "" {
		fmt.Fprintln(os.Stderr, "sandbox-winsta-exec: usage: --sandbox-sid SID -- EXE [ARGS...]")
		return 2
	}
	code, err := runOnPrivateWindowStation(sid, exe, exeArgs)
	if err != nil {
		fmt.Fprintf(os.Stderr, "sandbox-winsta-exec: %v\n", err)
		return helperExitLaunchFailed
	}
	return code
}

func runOnPrivateWindowStation(sandboxSID, exe string, exeArgs []string) (int, error) {
	// Window station is per-thread process state; pin this goroutine so the
	// runtime cannot migrate it to another thread mid-setup.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	desk, fallback, err := createPrivateDesktop(sandboxSID)
	if err != nil {
		return 0, err
	}
	if fallback {
		// 非提升（UAC 过滤）令牌无法创建命名窗口站：回退到继承窗口站/桌面直接启动。
		// 私有窗口站只是水印泄漏缓解，不属于 srt-win 隔离模型（SID/受限令牌/Job/WFP/
		// 桌面隔离均不变），降级不影响隔离安全性。
		return launchProcess(exe, exeArgs, "")
	}
	defer desk.close()
	return launchProcess(exe, exeArgs, desk.path)
}

// errnoOf extracts a Windows errno from err.
func errnoOf(err error) syscall.Errno {
	var e syscall.Errno
	if errors.As(err, &e) {
		return e
	}
	return 0
}

// isWinstaFallbackErr reports whether err means the current token is not
// allowed to create a named window station / desktop (non-elevated, UAC-filtered
// token where BUILTIN\Administrators is deny-only). Named CreateWindowStationW
// requires an effective Administrators membership and fails with
// ERROR_ACCESS_DENIED otherwise; ERROR_PRIVILEGE_NOT_HELD is treated the same.
func isWinstaFallbackErr(err error) bool {
	switch errnoOf(err) {
	case windows.ERROR_ACCESS_DENIED, windows.ERROR_PRIVILEGE_NOT_HELD:
		return true
	}
	return false
}

// createPrivateDesktop creates a private non-interactive window station and a
// desktop inside it.
//
// Returns:
//   - desk != nil: private desktop is ready; launch the child with
//     lpDesktop=desk.path.
//   - fallback == true: neither a named nor an anonymous private window
//     station could be created (access denied family); caller should launch on
//     the inherited desktop as a last resort.
//   - err != nil: unexpected failure; caller must fail-closed.
func createPrivateDesktop(sandboxSID string) (desk *privateDesktop, fallback bool, err error) {
	origWsta, _, _ := procGetProcessWindowStation.Call()

	// Grant full access to elevated admins, SYSTEM, the creator/owner and the
	// sandbox account (srt-sandbox needs to attach to the desktop srt-win
	// creates inside this window station).
	sddl := "D:(A;;GA;;;BA)(A;;GA;;;SY)(A;;GA;;;OW)(A;;GA;;;" + sandboxSID + ")"
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return nil, false, fmt.Errorf("security descriptor: %w", err)
	}
	// SecurityDescriptorFromString returns a Go-heap copy; do NOT LocalFree it.
	sa := securityAttributes{
		length:             uint32(unsafe.Sizeof(securityAttributes{})),
		securityDescriptor: uintptr(unsafe.Pointer(sd)),
	}

	wstaName := fmt.Sprintf("pqsrt-wsta-%d-%d", os.Getpid(), time.Now().UnixNano()%1_000_000_000)
	wstaName16, err := syscall.UTF16PtrFromString(wstaName)
	if err != nil {
		return nil, false, err
	}
	hw, _, callErr := procCreateWindowStationW.Call(
		uintptr(unsafe.Pointer(wstaName16)), 0, uintptr(winstaAllAccess), uintptr(unsafe.Pointer(&sa)))
	if hw == 0 {
		if !isWinstaFallbackErr(callErr) {
			return nil, false, fmt.Errorf("CreateWindowStationW: %v", callErr)
		}
		// 非提升（UAC 过滤）令牌下命名窗口站被 Windows 拒绝（只有 Administrators
		// 有效成员才能指定名称）。改用匿名窗口站 CreateWindowStationW(NULL)：系统
		// 会分配内部名称（如 Service-0x0-xxxx$），它同样是非交互窗口站，不触发
		// 终端安全软件对 WinSta0 新桌面的水印派生。
		hw, _, callErr = procCreateWindowStationW.Call(0, 0, uintptr(winstaAllAccess), uintptr(unsafe.Pointer(&sa)))
		if hw == 0 {
			if isWinstaFallbackErr(callErr) {
				return nil, true, nil
			}
			return nil, false, fmt.Errorf("CreateWindowStationW(NULL): %v", callErr)
		}
		name, nameErr := windowStationName(hw)
		if nameErr != nil {
			procCloseWindowStation.Call(hw)
			return nil, false, nameErr
		}
		wstaName = name
	}
	// restoreWsta puts the helper back on its original window station as soon
	// as the private desktop exists (or on failure); the child gets lpDesktop
	// explicitly so the helper does not need to stay on the private station.
	restoreWsta := func() {
		if origWsta != 0 {
			_, _, _ = procSetProcessWindowStation.Call(origWsta)
		}
	}
	if r, _, callErr := procSetProcessWindowStation.Call(hw); r == 0 {
		procCloseWindowStation.Call(hw)
		return nil, false, fmt.Errorf("SetProcessWindowStation: %v", callErr)
	}

	deskName16, err := syscall.UTF16PtrFromString("pqsrt-desk")
	if err != nil {
		restoreWsta()
		procCloseWindowStation.Call(hw)
		return nil, false, err
	}
	hd, _, callErr := procCreateDesktopW.Call(
		uintptr(unsafe.Pointer(deskName16)), 0, 0, 0, uintptr(desktopAllAccess), uintptr(unsafe.Pointer(&sa)))
	if hd == 0 {
		restoreWsta()
		procCloseWindowStation.Call(hw)
		if isWinstaFallbackErr(callErr) {
			return nil, true, nil
		}
		return nil, false, fmt.Errorf("CreateDesktopW: %v", callErr)
	}

	// Child is placed on the private desktop explicitly via lpDesktop; helper
	// returns to its original window station now.
	restoreWsta()
	return &privateDesktop{
		path: wstaName + `\pqsrt-desk`,
		close: func() {
			procCloseDesktop.Call(hd)
			procCloseWindowStation.Call(hw)
		},
	}, false, nil
}

// launchProcess starts exe on desktopPath (empty = inherit the helper's current
// desktop), waits for it and returns its exit code. Std handles are inherited
// so stdin/stdout/stderr pipes keep working through the helper.
func launchProcess(exe string, exeArgs []string, desktopPath string) (int, error) {
	exe16, err := syscall.UTF16FromString(exe)
	if err != nil {
		return 0, err
	}
	cmd16, err := syscall.UTF16FromString(buildCommandLine(exe, exeArgs))
	if err != nil {
		return 0, err
	}

	si := startupInfoW{
		cb:      uint32(unsafe.Sizeof(startupInfoW{})),
		dwFlags: startfUseStdHandles,
	}
	var desktopPath16 *uint16
	if desktopPath != "" {
		desktopPath16, err = syscall.UTF16PtrFromString(desktopPath)
		if err != nil {
			return 0, err
		}
		si.lpDesktop = desktopPath16
	}
	si.hStdInput, _ = syscall.GetStdHandle(syscall.STD_INPUT_HANDLE)
	si.hStdOutput, _ = syscall.GetStdHandle(syscall.STD_OUTPUT_HANDLE)
	si.hStdError, _ = syscall.GetStdHandle(syscall.STD_ERROR_HANDLE)

	var pi processInformation
	r, _, callErr := procCreateProcessW.Call(
		uintptr(unsafe.Pointer(&exe16[0])),
		uintptr(unsafe.Pointer(&cmd16[0])),
		0, 0,
		1, // bInheritHandles: pass the std pipes through to the broker
		uintptr(createNoWindow),
		0, 0, // inherit helper's environment and working directory
		uintptr(unsafe.Pointer(&si)),
		uintptr(unsafe.Pointer(&pi)),
	)
	runtime.KeepAlive(exe16)
	runtime.KeepAlive(cmd16)
	if desktopPath16 != nil {
		runtime.KeepAlive(desktopPath16)
	}
	if r == 0 {
		return 0, fmt.Errorf("CreateProcessW: %v", callErr)
	}
	defer syscall.CloseHandle(pi.hThread)
	defer syscall.CloseHandle(pi.hProcess)

	// Kill-on-close job: if this helper is terminated (ctx cancel / tree kill),
	// the sandbox broker tree must not linger as orphans.
	if job, jerr := windows.CreateJobObject(nil, nil); jerr == nil {
		defer windows.CloseHandle(job)
		var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
		info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
		_, _ = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
			uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
		_ = windows.AssignProcessToJobObject(job, windows.Handle(pi.hProcess))
	}

	procWaitForSingleObject.Call(uintptr(pi.hProcess), uintptr(infiniteWait))
	var exitCode uint32
	procGetExitCodeProcess.Call(uintptr(pi.hProcess), uintptr(unsafe.Pointer(&exitCode)))
	return int(exitCode), nil
}

// windowStationName returns the generated name of a window station handle
// (UOI_NAME). Anonymous window stations created with a NULL name get a
// system-assigned name such as "Service-0x0-9ec24$" which can be used as the
// lpDesktop prefix ("<winsta>\\<desktop>").
func windowStationName(hw uintptr) (string, error) {
	buf := make([]uint16, 256)
	var needed uint32
	r, _, callErr := procGetUserObjectInformation.Call(
		hw, 2 /* UOI_NAME */, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)*2), uintptr(unsafe.Pointer(&needed)))
	if r == 0 {
		return "", fmt.Errorf("GetUserObjectInformationW(UOI_NAME): %v", callErr)
	}
	name := syscall.UTF16ToString(buf)
	if name == "" {
		return "", errors.New("GetUserObjectInformationW(UOI_NAME): empty name")
	}
	return name, nil
}

func buildCommandLine(exe string, args []string) string {
	var b strings.Builder
	b.WriteString(syscall.EscapeArg(exe))
	for _, a := range args {
		b.WriteByte(' ')
		b.WriteString(syscall.EscapeArg(a))
	}
	return b.String()
}
