//go:build windows

package controlpipe

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

var (
	modKernel32 = syscall.NewLazyDLL("kernel32.dll")

	procCreateNamedPipeW            = modKernel32.NewProc("CreateNamedPipeW")
	procConnectNamedPipe            = modKernel32.NewProc("ConnectNamedPipe")
	procWaitForMultipleObjects      = modKernel32.NewProc("WaitForMultipleObjects")
	procGetNamedPipeClientProcessId = modKernel32.NewProc("GetNamedPipeClientProcessId")
	procCreateEventW                = modKernel32.NewProc("CreateEventW")
	procSetEvent                    = modKernel32.NewProc("SetEvent")
	procWaitNamedPipeW              = modKernel32.NewProc("WaitNamedPipeW")
	procProcessIdToSessionId        = modKernel32.NewProc("ProcessIdToSessionId")
)

const (
	pipeAccessDuplex        = 0x00000003
	fileFlagOverlapped      = 0x40000000
	pipeTypeByte            = 0x00000000
	pipeReadmodeByte        = 0x00000000
	pipeWait                = 0x00000000
	pipeRejectRemoteClients = 0x00000008
	pipeUnlimitedInstances  = 255
	pipeBufBytes            = 64 * 1024
	genericReadWrite        = 0xC0000000
	openExisting            = 3
	errPipeBusy             = syscall.Errno(231)
	errPipeConnected        = syscall.Errno(535)
	errFileNotFound         = syscall.Errno(2)
	errPathNotFound         = syscall.Errno(3)
	errOperationAborted     = syscall.Errno(995)
	errIOIncomplete         = syscall.Errno(996)
	waitFailed              = 0xFFFFFFFF
	invalidHandleValue      = ^uintptr(0)
)

type winListener struct {
	cfg       Config
	sd        *SecurityDescriptor
	stopEvent syscall.Handle
	closed    atomic.Bool

	mu      sync.Mutex
	pending syscall.Handle
	cleaned atomic.Bool
}

func newPlatformListener(cfg Config) (platformListener, error) {
	sd, err := BuildSecurityDescriptor(cfg.Security)
	if err != nil {
		return nil, err
	}
	ev, err := createEvent()
	if err != nil {
		sd.Close()
		return nil, fmt.Errorf("controlpipe: create stop event: %w", err)
	}
	l := &winListener{cfg: cfg, sd: sd, stopEvent: ev}
	// Create the first instance synchronously so the pipe exists when Start returns.
	h, err := l.createInstance()
	if err != nil {
		_ = syscall.CloseHandle(ev)
		sd.Close()
		return nil, err
	}
	l.pending = h
	return l, nil
}

func (l *winListener) createInstance() (syscall.Handle, error) {
	name, err := syscall.UTF16PtrFromString(l.cfg.PipeName)
	if err != nil {
		return 0, err
	}
	maxInst := uint32(l.cfg.MaxConnections + 1)
	if maxInst < 2 {
		maxInst = 2
	}
	if maxInst > pipeUnlimitedInstances {
		maxInst = pipeUnlimitedInstances
	}
	sa := syscall.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(syscall.SecurityAttributes{})),
		SecurityDescriptor: l.sd.Ptr(),
		InheritHandle:      0,
	}
	openMode := uintptr(pipeAccessDuplex | fileFlagOverlapped)
	pipeMode := uintptr(pipeTypeByte | pipeReadmodeByte | pipeWait | pipeRejectRemoteClients)
	r1, _, e1 := procCreateNamedPipeW.Call(
		uintptr(unsafe.Pointer(name)),
		openMode,
		pipeMode,
		uintptr(maxInst),
		uintptr(pipeBufBytes),
		uintptr(pipeBufBytes),
		0,
		uintptr(unsafe.Pointer(&sa)),
	)
	if r1 == 0 || r1 == invalidHandleValue {
		return 0, fmt.Errorf("controlpipe: CreateNamedPipeW(%s): %w", l.cfg.PipeName, errnoErr(e1))
	}
	return syscall.Handle(r1), nil
}

func (l *winListener) nextInstance() (syscall.Handle, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed.Load() {
		return 0, errListenerClosed
	}
	if l.pending != 0 {
		h := l.pending
		l.pending = 0
		return h, nil
	}
	return l.createInstance()
}

