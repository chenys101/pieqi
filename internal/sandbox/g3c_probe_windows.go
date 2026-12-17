//go:build windows

package sandbox

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// winG3CProbe 是 G3CHostProbe 的 Windows 只读实现：
//   - 审计策略/SACL/事件日志查询全部只读（需 SeSecurityPrivilege，仅尝试启用当前进程已持有的特权）；
//   - 探针文件只创建在调用方给出的隔离探针目录内，并仅对该文件设置预期被拒的写访问；
//   - 不修改审计策略/SACL/注册表/服务/账户/防火墙，不读取原始 4656 内容（只计数）。
type winG3CProbe struct {
	privOnce sync.Once
	privErr  error
}

func newG3CHostProbe() G3CHostProbe {
	return &winG3CProbe{}
}

var (
	advapi32G3C                = windows.NewLazySystemDLL("advapi32.dll")
	procAuditQuerySystemPolicy = advapi32G3C.NewProc("AuditQuerySystemPolicy")
	procAuditFree              = advapi32G3C.NewProc("AuditFree")

	wevtapiG3C   = windows.NewLazySystemDLL("wevtapi.dll")
	procEvtQuery = wevtapiG3C.NewProc("EvtQuery")
	procEvtNext  = wevtapiG3C.NewProc("EvtNext")
	procEvtClose = wevtapiG3C.NewProc("EvtClose")
)

const (
	g3cAuditEventFailure = 0x00000002 // POLICY_AUDIT_EVENT_FAILURE

	g3cEvtQueryChannelPath      = 0x00000001
	g3cEvtQueryForwardDirection = 0x00000100

	g3cAceTypeSystemAudit       = 0x02
	g3cAceFlagFailedAccessAudit = 0x80
	g3cEvtBatchSize             = 64
)

// auditPolicyInfo 对应 Win32 AUDIT_POLICY_INFORMATION（36 字节，与 C 布局一致）。
type auditPolicyInfo struct {
	AuditSubCategoryGuid windows.GUID
	AuditingInformation  uint32
	AuditCategoryGuid    windows.GUID
}

type g3cACLHeader struct {
	Revision byte
	Sbz1     byte
	Size     uint16
	AceCount uint16
	Sbz2     uint16
}

// auditSubcategoryGUID 映射审计子类名到稳定 GUID（不依赖本地化名称）。
func auditSubcategoryGUID(name string) (windows.GUID, bool) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "", "file system":
		return windows.GUID{
			Data1: 0x0CCE921D, Data2: 0x69AE, Data3: 0x11D9,
			Data4: [8]byte{0xBE, 0xD3, 0x50, 0x50, 0x54, 0x50, 0x30, 0x30},
		}, true
	case "handle manipulation":
		return windows.GUID{
			Data1: 0x0CCE9223, Data2: 0x69AE, Data3: 0x11D9,
			Data4: [8]byte{0xBE, 0xD3, 0x50, 0x50, 0x54, 0x50, 0x30, 0x30},
		}, true
	default:
		return windows.GUID{}, false
	}
}

// enableG3CSecurityPrivilege 尝试在当前进程令牌启用 SeSecurityPrivilege（只读查询 SACL/Security 日志需要）。
// 非提权令牌不持有该特权 → AdjustTokenPrivileges 报 ERROR_NOT_ALL_ASSIGNED（不绕过、不报错退出）。
func (p *winG3CProbe) enableG3CSecurityPrivilege() error {
	p.privOnce.Do(func() {
		p.privErr = enableCurrentProcessPrivilege("SeSecurityPrivilege")
	})
	return p.privErr
}

