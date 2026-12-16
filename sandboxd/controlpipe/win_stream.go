//go:build windows

package controlpipe

import (
	"io"
	"os"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var procGetOverlappedResult = modKernel32.NewProc("GetOverlappedResult")

const (
	errNoData           = syscall.Errno(232)
	errPipeNotConnected = syscall.Errno(233)
	waitObject0         = 0
	waitTimeout         = 258
	waitInfinite        = 0xFFFFFFFF
)

// winStream wraps an overlapped named-pipe handle with per-operation deadlines.
type winStream struct {
	h syscall.Handle

	mu            sync.Mutex
	closed        bool
	closeOnce     sync.Once
	readDeadline  time.Time
	writeDeadline time.Time
	active        *syscall.Overlapped
}

func newWinStream(h syscall.Handle) *winStream {
	return &winStream{h: h}
}

func (s *winStream) SetReadDeadline(t time.Time) error {
	s.mu.Lock()
	s.readDeadline = t
	s.mu.Unlock()
	return nil
}

func (s *winStream) SetWriteDeadline(t time.Time) error {
	s.mu.Lock()
	s.writeDeadline = t
	s.mu.Unlock()
	return nil
}

func (s *winStream) Close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		if s.active != nil {
			_ = syscall.CancelIoEx(s.h, s.active)
		}
		s.mu.Unlock()
		_ = syscall.CloseHandle(s.h)
	})
	return nil
}

func (s *winStream) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	return s.doIO(p, true)
}

func (s *winStream) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	return s.doIO(p, false)
}

func (s *winStream) doIO(p []byte, isRead bool) (int, error) {
	ev, err := createEvent()
	if err != nil {
		return 0, err
	}
	defer syscall.CloseHandle(ev)
	var ov syscall.Overlapped
	ov.HEvent = ev

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return 0, io.ErrClosedPipe
	}
	s.active = &ov
	deadline := s.writeDeadline
	if isRead {
		deadline = s.readDeadline
	}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if s.active == &ov {
			s.active = nil
		}
		s.mu.Unlock()
		runtime.KeepAlive(&ov)
	}()

	var done uint32
	if isRead {
		err = syscall.ReadFile(s.h, p, &done, &ov)
	} else {
		err = syscall.WriteFile(s.h, p, &done, &ov)
	}
	if err == nil {
		if done == 0 {
			if isRead {
				return 0, io.EOF
			}
			return 0, io.ErrShortWrite
		}
		return int(done), nil
	}
	if err != syscall.ERROR_IO_PENDING {
		return 0, normalizeIOErr(err)
	}
	ms := waitMillis(deadline)
	st, werr := syscall.WaitForSingleObject(ev, ms)
	if werr != nil {
		_ = syscall.CancelIoEx(s.h, &ov)
		return 0, werr
	}
	if st == waitTimeout {
		_ = syscall.CancelIoEx(s.h, &ov)
		var ignored uint32
		_ = getOverlappedResult(s.h, &ov, &ignored, true)
		return 0, os.ErrDeadlineExceeded
	}
	if st != waitObject0 {
		_ = syscall.CancelIoEx(s.h, &ov)
		return 0, io.ErrClosedPipe
	}
	var n uint32
	if err := getOverlappedResult(s.h, &ov, &n, false); err != nil {
		return 0, normalizeIOErr(err)
	}
	return int(n), nil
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

func createEvent() (syscall.Handle, error) {
	r1, _, e1 := procCreateEventW.Call(0, 1, 0, 0)
	if r1 == 0 {
		return 0, errnoErr(e1)
	}
	return syscall.Handle(r1), nil
}

func waitMillis(deadline time.Time) uint32 {
	if deadline.IsZero() {
		return waitInfinite
	}
	d := time.Until(deadline)
	if d <= 0 {
		return 0
	}
	ms := d / time.Millisecond
	if ms <= 0 {
		return 1
	}
	if ms >= time.Duration(waitInfinite-1) {
		return waitInfinite - 1
	}
	return uint32(ms)
}

func normalizeIOErr(err error) error {
	if err == nil {
		return nil
	}
	if err == syscall.ERROR_BROKEN_PIPE || err == errNoData || err == errPipeNotConnected {
		return io.EOF
	}
	if err == syscall.ERROR_OPERATION_ABORTED {
		return io.ErrClosedPipe
	}
	return err
}
