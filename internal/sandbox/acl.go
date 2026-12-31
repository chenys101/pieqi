package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"pieqi/internal/exechide"
	"sort"
	"strings"
	"sync"
)

// M2-4：ACL 生命周期抽象（后端可注入；真实 srt-win adapter 仅作接线，单测不执行）。
//
// 冻结口径（v5 / M0-0 §9.1 / 实测 spike S3）：
//   - 临时授权禁止 icacls；生产后端只能是 srt-win acl（adapter 见 acl_srtwin 部分）；
//   - 授权对象是 per-Attempt principal（attempt:<TaskID>:<Attempt>），ACL/SID 按
//     Attempt/TaskID 前缀幂等回收（Reaper）；
//   - Grant/Revoke 同步返回 applied revision，只有 applied == current 才放行；
//     apply 失败 fail-closed（不推进 applied revision）；
//   - 本批只做抽象接口 + fake 后端 + adapter 代码；单测不得调用真实 srt-win。

// ACL 操作名（fake 调用记录/失败注入用）。
const (
	ACLOpGrantRead       = "grant_read"
	ACLOpRevokeRead      = "revoke_read"
	ACLOpGrantWrite      = "grant_write"
	ACLOpRevokeWrite     = "revoke_write"
	ACLOpGrantDenyRead   = "grant_deny_read"
	ACLOpRevokeDeny      = "revoke_deny_read"
	ACLOpGrantDenyWrite  = "grant_deny_write"
	ACLOpRevokeDenyWrite = "revoke_deny_write"
	ACLOpRestoreDenies   = "restore_denies"
	ACLOpRevokeAll       = "revoke_principal"
	ACLOpList            = "list_principals"
)

// ACL 访问权限种类。
const (
	ACLAccessRead      = "read"
	ACLAccessWrite     = "write"
	ACLAccessDenyRead  = "deny_read"
	ACLAccessDenyWrite = "deny_write"
)

// ACL 结构化错误原因码。
const (
	ACLCodeInvalidRequest   = "acl_invalid_request"
	ACLCodeBackendFailure   = "acl_backend_failure"
	ACLCodeApplyFailed      = "acl_apply_failed"
	ACLCodeUnsupported      = "acl_unsupported"
	ACLCodeRootNotEmpty     = "root_not_empty"
	ACLCodeRootInvalid      = "root_invalid"
	ACLCodeRootGrantMissing = "root_write_grant_missing"
)

var (
	ErrACLInvalid   = errors.New("sandbox: invalid acl request")
	ErrACLApplyFail = errors.New("sandbox: acl apply failed")
)

// ACLError ACL 生命周期结构化错误（fail-closed；可 errors.As 取 ReasonCode）。
type ACLError struct {
	Code      string `json:"code"`
	Op        string `json:"op,omitempty"`
	LeaseID   string `json:"lease_id,omitempty"`
	Principal string `json:"principal,omitempty"`
	Path      string `json:"path,omitempty"`
	Detail    string `json:"detail,omitempty"`
	Err       error  `json:"-"`
}

func (e *ACLError) Error() string {
	if e == nil {
		return ""
	}
	msg := "sandbox: " + e.Code
	if e.Op != "" {
		msg += " op=" + e.Op
	}
	if e.Principal != "" {
		msg += fmt.Sprintf(" principal=%q", e.Principal)
	}
	if e.Path != "" {
		msg += fmt.Sprintf(" path=%q", e.Path)
	}
	if e.Detail != "" {
		msg += ": " + e.Detail
	}
	if e.Err != nil {
		msg += ": " + e.Err.Error()
	}
	return msg
}

