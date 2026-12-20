//go:build windows

package pipe

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

type winBackend struct {
	name    string
	handle  syscall.Handle
	sdPtr   uintptr
	writeMu sync.Mutex

	closeOnce sync.Once
	closeErr  error
}

func buildSecurityDescriptor(sddl string) (uintptr, error) {
	p, err := syscall.UTF16PtrFromString(sddl)
	if err != nil {
		return 0, err
	}
	var sdPtr uintptr
	r1, _, e1 := procConvertStringSDToSD.Call(
		uintptr(unsafe.Pointer(p)),
		uintptr(sddlRevision1),
		uintptr(unsafe.Pointer(&sdPtr)),
		0,
	)
	if r1 == 0 {
		return 0, fmt.Errorf("pipe: ConvertStringSecurityDescriptorToSecurityDescriptorW: %w", errnoErr(e1))
	}
	return sdPtr, nil
}

func newPlatformServer(cfg Config) (*Server, error) {
	name := cfg.PipeName
	if name == "" {
		var err error
		name, err = RandomPipeName()
		if err != nil {
			return nil, err
		}
	}
	if !strings.HasPrefix(name, `\\.\pipe\`) {
		return nil, fmt.Errorf("pipe: invalid pipe name %q: must start with named pipe prefix", name)
	}
	sddl, err := BuildSDDL(cfg.UserSID, cfg.SandboxSID)
	if err != nil {
		return nil, err
	}
	sdPtr, err := buildSecurityDescriptor(sddl)
	if err != nil {
		return nil, err
	}
	namePtr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		syscall.LocalFree(syscall.Handle(sdPtr))
		return nil, err
	}
	buf := cfg.BufferSize
	if buf <= 0 {
		buf = pipeBufBytesDefault
	}
	sa := syscall.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(syscall.SecurityAttributes{})),
		SecurityDescriptor: sdPtr,
		InheritHandle:      0,
	}
	openMode := uintptr(pipeAccessOutbound | fileFlagOverlapped | fileFlagFirstPipeInstance)
	pipeMode := uintptr(pipeTypeByte | pipeReadmodeByte | pipeWait | pipeRejectRemoteClients)
	r1, _, e1 := procCreateNamedPipeW.Call(
		uintptr(unsafe.Pointer(namePtr)),
		openMode,
		pipeMode,
		uintptr(1), // single instance
		uintptr(buf),
		uintptr(buf),
		0,
		uintptr(unsafe.Pointer(&sa)),
	)
	if r1 == 0 || r1 == invalidHandleValue {
		syscall.LocalFree(syscall.Handle(sdPtr))
		return nil, fmt.Errorf("pipe: CreateNamedPipeW(%s): %w", name, errnoErr(e1))
	}
	b := &winBackend{name: name, handle: syscall.Handle(r1), sdPtr: sdPtr}
	return newServerWithBackend(name, cfg, b), nil
}

func (b *winBackend) Connect(ctx context.Context) error {
	ev, err := createEvent()
	if err != nil {
		return err
	}
	defer syscall.CloseHandle(ev)
	var ov syscall.Overlapped
	ov.HEvent = ev
	r1, _, e1 := procConnectNamedPipe.Call(uintptr(b.handle), uintptr(unsafe.Pointer(&ov)))
	if r1 != 0 {
		return nil
	}
	errno := errnoErr(e1)
	switch {
	case errors.Is(errno, errPipeConnected):
		return nil
	case errors.Is(errno, syscall.ERROR_IO_PENDING):
		// wait below
	case errors.Is(errno, errOperationAborted):
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		return fmt.Errorf("pipe: ConnectNamedPipe aborted: %w", errno)
	default:
		return fmt.Errorf("pipe: ConnectNamedPipe: %w", errno)
	}

	waitDone := make(chan struct{})
	if ctx.Done() != nil {
		go func() {
			select {
			case <-ctx.Done():
				_, _, _ = procCancelIoEx.Call(uintptr(b.handle), uintptr(unsafe.Pointer(&ov)))
			case <-waitDone:
			}
		}()
	}
	_, werr := syscall.WaitForSingleObject(ev, waitInfinite)
	close(waitDone)

	var n uint32
	gerr := getOverlappedResult(b.handle, &ov, &n, true)
	if cerr := ctx.Err(); cerr != nil {
		_, _, _ = procCancelIoEx.Call(uintptr(b.handle), uintptr(unsafe.Pointer(&ov)))
		_ = b.Disconnect()
		return cerr
	}
	if werr != nil {
		return fmt.Errorf("pipe: wait ConnectNamedPipe: %w", werr)
	}
	if gerr != nil {
		if errors.Is(gerr, errOperationAborted) {
			return fmt.Errorf("pipe: ConnectNamedPipe aborted: %w", gerr)
		}
		return fmt.Errorf("pipe: ConnectNamedPipe result: %w", gerr)
	}
	return nil
}

func (b *winBackend) ClientPID() (uint32, error) {
	var pid uint32
	r1, _, e1 := procGetNamedPipeClientProcessId.Call(
		uintptr(b.handle), uintptr(unsafe.Pointer(&pid)))
	if r1 == 0 {
		return 0, fmt.Errorf("pipe: GetNamedPipeClientProcessId: %w", errnoErr(e1))
	}
	return pid, nil
}

func (b *winBackend) Disconnect() error {
	r1, _, e1 := procDisconnectNamedPipe.Call(uintptr(b.handle))
	if r1 == 0 {
		errno := errnoErr(e1)
		if errors.Is(errno, errPipeNotConnected) {
			return nil
		}
		return fmt.Errorf("pipe: DisconnectNamedPipe: %w", errno)
	}
	return nil
}

func (b *winBackend) Write(ctx context.Context, p []byte) (int, error) {
	b.writeMu.Lock()
	defer b.writeMu.Unlock()
	total := 0
	for total < len(p) {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		n, err := b.writeOnce(ctx, p[total:])
		total += n
		if err != nil {
			return total, err
		}
		if n == 0 {
			return total, io.ErrShortWrite
		}
	}
	return total, nil
}

func (b *winBackend) writeOnce(ctx context.Context, p []byte) (int, error) {
	ev, err := createEvent()
	if err != nil {
		return 0, err
	}
	defer syscall.CloseHandle(ev)
	var ov syscall.Overlapped
	ov.HEvent = ev
	var written uint32
	r1, _, e1 := procWriteFile.Call(
		uintptr(b.handle),
		uintptr(unsafe.Pointer(&p[0])),
		uintptr(len(p)),
		uintptr(unsafe.Pointer(&written)),
		uintptr(unsafe.Pointer(&ov)),
	)
	if r1 != 0 {
		return int(written), nil
	}
	errno := errnoErr(e1)
	if !errors.Is(errno, syscall.ERROR_IO_PENDING) {
		return 0, fmt.Errorf("pipe: WriteFile: %w", errno)
	}
	waitDone := make(chan struct{})
	if ctx.Done() != nil {
		go func() {
			select {
			case <-ctx.Done():
				_, _, _ = procCancelIoEx.Call(uintptr(b.handle), uintptr(unsafe.Pointer(&ov)))
			case <-waitDone:
			}
		}()
	}
	_, werr := syscall.WaitForSingleObject(ev, waitInfinite)
	close(waitDone)
	var n uint32
	gerr := getOverlappedResult(b.handle, &ov, &n, true)
	if cerr := ctx.Err(); cerr != nil {
		_, _, _ = procCancelIoEx.Call(uintptr(b.handle), uintptr(unsafe.Pointer(&ov)))
		return int(n), cerr
	}
	if werr != nil {
		return int(n), fmt.Errorf("pipe: wait WriteFile: %w", werr)
	}
	if gerr != nil {
		return int(n), fmt.Errorf("pipe: WriteFile result: %w", gerr)
	}
	return int(n), nil
}

func (b *winBackend) Close() error {
	b.closeOnce.Do(func() {
		var errs []error
		if b.handle != 0 {
			if err := syscall.CloseHandle(b.handle); err != nil && !errors.Is(err, syscall.Errno(6)) {
				errs = append(errs, err)
			}
			b.handle = 0
		}
		if b.sdPtr != 0 {
			syscall.LocalFree(syscall.Handle(b.sdPtr))
			b.sdPtr = 0
		}
		b.closeErr = errors.Join(errs...)
	})
	return b.closeErr
}
