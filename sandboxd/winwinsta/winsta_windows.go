//go:build windows

package winwinsta

import (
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

func runOnPrivateWindowStation(sandboxSID, exe string, exeArgs []string) (int, error) {
	// Window station is per-thread process state; pin this goroutine so the
	// runtime cannot migrate it to another thread mid-setup.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	// Grant full access to elevated admins, SYSTEM, the creator/owner and the
	// sandbox account (srt-sandbox needs to attach to the desktop srt-win
	// creates inside this window station).
	sddl := "D:(A;;GA;;;BA)(A;;GA;;;SY)(A;;GA;;;OW)(A;;GA;;;" + sandboxSID + ")"
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return 0, fmt.Errorf("security descriptor: %w", err)
	}
	// SecurityDescriptorFromString returns a Go-heap copy; do NOT LocalFree it.
	sa := securityAttributes{
		length:             uint32(unsafe.Sizeof(securityAttributes{})),
		securityDescriptor: uintptr(unsafe.Pointer(sd)),
	}

	wstaName := fmt.Sprintf("pqsrt-wsta-%d-%d", os.Getpid(), time.Now().UnixNano()%1_000_000_000)
	wstaName16, err := syscall.UTF16PtrFromString(wstaName)
	if err != nil {
		return 0, err
	}
	hw, _, callErr := procCreateWindowStationW.Call(
		uintptr(unsafe.Pointer(wstaName16)), 0, uintptr(winstaAllAccess), uintptr(unsafe.Pointer(&sa)))
	if hw == 0 {
		return 0, fmt.Errorf("CreateWindowStationW: %v", callErr)
	}
	defer procCloseWindowStation.Call(hw)
	if r, _, callErr := procSetProcessWindowStation.Call(hw); r == 0 {
		return 0, fmt.Errorf("SetProcessWindowStation: %v", callErr)
	}

	deskName16, err := syscall.UTF16PtrFromString("pqsrt-desk")
	if err != nil {
		return 0, err
	}
	hd, _, callErr := procCreateDesktopW.Call(
		uintptr(unsafe.Pointer(deskName16)), 0, 0, 0, uintptr(desktopAllAccess), uintptr(unsafe.Pointer(&sa)))
	if hd == 0 {
		return 0, fmt.Errorf("CreateDesktopW: %v", callErr)
	}
	defer procCloseDesktop.Call(hd)

	desktopPath16, err := syscall.UTF16PtrFromString(wstaName + `\pqsrt-desk`)
	if err != nil {
		return 0, err
	}
	exe16, err := syscall.UTF16FromString(exe)
	if err != nil {
		return 0, err
	}
	cmd16, err := syscall.UTF16FromString(buildCommandLine(exe, exeArgs))
	if err != nil {
		return 0, err
	}

	si := startupInfoW{
		cb:        uint32(unsafe.Sizeof(startupInfoW{})),
		lpDesktop: desktopPath16,
		dwFlags:   startfUseStdHandles,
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
	runtime.KeepAlive(desktopPath16)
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

func buildCommandLine(exe string, args []string) string {
	var b strings.Builder
	b.WriteString(syscall.EscapeArg(exe))
	for _, a := range args {
		b.WriteByte(' ')
		b.WriteString(syscall.EscapeArg(a))
	}
	return b.String()
}