func enableCurrentProcessPrivilege(name string) error {
	var tok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(),
		windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &tok); err != nil {
		return err
	}
	defer func() { _ = tok.Close() }()
	ptr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	var luid windows.LUID
	if err := windows.LookupPrivilegeValue(nil, ptr, &luid); err != nil {
		return err
	}
	var tp windows.Tokenprivileges
	tp.PrivilegeCount = 1
	tp.Privileges[0].Luid = luid
	tp.Privileges[0].Attributes = windows.SE_PRIVILEGE_ENABLED
	if err := windows.AdjustTokenPrivileges(tok, false, &tp, uint32(unsafe.Sizeof(tp)), nil, nil); err != nil {
		return err
	}
	// 注：未持有该特权时 AdjustTokenPrivileges 仍返回成功（ERROR_NOT_ALL_ASSIGNED 由独立
	// GetLastError 读取，存在 goroutine 线程迁移导致读错的风险）；这里不做该判断，
	// 由随后的只读 API 调用（GetNamedSecurityInfo / EvtQuery）如实返回权限错误。
	return nil
}

// PolicyFailureEnabled 只读查询目标审计子类当前是否启用 Failure 审计（AuditQuerySystemPolicy）。
func (p *winG3CProbe) PolicyFailureEnabled(policy, subcategory string) (bool, error) {
	if strings.TrimSpace(policy) != "" && !strings.EqualFold(strings.TrimSpace(policy), G3CCoveragePolicyDefault) {
		return false, fmt.Errorf("unsupported audit policy category")
	}
	guid, ok := auditSubcategoryGUID(subcategory)
	if !ok {
		return false, fmt.Errorf("unsupported audit subcategory")
	}
	if err := p.enableG3CSecurityPrivilege(); err != nil {
		return false, err
	}
	// AuditQuerySystemPolicy 的第 3 个参数是 PAUDIT_POLICY_INFORMATION*（指针的指针）：
	// 由 API 分配 AUDIT_POLICY_INFORMATION 数组，调用方用 AuditFree 释放。
	var info *auditPolicyInfo
	r1, _, e1 := procAuditQuerySystemPolicy.Call(
		uintptr(unsafe.Pointer(&guid)), 1, uintptr(unsafe.Pointer(&info)))
	if r1 == 0 {
		if e1 != nil && e1 != syscall.Errno(0) {
			return false, e1
		}
		return false, fmt.Errorf("AuditQuerySystemPolicy failed")
	}
	if info == nil {
		return false, fmt.Errorf("AuditQuerySystemPolicy returned nil policy")
	}
	defer procAuditFree.Call(uintptr(unsafe.Pointer(info)))
	return info.AuditingInformation&g3cAuditEventFailure != 0, nil
}

// SACLFailureAuditConfigured 只读查询 path 的 SACL 是否含 Failure 审计 ACE。
func (p *winG3CProbe) SACLFailureAuditConfigured(path string) (bool, error) {
	if err := p.enableG3CSecurityPrivilege(); err != nil {
		return false, err
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.SACL_SECURITY_INFORMATION)
	if err != nil {
		return false, err
	}
	sacl, _, err := sd.SACL()
	if err != nil {
		return false, err
	}
	return aclHasFailedAccessAuditAce(sacl), nil
}

// aclHasFailedAccessAuditAce 遍历 ACL 原始字节，判断是否存在 SYSTEM_AUDIT ACE 且带 FAILED_ACCESS 标志。
func aclHasFailedAccessAuditAce(acl *windows.ACL) bool {
	if acl == nil {
		return false
	}
	hdr := (*g3cACLHeader)(unsafe.Pointer(acl))
	size := int(hdr.Size)
	count := int(hdr.AceCount)
	if size < 8 || count <= 0 {
		return false
	}
	raw := unsafe.Slice((*byte)(unsafe.Pointer(acl)), size)
	off := 8
	for i := 0; i < count; i++ {
		if off+4 > size {
			return false
		}
		aceType := raw[off]
		aceFlags := raw[off+1]
		aceSize := int(*(*uint16)(unsafe.Pointer(&raw[off+2])))
		if aceSize < 4 || off+aceSize > size {
			return false
		}
		if aceType == g3cAceTypeSystemAudit && aceFlags&g3cAceFlagFailedAccessAudit != 0 {
			return true
		}
		off += aceSize
	}
	return false
}

