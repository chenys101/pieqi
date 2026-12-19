//go:build windows

package pipe

import (
	"errors"
	"fmt"
	"syscall"
	"unsafe"
)

var (
	modKernel32 = syscall.NewLazyDLL("kernel32.dll")
	modAdvapi32 = syscall.NewLazyDLL("advapi32.dll")

	procCreateNamedPipeW            = modKernel32.NewProc("CreateNamedPipeW")
	procConnectNamedPipe            = modKernel32.NewProc("ConnectNamedPipe")
	procDisconnectNamedPipe         = modKernel32.NewProc("DisconnectNamedPipe")
	procGetNamedPipeClientProcessId = modKernel32.NewProc("GetNamedPipeClientProcessId")
	procCreateEventW                = modKernel32.NewProc("CreateEventW")
	procCancelIoEx                  = modKernel32.NewProc("CancelIoEx")
	procGetOverlappedResult         = modKernel32.NewProc("GetOverlappedResult")
	procWriteFile                   = modKernel32.NewProc("WriteFile")

	procConvertStringSDToSD = modAdvapi32.NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW")
)

const (
	pipeAccessOutbound        = 0x00000002
	fileFlagOverlapped        = 0x40000000
	fileFlagFirstPipeInstance = 0x00080000
	pipeTypeByte              = 0x00000000
	pipeReadmodeByte          = 0x00000000
	pipeWait                  = 0x00000000
	pipeRejectRemoteClients   = 0x00000008
	pipeBufBytesDefault       = 64 * 1024
	invalidHandleValue        = ^uintptr(0)
	waitInfinite              = 0xFFFFFFFF
	sddlRevision1             = 1
	errPipeConnected          = syscall.Errno(535)
	errPipeNotConnected       = syscall.Errno(233)
	errOperationAborted       = syscall.Errno(995)
)

func errnoErr(e error) error {
	if e == nil {
		return errors.New("windows API failed")
	}
	if errno, ok := e.(syscall.Errno); ok {
		if errno == 0 {
			return errors.New("windows API failed")
		}
		return errno
	}
	return e
}

func createEvent() (syscall.Handle, error) {
	r1, _, e1 := procCreateEventW.Call(0, 1, 0, 0)
	if r1 == 0 {
		return 0, errnoErr(e1)
	}
	return syscall.Handle(r1), nil
}

func getOverlappedResult(h syscall.Handle, ov *syscall.Overlapped, n *uint32, wait bool) error {
	var waitFlag uintptr
	if wait {
		waitFlag = 1
	}
	r1, _, e1 := procGetOverlappedResult.Call(
		uintptr(h), uintptr(unsafe.Pointer(ov)), uintptr(unsafe.Pointer(n)), waitFlag)
	if r1 == 0 {
		return errnoErr(e1)
	}
	return nil
}

func canonicalSID(s string) (string, error) {
	s = trimSpace(s)
	if s == "" {
		return "", errors.New("empty SID")
	}
	sid, err := syscall.StringToSid(s)
	if err != nil {
		return "", fmt.Errorf("invalid SID %q: %w", s, err)
	}
	out, err := sid.String()
	if err != nil {
		return "", fmt.Errorf("format SID %q: %w", s, err)
	}
	return out, nil
}

func trimSpace(s string) string {
	start := 0
	for start < len(s) && (s[start] == ' ' || s[start] == '\t' || s[start] == '\r' || s[start] == '\n') {
		start++
	}
	end := len(s)
	for end > start && (s[end-1] == ' ' || s[end-1] == '\t' || s[end-1] == '\r' || s[end-1] == '\n') {
		end--
	}
	return s[start:end]
}