func (e *ACLError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func (e *ACLError) ReasonCode() string {
	if e == nil {
		return ""
	}
	return e.Code
}

// ACLEntry 一条已物化的 ACL 授权（fake 查询/断言用）。
type ACLEntry struct {
	Principal string `json:"principal"`
	Path      string `json:"path"`
	Access    string `json:"access"`
}

// Key 唯一标识一条 ACL 项。
func (e ACLEntry) Key() string {
	return e.Principal + "\x00" + e.Path + "\x00" + e.Access
}

// ACLBackend 可注入的 OS ACL 后端最小集。
//
// 语义约定：
//   - Grant*/Revoke* 幂等（重复授予/撤销不报错）；
//   - ListPrincipals(prefix) 返回当前仍有 ACL/主体的 principal（按字典序可选）；
//   - RevokePrincipal 删除该 principal 的全部 ACL/SID（幂等：不存在返回 nil）；
//   - 任何失败返回非 nil error，调用方 fail-closed。
type ACLBackend interface {
	GrantRead(principal, path string) error
	RevokeRead(principal, path string) error
	GrantWrite(principal, path string) error
	RevokeWrite(principal, path string) error
	GrantDenyRead(principal, path string) error
	RevokeDenyRead(principal, path string) error
	GrantDenyWrite(principal, path string) error
	RevokeDenyWrite(principal, path string) error
	// RestoreDenies 释放该 holder 的全部 deny-read/deny-write 声明（srt-win `acl restore` 语义）。
	RestoreDenies(principal string) error
	ListPrincipals(prefix string) ([]string, error)
	RevokePrincipal(principal string) error
}

// OverlayDenyWriteBackend 可选后端扩展：布局 overlay 的 deny-write-only 目标走此入口。
// 目录跳过递归硬链接/reparse 预检（位于任务写根内、非宿主秘密；大目录如 .worktrees
// 扫描会阻塞且合法 node_modules junction 会 fail-closed）；文件目标仍做硬链接预检。
// 未实现本接口的后端回退 ACLBackend.GrantDenyWrite（行为不变）。
type OverlayDenyWriteBackend interface {
	GrantOverlayDenyWrite(principal, path string) error
}

// ReadGrantInspector 可选后端扩展：报告某已物化读授权当前是否仍存在（OS/后端状态）。
// 用于 doctor 探针后按需恢复读授权：只重授被外部 holder 级 revoke 抹掉的读 ACE，
// 保留已物化任务重复 EnsureTaskReady 的幂等快路径（不无谓重发 ACL 命令）。
type ReadGrantInspector interface {
	HasReadGrant(principal, path string) bool
}

// AllowClaimAdopter 可选后端扩展：启动对账（ReconcileLeasesOnStartup）把持久化租约
// （SQLite sandbox_leases）里的 allow claim 重新登记进进程内追踪表，不重复执行 ACL 命令
// （OS DACL 已由上次运行物化；read claim 的 OS 侧缺失另由 RestampReadGrants 按状态补齐）。
// 跨重启后 SrtWinACLBackend 的 per-path principal 引用计数与 ListPrincipals 都是内存态：
// 不重建则 Reaper/RevokePrincipal 看不到孤儿 principal（清理假成功），且 last-principal
// 判定失准可能误 forget 仍被其他 Attempt 使用的写根（I7）。
type AllowClaimAdopter interface {
	AdoptAllowClaims(grants []LeaseGrant)
}

// ACLBackendCall fake 调用记录。
type ACLBackendCall struct {
	Op        string `json:"op"`
	Principal string `json:"principal"`
	Path      string `json:"path,omitempty"`
}

// ACLFailureFunc fake 失败注入回调；返回非 nil 则此次调用失败。
type ACLFailureFunc func(op, principal, path string) error

// FakeACLBackend 内存 ACL 后端（单测/契约测试用；不触碰真实 OS ACL）。
type FakeACLBackend struct {
	mu       sync.Mutex
	entries  map[string]ACLEntry // Key() -> entry
	order    []string
	known    map[string]struct{} // 主体/SID 登记（即使条目为空也视为已有 SID）
	calls    []ACLBackendCall
	failFunc ACLFailureFunc
}

// NewFakeACLBackend 构造 fake ACL 后端。
func NewFakeACLBackend() *FakeACLBackend {
	return &FakeACLBackend{
		entries: make(map[string]ACLEntry),
		known:   make(map[string]struct{}),
	}
}

// SetFailure 注入下一次/后续调用失败（fn=nil 清除）。
func (f *FakeACLBackend) SetFailure(fn ACLFailureFunc) {
	if f == nil {
		return
	}
	f.mu.Lock()
	f.failFunc = fn
	f.mu.Unlock()
}

func (f *FakeACLBackend) check(op, principal, path string) error {
	if f == nil {
		return &ACLError{Code: ACLCodeBackendFailure, Op: op, Principal: principal, Path: path, Detail: "nil fake backend"}
	}
	if f.failFunc != nil {
		if err := f.failFunc(op, principal, path); err != nil {
			return err
		}
	}
	needsPath := op != ACLOpList && op != ACLOpRevokeAll
	if strings.TrimSpace(principal) == "" || (needsPath && path == "") {
		return &ACLError{Code: ACLCodeInvalidRequest, Op: op, Principal: principal, Path: path, Detail: "principal and path required"}
	}
	return nil
}

func (f *FakeACLBackend) add(op, access, principal, path string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, ACLBackendCall{Op: op, Principal: principal, Path: path})
	if err := f.check(op, principal, path); err != nil {
		return err
	}
	e := ACLEntry{Principal: principal, Path: path, Access: access}
	key := e.Key()
	if _, ok := f.entries[key]; !ok {
		f.order = append(f.order, key)
	}
	f.entries[key] = e
	f.known[principal] = struct{}{}
	return nil
}

func (f *FakeACLBackend) remove(op, access, principal, path string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, ACLBackendCall{Op: op, Principal: principal, Path: path})
	if err := f.check(op, principal, path); err != nil {
		return err
	}
	delete(f.entries, ACLEntry{Principal: principal, Path: path, Access: access}.Key())
	return nil
}

func (f *FakeACLBackend) GrantRead(principal, path string) error {
	return f.add(ACLOpGrantRead, ACLAccessRead, principal, path)
}
func (f *FakeACLBackend) RevokeRead(principal, path string) error {
	return f.remove(ACLOpRevokeRead, ACLAccessRead, principal, path)
}
func (f *FakeACLBackend) GrantWrite(principal, path string) error {
	return f.add(ACLOpGrantWrite, ACLAccessWrite, principal, path)
}
func (f *FakeACLBackend) RevokeWrite(principal, path string) error {
	return f.remove(ACLOpRevokeWrite, ACLAccessWrite, principal, path)
}
func (f *FakeACLBackend) GrantDenyRead(principal, path string) error {
	return f.add(ACLOpGrantDenyRead, ACLAccessDenyRead, principal, path)
}
func (f *FakeACLBackend) RevokeDenyRead(principal, path string) error {
	return f.remove(ACLOpRevokeDeny, ACLAccessDenyRead, principal, path)
}
func (f *FakeACLBackend) GrantDenyWrite(principal, path string) error {
	return f.add(ACLOpGrantDenyWrite, ACLAccessDenyWrite, principal, path)
}
func (f *FakeACLBackend) RevokeDenyWrite(principal, path string) error {
	return f.remove(ACLOpRevokeDenyWrite, ACLAccessDenyWrite, principal, path)
}

// RestoreDenies 释放该 principal 的全部 deny ACE（幂等）。
func (f *FakeACLBackend) RestoreDenies(principal string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, ACLBackendCall{Op: ACLOpRestoreDenies, Principal: principal})
	if err := f.check(ACLOpRestoreDenies, principal, ""); err != nil {
		return err
	}
	for k, e := range f.entries {
		if e.Principal == principal && (e.Access == ACLAccessDenyRead || e.Access == ACLAccessDenyWrite) {
			delete(f.entries, k)
		}
	}
	return nil
}