func (l *winListener) connect(h syscall.Handle) error {
	ev, err := createEvent()
	if err != nil {
		return err
	}
	defer syscall.CloseHandle(ev)
	var ov syscall.Overlapped
	ov.HEvent = ev
	r1, _, e1 := procConnectNamedPipe.Call(uintptr(h), uintptr(unsafe.Pointer(&ov)))
	if r1 != 0 {
		return nil
	}
	errno := errnoFromError(e1)
	switch errno {
	case errPipeConnected:
		return nil
	case syscall.ERROR_IO_PENDING:
		// wait for connection or stop event
	case errOperationAborted:
		if l.closed.Load() {
			return errListenerClosed
		}
		return errno
	default:
		if l.closed.Load() {
			return errListenerClosed
		}
		return fmt.Errorf("controlpipe: ConnectNamedPipe: %w", errnoErr(e1))
	}
	handles := [2]syscall.Handle{ev, l.stopEvent}
	wr, _, _ := procWaitForMultipleObjects.Call(
		2, uintptr(unsafe.Pointer(&handles[0])), 0, uintptr(waitInfinite))
	switch wr {
	case waitObject0:
		var n uint32
		if err := getOverlappedResult(h, &ov, &n, false); err != nil {
			if l.closed.Load() {
				return errListenerClosed
			}
			return err
		}
		return nil
	case waitObject0 + 1:
		_ = syscall.CancelIoEx(h, &ov)
		var ignored uint32
		_ = getOverlappedResult(h, &ov, &ignored, true)
		return errListenerClosed
	default:
		_ = syscall.CancelIoEx(h, &ov)
		return fmt.Errorf("controlpipe: WaitForMultipleObjects(%d): %w", wr, errors.New("wait failed"))
	}
}

func (l *winListener) Accept() (platformConn, error) {
	for {
		if l.closed.Load() {
			return platformConn{}, errListenerClosed
		}
		h, err := l.nextInstance()
		if err != nil {
			return platformConn{}, err
		}
		if err := l.connect(h); err != nil {
			_ = syscall.CloseHandle(h)
			if l.closed.Load() {
				return platformConn{}, errListenerClosed
			}
			return platformConn{}, err
		}
		var pid uint32
		r1, _, e1 := procGetNamedPipeClientProcessId.Call(uintptr(h), uintptr(unsafe.Pointer(&pid)))
		if r1 == 0 {
			_ = syscall.CloseHandle(h)
			return platformConn{}, fmt.Errorf("controlpipe: GetNamedPipeClientProcessId: %w", errnoErr(e1))
		}
		st := newWinStream(h)
		return platformConn{
			stream:    st,
			clientPID: pid,
			closeFn:   func() { _ = st.Close() },
		}, nil
	}
}

func (l *winListener) Close() error {
	if !l.closed.CompareAndSwap(false, true) {
		return nil
	}
	if l.stopEvent != 0 {
		_, _, _ = procSetEvent.Call(uintptr(l.stopEvent))
	}
	l.mu.Lock()
	if l.pending != 0 {
		_ = syscall.CloseHandle(l.pending)
		l.pending = 0
	}
	l.mu.Unlock()
	return nil
}

func (l *winListener) Cleanup() error {
	l.Close()
	if !l.cleaned.CompareAndSwap(false, true) {
		return nil
	}
	if l.stopEvent != 0 {
		_ = syscall.CloseHandle(l.stopEvent)
		l.stopEvent = 0
	}
	if l.sd != nil {
		l.sd.Close()
	}
	return nil
}

// Dial connects to a local control pipe as a client (used by tests and minimal
// callers). timeout bounds connect retries on a busy/not-yet-existing pipe.
func Dial(pipeName string, timeout time.Duration) (Stream, error) {
	if err := ValidatePipeName(pipeName); err != nil {
		return nil, err
	}
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	deadline := time.Now().Add(timeout)
	name, err := syscall.UTF16PtrFromString(pipeName)
	if err != nil {
		return nil, err
	}
	for {
		h, err := syscall.CreateFile(name, genericReadWrite, 0, nil, openExisting, fileFlagOverlapped, 0)
		if err == nil {
			return newWinStream(h), nil
		}
		errno := errnoFromError(err)
		if errno != errPipeBusy && errno != errFileNotFound && errno != errPathNotFound {
			return nil, fmt.Errorf("controlpipe: dial %s: %w", pipeName, err)
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil, fmt.Errorf("controlpipe: dial %s timed out (%v): %w", pipeName, err, context.DeadlineExceeded)
		}
		ms := uint32(remaining / time.Millisecond)
		if ms < 1 {
			ms = 1
		}
		_, _, _ = procWaitNamedPipeW.Call(uintptr(unsafe.Pointer(name)), uintptr(ms))
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("controlpipe: dial %s timed out (%v): %w", pipeName, err, context.DeadlineExceeded)
		}
	}
}

func errnoFromError(err error) syscall.Errno {
	if err == nil {
		return 0
	}
	if e, ok := err.(syscall.Errno); ok {
		return e
	}
	var e syscall.Errno
	if errors.As(err, &e) {
		return e
	}
	return 0
}

func platformCurrentSessionID() (uint32, error) {
	pidR1, _, _ := procGetCurrentProcessId.Call()
	var sid uint32
	r1, _, e1 := procProcessIdToSessionId.Call(pidR1, uintptr(unsafe.Pointer(&sid)))
	if r1 == 0 {
		return 0, errnoErr(e1)
	}
	return sid, nil
}
