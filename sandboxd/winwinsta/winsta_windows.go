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

	procCreateWindowStationW    = moduser32.NewProc("CreateWindowStationW")
	procCloseWindowStation      = moduser32.NewProc("CloseWindowStation")
	procGetProcessWindowStation = moduser32.NewProc("GetProcessWindowStation")
	procSetProcessWindowStation = moduser32.NewProc("SetProcessWindowStation")
	procCreateDesktopW          = moduser32.NewProc("CreateDesktopW")
	procCloseDesktop            = moduser32.NewProc("CloseDesktop")
	procCreateProcessW          = modkernel32.NewProc("CreateProcessW")
	procWaitForSingleObject     = modkernel32.NewProc("WaitForSingleObject")
	procGetExitCodeProcess      = modkernel32.NewProc("GetExitCodeProcess")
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

// isWinstaUnavailable reports whether err means the current process context is
// not allowed to create a named private window station (e.g. a non-elevated /
// UAC-filtered token: Windows only lets an effective Administrators member
// specify a window station name, otherwise CreateWindowStationW fails with
// ERROR_ACCESS_DENIED).
func isWinstaUnavailable(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_PRIVILEGE_NOT_HELD)
}

func runOnPrivateWindowStation(sandboxSID, exe string, exeArgs []string) (int, error) {
	// Window station is per-thread process state; pin this goroutine so the
	// runtime cannot migrate it to another thread mid-setup.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	desktopPath, cleanup, err := createPrivateDesktop(sandboxSID)
	if err != nil {
		if !isWinstaUnavailable(err) {
			return 0, err
		}
		// The private window station is a watermark-leak mitigation, not part
		// of srt-win's isolation model (SID / restricted token / job / WFP /
		// desktop isolation are unchanged). Degrade to the inherited window
		// station and desktop -- the pre-helper behaviour -- instead of
		// failing every sandbox launch on non-elevated hosts.
		return launchProcess("", exe, exeArgs)
	}
	defer cleanup()
	return launchProcess(desktopPath, exe, exeArgs)
}

// createPrivateDesktop creates a private non-interactive window station plus a
// single desktop inside it, returning the "winsta\desktop" path to hand to
// CreateProcessW and a cleanup func. On failure the process is restored to its
// original window station before returning.
func createPrivateDesktop(sandboxSID string) (desktopPath string, cleanup func(), err error) {
	origWS, _, _ := procGetProcessWindowStation.Call()

	// Grant full access to elevated admins, SYSTEM, the creator/owner and the
	// sandbox account (srt-sandbox needs to attach to the desktop srt-win
	// creates inside this window station).
	sddl := "D:(A;;GA;;;BA)(A;;GA;;;SY)(A;;GA;;;OW)(A;;GA;;;" + sandboxSID + ")"
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return "", nil, fmt.Errorf("security descriptor: %w", err)
	}
	// SecurityDescriptorFromString returns a Go-heap copy; do NOT LocalFree it.
	sa := securityAttributes{
		length:             uint32(unsafe.Sizeof(securityAttributes{})),
		securityDescriptor: uintptr(unsafe.Pointer(sd)),
	}

	wstaName := fmt.Sprintf("pqsrt-wsta-%d-%d", os.Getpid(), time.Now().UnixNano()%1_000_000_000)
	wstaName16, err := syscall.UTF16PtrFromString(wstaName)
	if err != nil {
		return "", nil, err
	}
	hw, _, callErr := procCreateWindowStationW.Call(
		uintptr(unsafe.Pointer(wstaName16)), 0, uintptr(winstaAllAccess), uintptr(unsafe.Pointer(&sa)))
	if hw == 0 {
		return "", nil, fmt.Errorf("CreateWindowStationW: %w", callErr)
	}
	restore := func() {
		if origWS != 0 {
			procSetProcessWindowStation.Call(origWS)
		}
	}
	if r, _, callErr := procSetProcessWindowStation.Call(hw); r == 0 {
		procCloseWindowStation.Call(hw)
		return "", nil, fmt.Errorf("SetProcessWindowStation: %w", callErr)
	}

	deskName16, err := syscall.UTF16PtrFromString("pqsrt-desk")
	if err != nil {
		restore()
		procCloseWindowStation.Call(hw)
		return "", nil, err
	}
	hd, _, callErr := procCreateDesktopW.Call(
		uintptr(unsafe.Pointer(deskName16)), 0, 0, 0, uintptr(desktopAllAccess), uintptr(unsafe.Pointer(&sa)))
	if hd == 0 {
		restore()
		procCloseWindowStation.Call(hw)
		return "", nil, fmt.Errorf("CreateDesktopW: %w", callErr)
	}
	// The child gets its desktop by explicit "winsta\desktop" path, so the
	// helper itself can return to its original window station right away.
	restore()

	desktopPath = wstaName + `\pqsrt-desk`
	cleanup = func() {
		procCloseDesktop.Call(hd)
		procCloseWindowStation.Call(hw)
	}
	return desktopPath, cleanup, nil
}

// launchProcess starts exe on desktopPath (empty = inherit the helper's current
// window station/desktop), waits for it and returns its exit code. Stdin/stdout
// /stderr handles are inherited so the broker keeps talking over the pipes the
// caller attached.
func launchProcess(desktopPath, exe string, exeArgs []string) (int, error) {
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
	if desktopPath != "" {
		desktopPath16, err := syscall.UTF16PtrFromString(desktopPath)
		if err != nil {
			return 0, err
		}
		si.lpDesktop = desktopPath16
		defer runtime.KeepAlive(desktopPath16)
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
	if r == 0 {
		return 0, fmt.Errorf("CreateProcessW: %w", callErr)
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

func buildCommandLine(exe string, args []string) string {
	var b strings.Builder
	b.WriteString(syscall.EscapeArg(exe))
	for _, a := range args {
		b.WriteByte(' ')
		b.WriteString(syscall.EscapeArg(a))
	}
	return b.String()
}
