//go:build windows

package sandbox

import (
	"fmt"
	"os/exec"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// restrictedTokenPlatform Windows 受限令牌句柄封装。
type restrictedTokenPlatform struct {
	mu     sync.Mutex
	handle windows.Token
	closed bool
}

const (
	// disableMaxPrivilegeFlag 对应 advapi32!CreateRestrictedToken 标志位 0x1（DISABLE_MAX_PRIVILEGE）。
	disableMaxPrivilegeFlag = 0x1
)

var procCreateRestrictedToken = windows.NewLazySystemDLL("advapi32.dll").NewProc("CreateRestrictedToken")

func newRestrictedTokenPlatform(taskID string, attempt int) (*restrictedTokenPlatform, error) {
	_ = taskID
	_ = attempt
	// TOKEN_ASSIGN_PRIMARY 必须一并请求：CreateRestrictedToken 返回的令牌句柄要交给
	// CreateProcessAsUser 启动子进程；只请求 TOKEN_DUPLICATE|TOKEN_QUERY 时
	// 非提权账户下 SysProcAttr.Token 启动会失败（Access is denied / errno 5）。
	// 该权限仍是当前用户对自身令牌的标准访问，不需要提权，也不改用未受限宿主令牌。
	var existing windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(),
		windows.TOKEN_DUPLICATE|windows.TOKEN_QUERY|windows.TOKEN_ASSIGN_PRIMARY, &existing); err != nil {
		return nil, fmt.Errorf("sandbox: OpenProcessToken for restricted token: %w", err)
	}
	defer func() { _ = existing.Close() }()

	if err := procCreateRestrictedToken.Find(); err != nil {
		return nil, fmt.Errorf("sandbox: CreateRestrictedToken lookup: %w", err)
	}
	var newToken windows.Handle
	r1, _, e1 := procCreateRestrictedToken.Call(
		uintptr(existing),
		uintptr(disableMaxPrivilegeFlag),
		0, 0, // DisableSidCount, SidsToDisable
		0, 0, // DeletePrivilegeCount, PrivilegesToDelete
		0, 0, // RestrictedSidCount, SidsToRestrict
		uintptr(unsafe.Pointer(&newToken)),
	)
	if r1 == 0 {
		if e1 != syscall.Errno(0) {
			return nil, fmt.Errorf("sandbox: CreateRestrictedToken: %w", e1)
		}
		return nil, fmt.Errorf("sandbox: CreateRestrictedToken failed")
	}
	if newToken == 0 || newToken == windows.InvalidHandle {
		return nil, fmt.Errorf("sandbox: CreateRestrictedToken returned invalid handle")
	}
	return &restrictedTokenPlatform{handle: windows.Token(newToken)}, nil
}

func (p *restrictedTokenPlatform) valid() bool {
	if p == nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return !p.closed && p.handle != 0 && p.handle != windows.Token(windows.InvalidHandle)
}

func (p *restrictedTokenPlatform) close() error {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || p.handle == 0 || p.handle == windows.Token(windows.InvalidHandle) {
		p.closed = true
		return nil
	}
	p.closed = true
	h := p.handle
	p.handle = 0
	return windows.CloseHandle(windows.Handle(h))
}

// applyFsHelperToken 将受限令牌挂到子进程 SysProcAttr.Token（Windows CreateProcessAsUser）。
func applyFsHelperToken(cmd *exec.Cmd, tok *RestrictedAttemptToken) error {
	if tok == nil {
		return nil
	}
	if !tok.Valid() || tok.plat == nil {
		return fmt.Errorf("sandbox: restricted token is closed/invalid")
	}
	tok.plat.mu.Lock()
	h := tok.plat.handle
	tok.plat.mu.Unlock()
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Token = syscall.Token(h)
	// 不额外继承宿主句柄，明确保持 AdditionalInheritedHandles 为空。
	cmd.SysProcAttr.AdditionalInheritedHandles = nil
	return nil
}