// ListPrincipals 返回以 prefix 开头且有 ACL/SID 的 principal（字典序）。
func (f *FakeACLBackend) ListPrincipals(prefix string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, ACLBackendCall{Op: ACLOpList, Principal: prefix})
	if err := f.check(ACLOpList, "*", ""); err != nil {
		return nil, err
	}
	seen := map[string]struct{}{}
	for p := range f.known {
		if strings.HasPrefix(p, prefix) {
			seen[p] = struct{}{}
		}
	}
	for _, e := range f.entries {
		if strings.HasPrefix(e.Principal, prefix) {
			seen[e.Principal] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	sort.Strings(out)
	return out, nil
}

// RevokePrincipal 回收 principal 的全部 ACL/SID（幂等；不存在返回 nil）。
func (f *FakeACLBackend) RevokePrincipal(principal string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, ACLBackendCall{Op: ACLOpRevokeAll, Principal: principal})
	if err := f.check(ACLOpRevokeAll, principal, ""); err != nil {
		return err
	}
	for k, e := range f.entries {
		if e.Principal == principal {
			delete(f.entries, k)
		}
	}
	delete(f.known, principal)
	return nil
}

// HasEntry 报告某 principal/path/access 是否已物化。
func (f *FakeACLBackend) HasEntry(principal, path, access string) bool {
	if f == nil {
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.entries[ACLEntry{Principal: principal, Path: path, Access: access}.Key()]
	return ok
}

// HasReadGrant 报告某 principal/path 的读授权是否仍存在于当前后端条目中。
func (f *FakeACLBackend) HasReadGrant(principal, path string) bool {
	if f == nil {
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	want := srtWinPathKey(path)
	for _, e := range f.entries {
		if e.Principal == principal && e.Access == ACLAccessRead && srtWinPathKey(e.Path) == want {
			return true
		}
	}
	return false
}

// RevokeHolderSessionReads 模拟 srt-win `acl revoke --holder-pid <holder>` 的 holder 级
// 会话读撤销语义：清除该 holder 下所有 principal 的 read 授权（保留 persistent write/deny）。
// 仅用于回归测试 doctor 探针 cleanupGrant 与运行时共享 holder 时的根因。
func (f *FakeACLBackend) RevokeHolderSessionReads() {
	if f == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for k, e := range f.entries {
		if e.Access == ACLAccessRead {
			delete(f.entries, k)
		}
	}
}

// HasPrincipal 报告该 principal（ACL 或 SID）是否仍存在。
func (f *FakeACLBackend) HasPrincipal(principal string) bool {
	if f == nil {
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.known[principal]; ok {
		return true
	}
	for _, e := range f.entries {
		if e.Principal == principal {
			return true
		}
	}
	return false
}

// Entries 返回当前全部 ACL 项（按插入顺序）。
func (f *FakeACLBackend) Entries() []ACLEntry {
	if f == nil {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]ACLEntry, 0, len(f.entries))
	for _, k := range f.order {
		if e, ok := f.entries[k]; ok {
			out = append(out, e)
		}
	}
	return out
}

// Calls 返回调用记录副本（含失败调用）。
func (f *FakeACLBackend) Calls() []ACLBackendCall {
	if f == nil {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]ACLBackendCall(nil), f.calls...)
}

// ResetCalls 清空调用记录。
func (f *FakeACLBackend) ResetCalls() {
	if f == nil {
		return
	}
	f.mu.Lock()
	f.calls = nil
	f.mu.Unlock()
}

// ACLCommandRunner srt-win adapter 的命令执行抽象（测试可注入 fake；单测不执行真实 exe）。
type ACLCommandRunner interface {
	Run(ctx context.Context, name string, args []string, stdin string, env []string) (stdout string, stderr string, err error)
}

type execACLCommandRunner struct{}

func (execACLCommandRunner) Run(ctx context.Context, name string, args []string, stdin string, env []string) (string, string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	exechide.Command(cmd)
	cmd.Stdin = strings.NewReader(stdin)
	if len(env) > 0 {
		cmd.Env = append(cmd.Environ(), env...)
	}
	var out, errb strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	return out.String(), errb.String(), err
}

// SrtWinACLBackend srt-win acl 的真实 adapter（M2-4；G10 修复版）。
//
// 实测 srt-win 0.0.1 acl 生命周期语义（2026-12-16，见 docs/notes/sandbox-m3-5-g10-fix.md）：
//   - acl grant --persistent 的 write 路径成为 persistent root（独立 capability SID +
//     sandbox group ACE）；acl revoke 不触碰 persistent root，必须 acl forget --json <path>
//     （walk tree，移除 root 及子项上的 capability/group ACE 与持久记录）；
//   - acl grant --persistent 的 read 路径是 per-session holder claim；acl revoke 只支持
//     --holder-pid / --sandbox-user-sid（无 --path；传 --path 会 exit 2），并且按 holder 全量
//     释放所有 session claim。因此单路径撤销 read 时必须整体 revoke 后重授本 adapter 仍追踪的
//     其余 read 路径；
//   - acl forget <path> 按路径无条件移除持久根，不检查其他存活 holder（多 holder 时可能
//     误伤）；适配器按 principal/path 维护引用计数，只在最后一个 claim 释放时 forget；
//   - 会话级（无 --persistent）grant 在沙箱新建子文件上残留继承 ACE，revoke/restore/forget
//     均无法清理；本 adapter 的写授权只用 persistent root + forget。
type SrtWinACLBackend struct {
	Binary        string
	HolderPID     string
	SandboxSID    string
	DenyHolderPID string
	Runner        ACLCommandRunner

	denyMu    sync.Mutex
	denyPaths map[string]*srtWinDenies // holderPID -> tracked deny stamps for per-path revoke rebase

	grantMu sync.Mutex
	grants  map[string]*srtWinGrantState // holderPID -> tracked allow claims
}

type srtWinDenies struct {
	read  map[string]struct{}
	write map[string]struct{}
	// overlay 布局 overlay deny-write-only 目录路径：stamp/revoke 预检跳过递归
	// 硬链接/reparse 扫描（非宿主秘密；大目录会阻塞且可能含合法 junction）。
	overlay map[string]struct{}
}

type srtWinClaim struct {
	path       string
	principals map[string]struct{}
}

type srtWinGrantState struct {
	read      map[string]*srtWinClaim // pathKey -> claim
	write     map[string]*srtWinClaim
	readDirty bool // 上一次 session revoke 成功但剩余 read 重授失败，需要下次重试重授
}

type srtWinPathStatus struct {
	Path   string `json:"path"`
	Status string `json:"status"`
}

// NewSrtWinACLBackend 构造 srt-win adapter（只构造，不执行任何命令）。
func NewSrtWinACLBackend(binary, holderPID, sandboxSID string, runner ACLCommandRunner) *SrtWinACLBackend {
	if runner == nil {
		runner = execACLCommandRunner{}
	}
	return &SrtWinACLBackend{
		Binary:     strings.TrimSpace(binary),
		HolderPID:  strings.TrimSpace(holderPID),
		SandboxSID: strings.TrimSpace(sandboxSID),
		Runner:     runner,
	}
}

func (s *SrtWinACLBackend) validate() error {
	if s == nil || s.Binary == "" || s.HolderPID == "" || s.SandboxSID == "" {
		return &ACLError{Code: ACLCodeInvalidRequest, Detail: "srt-win backend requires binary/holder-pid/sandbox-user-sid"}
	}
	if s.Runner == nil {
		return &ACLError{Code: ACLCodeInvalidRequest, Detail: "srt-win backend requires runner"}
	}
	return nil
}

func (s *SrtWinACLBackend) runStdout(ctx context.Context, op, path string, args []string, stdin string) (string, string, error) {
	if err := s.validate(); err != nil {
		return "", "", err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	stdout, stderr, err := s.Runner.Run(ctx, s.Binary, args, stdin, nil)
	if err != nil {
		detail := strings.TrimSpace(stderr)
		if detail == "" {
			detail = strings.TrimSpace(stdout)
		}
		return stdout, stderr, &ACLError{Code: ACLCodeBackendFailure, Op: op, Path: path, Detail: detail, Err: err}
	}
	return stdout, stderr, nil
}

func (s *SrtWinACLBackend) run(ctx context.Context, args []string, stdin string) error {
	_, _, err := s.runStdout(ctx, "", "", args, stdin)
	return err
}

func allowGrantPayload(kind string, paths []string) string {
	m := map[string][]string{kind: paths}
	b, _ := json.Marshal(m)
	return string(b)
}

func (s *SrtWinACLBackend) grant(ctx context.Context, kind, path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return &ACLError{Code: ACLCodeInvalidRequest, Detail: "path required"}
	}
	op := ACLOpGrantWrite
	if kind == "read" {
		op = ACLOpGrantRead
	}
	return s.grantPaths(ctx, op, kind, []string{path})
}

func (s *SrtWinACLBackend) grantPaths(ctx context.Context, op, kind string, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	if err := s.validate(); err != nil {
		return err
	}
	_, _, err := s.runStdout(ctx, op, paths[0], []string{
		"acl", "grant", "--persistent",
		"--holder-pid", s.HolderPID,
		"--sandbox-user-sid", s.SandboxSID,
	}, allowGrantPayload(kind, paths))
	return err
}

func srtWinPathKey(path string) string {
	p := strings.TrimSpace(path)
	p = strings.TrimPrefix(p, `\\?\`)
	p = strings.ReplaceAll(p, "/", `\`)
	return strings.ToLower(filepath.Clean(p))
}

func srtWinClaimPrincipal(principal, holder string) string {
	if p := strings.TrimSpace(principal); p != "" {
		return p
	}
	return "holder:" + holder
}

func (s *SrtWinACLBackend) grantStateLocked(holder string) *srtWinGrantState {
	if s.grants == nil {
		s.grants = make(map[string]*srtWinGrantState)
	}
	st := s.grants[holder]
	if st == nil {
		st = &srtWinGrantState{
			read:  make(map[string]*srtWinClaim),
			write: make(map[string]*srtWinClaim),
		}
		s.grants[holder] = st
	}
	return st
}

func (s *SrtWinACLBackend) recordGrantLocked(st *srtWinGrantState, kind, principal, path string) {
	key := srtWinPathKey(path)
	target := st.read
	if kind == "write" {
		target = st.write
	}
	cs := target[key]
	if cs == nil {
		cs = &srtWinClaim{
			path:       strings.TrimSpace(path),
			principals: make(map[string]struct{}),
		}
		target[key] = cs
	}
	cs.principals[srtWinClaimPrincipal(principal, s.HolderPID)] = struct{}{}
}

func copySrtWinPrincipals(in map[string]struct{}) map[string]struct{} {
	out := make(map[string]struct{}, len(in))
	for k := range in {
		out[k] = struct{}{}
	}
	return out
}

func parseSrtWinStatuses(stdout string, allowed ...string) ([]srtWinPathStatus, error) {
	raw := strings.TrimSpace(stdout)
	if raw == "" {
		return nil, errors.New("empty json output")
	}
	var entries []srtWinPathStatus
	if err := json.Unmarshal([]byte(raw), &entries); err != nil {
		return nil, err
	}
	ok := make(map[string]struct{}, len(allowed))
	for _, a := range allowed {
		ok[strings.ToLower(a)] = struct{}{}
	}
	for _, e := range entries {
		if _, found := ok[strings.ToLower(strings.TrimSpace(e.Status))]; !found {
			return nil, fmt.Errorf("unexpected acl status %q for %q", e.Status, e.Path)
		}
	}
	return entries, nil
}

func (s *SrtWinACLBackend) forgetPath(ctx context.Context, op, path string) error {
	stdout, _, err := s.runStdout(ctx, op, path, []string{
		"acl", "forget", "--json", path,
	}, "")
	if err != nil {
		return err
	}
	entries, perr := parseSrtWinStatuses(stdout, "removed", "absent")
	if perr != nil {
		return &ACLError{Code: ACLCodeBackendFailure, Op: op, Path: path, Detail: "invalid forget output: " + perr.Error(), Err: perr}
	}
	want := srtWinPathKey(path)
	for _, e := range entries {
		if srtWinPathKey(e.Path) == want {
			return nil
		}
	}
	return &ACLError{Code: ACLCodeBackendFailure, Op: op, Path: path, Detail: "forget output missing target path"}
}

func (s *SrtWinACLBackend) revokeSession(ctx context.Context, op, path string) error {
	stdout, _, err := s.runStdout(ctx, op, path, []string{
		"acl", "revoke",
		"--holder-pid", s.HolderPID,
		"--sandbox-user-sid", s.SandboxSID,
		"--json",
	}, "")
	if err != nil {
		return err
	}
	// stillHeld = 本 holder 的 claim 已释放、其他 holder 仍持有同路径（srt-win 按
	// holder 引用计数，见 docs/notes/sandbox-m2-11-deny-read-probe.md）。对 holder 级
	// revoke 这是成功释放而非失败：任务租约与预热池租约共享 auth/models/settings 读面，
	// 一方清理时另一方仍在持有属常态。此前漏认该状态会让共享读面清理报错，残留读租约
	// 进而卡死后续池认领的 doctor 门（restamp 命中已删除的任务私有根）。
	// gone = 被授权文件已不存在（宿主合法原子刷新 auth token 换 file_id，旧文件消失）：
	// 路径都没了，本 holder 的访问权自然无从谈起，同样是成功释放；漏认会让清理报错、
	// 残留 deny 记录进而卡死下一次物化的 deny-write apply（N22 补验 08:29 实测）。
	if _, perr := parseSrtWinStatuses(stdout, "revoked", "absent", "stillHeld", "gone"); perr != nil {
		return &ACLError{Code: ACLCodeBackendFailure, Op: op, Path: path, Detail: "invalid revoke output: " + perr.Error(), Err: perr}
	}
	return nil
}

func (s *SrtWinACLBackend) restampReadsLocked(ctx context.Context, st *srtWinGrantState, op string) error {
	if len(st.read) == 0 {
		return nil
	}
	keys := make([]string, 0, len(st.read))
	for k := range st.read {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	paths := make([]string, 0, len(keys))
	for _, k := range keys {
		paths = append(paths, st.read[k].path)
	}
	return s.grantPaths(ctx, op, "read", paths)
}

// GrantRead 授予读权限（stdin JSON read）。
func (s *SrtWinACLBackend) GrantRead(principal, path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return &ACLError{Code: ACLCodeInvalidRequest, Op: ACLOpGrantRead, Detail: "path required"}
	}
	if err := s.grant(context.Background(), "read", path); err != nil {
		// 宿主文件被合法刷新（扩展原子重写换 file_id，如 CodeBuddy 刷新 auth token）：
		// srt-win 拒重授。holder 级 revoke 清旧记录后全量重授追踪中的 read，再重试一次。
		if !isFileIDChangedError(err) {
			return err
		}
		if herr := s.refreshStaleReadGrants(context.Background()); herr != nil {
			return err
		}
		if err2 := s.grant(context.Background(), "read", path); err2 != nil {
			return err2
		}
	}
	s.grantMu.Lock()
	st := s.grantStateLocked(s.HolderPID)
	s.recordGrantLocked(st, "read", principal, path)
	s.grantMu.Unlock()
	return nil
}

// isFileIDChangedError 识别 srt-win「file_id changed since prior grant」拒绝：
// 宿主合法原子重写文件（换 NTFS file id），不是沙箱替换攻击——这些读路径
// 对沙箱无写 ACE，沙箱替换不了；拒绝只是记录与现状不一致，需要刷新记录。
func isFileIDChangedError(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "file_id changed")
}

// refreshStaleReadGrants holder 级 revoke 清旧记录后全量重授追踪中的 read。
// 取舍：revoke 同时 drop 本 holder 的会话级写扩租（persistent 写根不受影响）；
// read 全量恢复，写扩租需重新审批——仅在宿主文件刷新撞上 restamp 时触发，极罕见。
func (s *SrtWinACLBackend) refreshStaleReadGrants(ctx context.Context) error {
	if err := s.validate(); err != nil {
		return err
	}
	s.grantMu.Lock()
	defer s.grantMu.Unlock()
	st := s.grants[s.HolderPID]
	if err := s.revokeSession(ctx, ACLOpGrantRead, ""); err != nil {
		return err
	}
	if st == nil {
		return nil
	}
	if err := s.restampReadsLocked(ctx, st, ACLOpGrantRead); err != nil {
		st.readDirty = true
		return err
	}
	st.readDirty = false
	return nil
}

// RevokeRead 撤销读权限。read 为 session claim，srt-win 只能按 holder 整体 revoke；
// 因此撤销单路径后重授其余仍被追踪的 read 路径（失败 fail-closed）。
func (s *SrtWinACLBackend) RevokeRead(principal, path string) error {
	return s.revokeRead(context.Background(), principal, path)
}

// RevokeReadContext 是 RevokeRead 的可限时版本：srt-win acl revoke/regrant 子进程
// 由 ctx 约束（exec.CommandContext），交接回收时不会被一个卡住的外部命令拖死。
// 见 lease_apply.go 的 ContextACLBackend。
func (s *SrtWinACLBackend) RevokeReadContext(ctx context.Context, principal, path string) error {
	return s.revokeRead(ctx, principal, path)
}

func (s *SrtWinACLBackend) revokeRead(ctx context.Context, principal, path string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	path = strings.TrimSpace(path)
	if path == "" {
		return &ACLError{Code: ACLCodeInvalidRequest, Op: ACLOpRevokeRead, Detail: "path required"}
	}
	if err := s.validate(); err != nil {
		return err
	}
	s.grantMu.Lock()
	defer s.grantMu.Unlock()
	st := s.grants[s.HolderPID]
	if st == nil {
		return nil
	}
	key := srtWinPathKey(path)
	p := srtWinClaimPrincipal(principal, s.HolderPID)
	cs := st.read[key]
	removedPath := false
	if cs != nil {
		if _, ok := cs.principals[p]; ok {
			delete(cs.principals, p)
			if len(cs.principals) == 0 {
				delete(st.read, key)
				removedPath = true
			}
		}
	}
	if !removedPath && !st.readDirty {
		return nil
	}
	if err := s.revokeSession(ctx, ACLOpRevokeRead, path); err != nil {
		if removedPath {
			cs.principals[p] = struct{}{}
			st.read[key] = cs
		}
		return err
	}
	if err := s.restampReadsLocked(ctx, st, ACLOpRevokeRead); err != nil {
		st.readDirty = true
		return err
	}
	st.readDirty = false
	return nil
}

// AdoptAllowClaims 实现 AllowClaimAdopter：按持久化租约的 principal/operation/path
// 重建内存 claim 追踪（不执行任何 srt-win 命令）。read 操作的租约登记为 read claim，
// 其余（write/delete/move）登记为 write claim；空路径/空 principal 忽略。
// 幂等（同一 claim 重复登记只置位）；与并发 Grant/Revoke 共用 grantMu。
func (s *SrtWinACLBackend) AdoptAllowClaims(grants []LeaseGrant) {
	if s == nil {
		return
	}
	for _, g := range grants {
		if !isPathResource(g.Resource) {
			continue
		}
		path := strings.TrimSpace(g.Resource.Value)
		principal := strings.TrimSpace(g.Principal)
		if path == "" || principal == "" {
			continue
		}
		kind := "write"
		switch g.Operation {
		case OperationRead, OperationExec:
			kind = "read"
		}
		s.grantMu.Lock()
		st := s.grantStateLocked(s.HolderPID)
		s.recordGrantLocked(st, kind, principal, path)
		s.grantMu.Unlock()
	}
}

// GrantWrite 授予写权限（stdin JSON write，persistent root）。
func (s *SrtWinACLBackend) GrantWrite(principal, path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return &ACLError{Code: ACLCodeInvalidRequest, Op: ACLOpGrantWrite, Detail: "path required"}
	}
	if err := s.grant(context.Background(), "write", path); err != nil {
		return err
	}
	s.grantMu.Lock()
	st := s.grantStateLocked(s.HolderPID)
	s.recordGrantLocked(st, "write", principal, path)
	s.grantMu.Unlock()
	return nil
}

// RevokeWrite 撤销写权限。write 是 persistent root；acl revoke 不触碰它，
// 最后一个 principal claim 释放时调用 acl forget --json <path> 真正移除 ACE/root。
func (s *SrtWinACLBackend) RevokeWrite(principal, path string) error {
	return s.revokeWrite(context.Background(), principal, path)
}

// RevokeWriteContext 是 RevokeWrite 的可限时版本：acl forget --json 会 walk tree，
// 是交接回收里最典型的 srt-win 慢调用；ctx 取消时子进程被 kill，不残留持锁调用。
func (s *SrtWinACLBackend) RevokeWriteContext(ctx context.Context, principal, path string) error {
	return s.revokeWrite(ctx, principal, path)
}

func (s *SrtWinACLBackend) revokeWrite(ctx context.Context, principal, path string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	path = strings.TrimSpace(path)
	if path == "" {
		return &ACLError{Code: ACLCodeInvalidRequest, Op: ACLOpRevokeWrite, Detail: "path required"}
	}
	if err := s.validate(); err != nil {
		return err
	}
	s.grantMu.Lock()
	defer s.grantMu.Unlock()
	st := s.grants[s.HolderPID]
	if st == nil {
		return nil
	}
	key := srtWinPathKey(path)
	cs := st.write[key]
	if cs == nil {
		return nil
	}
	p := srtWinClaimPrincipal(principal, s.HolderPID)
	if _, ok := cs.principals[p]; !ok {
		return nil
	}
	delete(cs.principals, p)
	if len(cs.principals) > 0 {
		return nil
	}
	delete(st.write, key)
	if err := s.forgetPath(ctx, ACLOpRevokeWrite, cs.path); err != nil {
		cs.principals[p] = struct{}{}
		st.write[key] = cs
		return err
	}
	return nil
}

// denyHolderPID 返回 deny stamp 使用的 holder PID（未单独配置时复用 HolderPID）。
// 注意：srt-win acl restore 在 holder 仍有 grant 记录时拒绝；生产接线应为 deny 使用独立长存活 holder。
func (s *SrtWinACLBackend) denyHolderPID() string {
	if strings.TrimSpace(s.DenyHolderPID) != "" {
		return strings.TrimSpace(s.DenyHolderPID)
	}
	return s.HolderPID
}

func denyStampPayload(kind string, paths []string) string {
	m := map[string][]string{kind: paths}
	b, _ := json.Marshal(m)
	return string(b)
}

func (s *SrtWinACLBackend) stampDeny(ctx context.Context, op, kind string, paths []string) error {
	pathList := make([]string, 0, len(paths))
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			return &ACLError{Code: ACLCodeInvalidRequest, Op: op, Detail: "path required"}
		}
		pathList = append(pathList, p)
	}
	if len(pathList) == 0 {
		return nil
	}
	if err := s.validate(); err != nil {
		return err
	}
	// M2-11 硬链接缺口修复：真实 srt-win 对多硬链接文件整批拒绝 acl stamp；
	// 在调用命令前做同样的 fail-closed 检查，避免产生部分 deny 状态/无谓命令调用。
	// 布局 overlay deny-write 目录（非宿主秘密）跳过递归子树预检（见 srtWinDenies.overlay）。
	for _, p := range pathList {
		if s.isOverlayDenyDir(p) {
			continue
		}
		if err := preflightSecretHardLinks(p); err != nil {
			return err
		}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	payload := denyStampPayload(kind, pathList)
	_, stderr, err := s.Runner.Run(ctx, s.Binary, []string{
		"acl", "stamp", "--holder-pid", s.denyHolderPID(), "--sandbox-user-sid", s.SandboxSID,
	}, payload, nil)
	if err != nil {
		detail := strings.TrimSpace(stderr)
		return &ACLError{Code: ACLCodeBackendFailure, Op: op, Path: pathList[0], Detail: detail, Err: err}
	}
	return nil
}

func (s *SrtWinACLBackend) restoreAllDenies(ctx context.Context) error {
	if err := s.validate(); err != nil {
		return err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	_, stderr, err := s.Runner.Run(ctx, s.Binary, []string{
		"acl", "restore", "--holder-pid", s.denyHolderPID(), "--sandbox-user-sid", s.SandboxSID, "--json",
	}, "", nil)
	if err != nil {
		detail := strings.TrimSpace(stderr)
		return &ACLError{Code: ACLCodeBackendFailure, Op: ACLOpRestoreDenies, Detail: detail, Err: err}
	}
	return nil
}

func (s *SrtWinACLBackend) denyTracked(holder string) *srtWinDenies {
	if s.denyPaths == nil {
		s.denyPaths = make(map[string]*srtWinDenies)
	}
	d := s.denyPaths[holder]
	if d == nil {
		d = &srtWinDenies{read: make(map[string]struct{}), write: make(map[string]struct{})}
		s.denyPaths[holder] = d
	}
	return d
}

// GrantDenyRead 显式 deny-read ACE（M2-11 秘密读隔离接线点）：映射 srt-win acl stamp stdin {"denyRead":[path]}。
//
// srt-win 实测语义（2026-12-16 M5-6 真机门）：同一 holder 同一路径的 stamp 只保留一个
// deny ACE，mask 由最近一次 stamp 决定；denyRead 对应 (N)（同时拒绝读与写），随后单独
// denyWrite 会把 (N) 覆盖成仅写拒绝（读重新放行）。因此同一路径已有 read deny 时，
// write deny 不再单独发 denyWrite stamp（(N) 已覆盖写），只记录追踪。
func (s *SrtWinACLBackend) GrantDenyRead(principal, path string) error {
	_ = principal
	path = strings.TrimSpace(path)
	if path == "" {
		return &ACLError{Code: ACLCodeInvalidRequest, Op: ACLOpGrantDenyRead, Detail: "path required"}
	}
	s.denyMu.Lock()
	defer s.denyMu.Unlock()
	if err := s.stampDeny(context.Background(), ACLOpGrantDenyRead, "denyRead", []string{path}); err != nil {
		return err
	}
	s.denyTracked(s.denyHolderPID()).read[path] = struct{}{}
	return nil
}

func (s *SrtWinACLBackend) GrantDenyWrite(principal, path string) error {
	_ = principal
	path = strings.TrimSpace(path)
	if path == "" {
		return &ACLError{Code: ACLCodeInvalidRequest, Op: ACLOpGrantDenyWrite, Detail: "path required"}
	}
	s.denyMu.Lock()
	defer s.denyMu.Unlock()
	if err := preflightSecretHardLinks(path); err != nil {
		return err
	}
	d := s.denyTracked(s.denyHolderPID())
	if _, readHeld := d.read[path]; !readHeld {
		if err := s.stampDeny(context.Background(), ACLOpGrantDenyWrite, "denyWrite", []string{path}); err != nil {
			return err
		}
	}
	d.write[path] = struct{}{}
	return nil
}

// isOverlayDenyDir 报告 path 是否为已登记的布局 overlay deny-write 目录。
// 调用方必须持有 s.denyMu（或未初始化追踪表时可安全返回 false）。
func (s *SrtWinACLBackend) isOverlayDenyDir(path string) bool {
	d := s.denyPaths[s.denyHolderPID()]
	if d == nil || d.overlay == nil {
		return false
	}
	if _, ok := d.overlay[path]; !ok {
		return false
	}
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}

// GrantOverlayDenyWrite 授予布局 overlay deny-write-only 目标（见 OverlayDenyWriteBackend）。
// 目录跳过递归硬链接/reparse 预检（大工作区目录会阻塞、合法 junction 会误伤）；
// 文件型 overlay 目标（如 .git/config）仍走单文件硬链接预检（fail-closed）。
func (s *SrtWinACLBackend) GrantOverlayDenyWrite(principal, path string) error {
	_ = principal
	path = strings.TrimSpace(path)
	if path == "" {
		return &ACLError{Code: ACLCodeInvalidRequest, Op: ACLOpGrantDenyWrite, Detail: "path required"}
	}
	s.denyMu.Lock()
	defer s.denyMu.Unlock()
	if st, err := os.Stat(path); err != nil || !st.IsDir() {
		// 非目录（或 stat 失败）：保持原有 fail-closed 预检语义。
		if err == nil {
			if perr := preflightSecretHardLinks(path); perr != nil {
				return perr
			}
		}
	}
	d := s.denyTracked(s.denyHolderPID())
	if st, err := os.Stat(path); err == nil && st.IsDir() {
		if d.overlay == nil {
			d.overlay = make(map[string]struct{})
		}
		d.overlay[path] = struct{}{}
	}
	if _, readHeld := d.read[path]; !readHeld {
		if err := s.stampDeny(context.Background(), ACLOpGrantDenyWrite, "denyWrite", []string{path}); err != nil {
			return err
		}
	}
	d.write[path] = struct{}{}
	return nil
}

// revokeDenyPath 撤销单个路径的 deny 声明。srt-win acl restore 只能按 holder 整体释放，
// 因此适配器按本地追踪集合做 restore -> 重新 stamp 剩余路径；失败返回错误（调用方 fail-closed）。
func (s *SrtWinACLBackend) revokeDenyPath(kind, op, path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return &ACLError{Code: ACLCodeInvalidRequest, Op: op, Detail: "path required"}
	}
	s.denyMu.Lock()
	defer s.denyMu.Unlock()
	holder := s.denyHolderPID()
	d := s.denyPaths[holder]
	if d == nil {
		return nil
	}
	set := d.read
	if kind == "denyWrite" {
		set = d.write
	}
	if _, ok := set[path]; !ok {
		return nil
	}
	delete(set, path)
	var remainingRead, remainingWrite []string
	for p := range d.read {
		remainingRead = append(remainingRead, p)
	}
	for p := range d.write {
		remainingWrite = append(remainingWrite, p)
	}
	sort.Strings(remainingRead)
	sort.Strings(remainingWrite)
	// 剩余路径重新 stamp 前先预检硬链接安全；失败则不改动 backend/追踪集合（fail-closed）。
	// 布局 overlay 目录跳过递归预检（同 stampDeny）。
	for _, p := range append(append([]string(nil), remainingRead...), remainingWrite...) {
		if s.isOverlayDenyDir(p) {
			continue
		}
		if err := preflightSecretHardLinks(p); err != nil {
			set[path] = struct{}{}
			return err
		}
	}
	if err := s.restoreAllDenies(context.Background()); err != nil {
		set[path] = struct{}{}
		return err
	}
	if len(remainingRead) > 0 {
		if err := s.stampDeny(context.Background(), op, "denyRead", remainingRead); err != nil {
			return err
		}
	}
	// read-deny 的 (N) ACE 已覆盖写拒绝；同一路径不要再发 denyWrite 覆盖它。
	writeOnly := make([]string, 0, len(remainingWrite))
	for _, p := range remainingWrite {
		if _, readHeld := d.read[p]; readHeld {
			continue
		}
		writeOnly = append(writeOnly, p)
	}
	if len(writeOnly) > 0 {
		if err := s.stampDeny(context.Background(), op, "denyWrite", writeOnly); err != nil {
			return err
		}
	}
	if kind == "denyWrite" && d.overlay != nil {
		delete(d.overlay, path)
	}
	return nil
}

func (s *SrtWinACLBackend) RevokeDenyRead(principal, path string) error {
	_ = principal
	return s.revokeDenyPath("denyRead", ACLOpRevokeDeny, path)
}

func (s *SrtWinACLBackend) RevokeDenyWrite(principal, path string) error {
	_ = principal
	return s.revokeDenyPath("denyWrite", ACLOpRevokeDenyWrite, path)
}

// RestoreDenies 释放 holder 的全部 deny ACE（映射 srt-win acl restore --json）。
// srt-win 要求 holder 无 grant 记录；有 grant 时 restore 返回非零 -> 这里 fail-closed。
func (s *SrtWinACLBackend) RestoreDenies(principal string) error {
	_ = principal
	s.denyMu.Lock()
	defer s.denyMu.Unlock()
	if err := s.restoreAllDenies(context.Background()); err != nil {
		return err
	}
	delete(s.denyPaths, s.denyHolderPID())
	return nil
}

// HasReadGrant 报告追踪中的读授权在磁盘 DACL 上是否仍存在沙箱主体读 ACE
// （可发现被外部 `acl revoke --holder-pid` 抹掉但本地追踪表尚未感知的情况）。
func (s *SrtWinACLBackend) HasReadGrant(principal, path string) bool {
	if s == nil || strings.TrimSpace(s.HolderPID) == "" || strings.TrimSpace(s.SandboxSID) == "" {
		return false
	}
	path = strings.TrimSpace(path)
	if path == "" {
		return false
	}
	s.grantMu.Lock()
	tracked := false
	if st := s.grants[s.HolderPID]; st != nil {
		if cs := st.read[srtWinPathKey(path)]; cs != nil {
			_, tracked = cs.principals[srtWinClaimPrincipal(principal, s.HolderPID)]
		}
	}
	s.grantMu.Unlock()
	if !tracked {
		return false
	}
	return pathHasSandboxReadACE(path, s.SandboxSID)
}

// ListPrincipals 列出前缀匹配且当前仍有 allow claim 的 principal（来自 adapter 追踪表）。
func (s *SrtWinACLBackend) ListPrincipals(prefix string) ([]string, error) {
	if err := s.validate(); err != nil {
		return nil, err
	}
	s.grantMu.Lock()
	defer s.grantMu.Unlock()
	out := make([]string, 0)
	st := s.grants[s.HolderPID]
	if st == nil {
		return out, nil
	}
	seen := make(map[string]struct{})
	for _, m := range []map[string]*srtWinClaim{st.read, st.write} {
		for _, cs := range m {
			for p := range cs.principals {
				if strings.HasPrefix(p, prefix) {
					seen[p] = struct{}{}
				}
			}
		}
	}
	for p := range seen {
		out = append(out, p)
	}
	sort.Strings(out)
	return out, nil
}

// RevokePrincipal 回收 principal 的全部 allow claim：read 走 session revoke + 重授其余 read，
// write 在最后一个 principal 释放时 forget persistent root；失败保留对应 claim 供重试（fail-closed）。
func (s *SrtWinACLBackend) RevokePrincipal(principal string) error {
	return s.revokePrincipal(context.Background(), principal)
}

// RevokePrincipalContext 是 RevokePrincipal 的可限时版本（见 ContextACLBackend）。
func (s *SrtWinACLBackend) RevokePrincipalContext(ctx context.Context, principal string) error {
	return s.revokePrincipal(ctx, principal)
}

func (s *SrtWinACLBackend) revokePrincipal(ctx context.Context, principal string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := s.validate(); err != nil {
		return err
	}
	s.grantMu.Lock()
	defer s.grantMu.Unlock()
	st := s.grants[s.HolderPID]
	if st == nil {
		return nil
	}
	p := srtWinClaimPrincipal(principal, s.HolderPID)
	var firstErr error
	oldRead := make(map[string]*srtWinClaim)
	readTouched := false
	for key, cs := range st.read {
		if _, ok := cs.principals[p]; !ok {
			continue
		}
		oldRead[key] = &srtWinClaim{path: cs.path, principals: copySrtWinPrincipals(cs.principals)}
		delete(cs.principals, p)
		readTouched = true
		if len(cs.principals) == 0 {
			delete(st.read, key)
		}
	}
	if readTouched || st.readDirty {
		if err := s.revokeSession(ctx, ACLOpRevokeAll, ""); err != nil {
			for key, cs := range oldRead {
				st.read[key] = cs
			}
			return err
		}
		if err := s.restampReadsLocked(ctx, st, ACLOpRevokeAll); err != nil {
			st.readDirty = true
			firstErr = err
		} else {
			st.readDirty = false
		}
	}
	keys := make([]string, 0, len(st.write))
	for key := range st.write {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		cs := st.write[key]
		if _, ok := cs.principals[p]; !ok {
			continue
		}
		delete(cs.principals, p)
		if len(cs.principals) > 0 {
			continue
		}
		delete(st.write, key)
		if err := s.forgetPath(ctx, ACLOpRevokeAll, cs.path); err != nil {
			cs.principals[p] = struct{}{}
			st.write[key] = cs
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

var _ ACLBackend = (*FakeACLBackend)(nil)
var _ ACLBackend = (*SrtWinACLBackend)(nil)