// PrepareProbeFile 在隔离探针目录创建探针文件，并拒绝 Everyone 的写访问（数据写/追加），
// 使随后的写打开必然 ERROR_ACCESS_DENIED（从而进入 Failure 审计路径）。
func (p *winG3CProbe) PrepareProbeFile(dir string) (string, func(), error) {
	file := filepath.Join(dir, fmt.Sprintf("g3c-probe-%d.tmp", os.Getpid()))
	if _, err := os.Lstat(file); err == nil {
		// 上次残留：先解除 deny 再删，避免遗留不可写文件。
		_ = runG3CIcacls(file, "/reset", "/Q")
		if err := os.Remove(file); err != nil {
			return "", nil, err
		}
	}
	f, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return "", nil, err
	}
	_ = f.Close()
	if err := runG3CIcacls(file, "/deny", "*S-1-1-0:(W)"); err != nil {
		_ = os.Remove(file)
		return "", nil, err
	}
	cleanup := func() {
		_ = runG3CIcacls(file, "/reset", "/Q")
		_ = os.Remove(file)
	}
	return file, cleanup, nil
}

func runG3CIcacls(args ...string) error {
	exe, err := exec.LookPath("icacls.exe")
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("icacls failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// TriggerDeniedOpen 发起一次预期被拒的写打开：ERROR_ACCESS_DENIED → nil；未被拒/其它错误 → error。
func (p *winG3CProbe) TriggerDeniedOpen(probeFile string) error {
	ptr, err := windows.UTF16PtrFromString(probeFile)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(ptr, windows.GENERIC_WRITE, 0, nil,
		windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		if err == windows.ERROR_ACCESS_DENIED || errorsIsAccessDenied(err) {
			return nil
		}
		return err
	}
	_ = windows.CloseHandle(h)
	return fmt.Errorf("probe handle open was not denied")
}

func errorsIsAccessDenied(err error) bool {
	if err == nil {
		return false
	}
	if errno, ok := err.(syscall.Errno); ok {
		return errno == windows.ERROR_ACCESS_DENIED
	}
	return false
}

// Count4656Failure 统计 [start,end] 内 Security 日志 4656 Failure 事件条数（只计数，不读内容）。
func (p *winG3CProbe) Count4656Failure(start, end time.Time) (int, error) {
	if err := p.enableG3CSecurityPrivilege(); err != nil {
		return 0, err
	}
	query := fmt.Sprintf(`*[System[(EventID=4656) and TimeCreated[@SystemTime>='%s' and @SystemTime<='%s']]]`,
		start.UTC().Format("2006-01-02T15:04:05.000Z"),
		end.UTC().Format("2006-01-02T15:04:05.000Z"))
	channel, err := windows.UTF16PtrFromString("Security")
	if err != nil {
		return 0, err
	}
	qptr, err := windows.UTF16PtrFromString(query)
	if err != nil {
		return 0, err
	}
	hq, _, e1 := procEvtQuery.Call(0,
		uintptr(unsafe.Pointer(channel)), uintptr(unsafe.Pointer(qptr)),
		g3cEvtQueryChannelPath|g3cEvtQueryForwardDirection)
	if hq == 0 {
		if e1 != nil && e1 != syscall.Errno(0) {
			return 0, e1
		}
		return 0, fmt.Errorf("EvtQuery failed")
	}
	defer procEvtClose.Call(hq)

	total := 0
	var batch [g3cEvtBatchSize]uintptr
	for {
		returned := uint32(0)
		r1, _, e2 := procEvtNext.Call(hq,
			uintptr(len(batch)), uintptr(unsafe.Pointer(&batch[0])),
			5000, 0, uintptr(unsafe.Pointer(&returned)))
		if r1 == 0 {
			if errno, ok := e2.(syscall.Errno); ok && errno == windows.ERROR_NO_MORE_ITEMS {
				break
			}
			if e2 != nil && e2 != syscall.Errno(0) {
				return 0, e2
			}
			break
		}
		total += int(returned)
		for i := uint32(0); i < returned; i++ {
			procEvtClose.Call(batch[i])
		}
	}
	return total, nil
}
