package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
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

// SrtWinACLBackend srt-win acl 的真实 adapter 骨架（M2-4）。
//
// 注意：本批不启用、不在单测中调用；真实机器级命令（acl grant/revoke/profile 等）
// 由 M2-8/M5 sandboxd 在显式启用门后接线。命令形状按 windows-sandbox-spike.md
// S3 配方：stdin JSON {"read":[...],"write":[...]} + --persistent --holder-pid
// --sandbox-user-sid；revoke/reap 子命令为 adapter 预留，接入前需按实际 srt-win
// CLI 复核（不得在测试或默认路径执行真实 exe）。
type SrtWinACLBackend struct {
	Binary        string
	HolderPID     string
	SandboxSID    string
	DenyHolderPID string
	Runner        ACLCommandRunner

	denyMu    sync.Mutex
	denyPaths map[string]*srtWinDenies // holderPID -> tracked deny stamps for per-path revoke rebase
}

type srtWinDenies struct {
	read  map[string]struct{}
	write map[string]struct{}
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

func (s *SrtWinACLBackend) run(ctx context.Context, args []string, stdin string) error {
	if err := s.validate(); err != nil {
		return err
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
		return &ACLError{Code: ACLCodeBackendFailure, Detail: detail, Err: err}
	}
	return nil
}

func (s *SrtWinACLBackend) grant(ctx context.Context, kind, path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return &ACLError{Code: ACLCodeInvalidRequest, Detail: "path required"}
	}
	payload := fmt.Sprintf("{%q:[%q]}", kind, path)
	return s.run(ctx, []string{
		"acl", "grant", "--persistent",
		"--holder-pid", s.HolderPID,
		"--sandbox-user-sid", s.SandboxSID,
	}, payload)
}

// GrantRead 授予读权限（stdin JSON read）。
func (s *SrtWinACLBackend) GrantRead(principal, path string) error {
	// principal 在真实 srt-win 路径中由 sandbox-user-sid 承载；参数保留用于审计/接口一致。
	_ = principal
	return s.grant(context.Background(), "read", path)
}

// RevokeRead 撤销读权限（adapter 预留；真实 CLI 形态待 M5 sandboxd 复核）。
func (s *SrtWinACLBackend) RevokeRead(principal, path string) error {
	_ = principal
	return s.run(context.Background(), []string{
		"acl", "revoke", "--holder-pid", s.HolderPID, "--sandbox-user-sid", s.SandboxSID, "--path", strings.TrimSpace(path),
	}, "")
}

// GrantWrite 授予写权限（stdin JSON write）。
func (s *SrtWinACLBackend) GrantWrite(principal, path string) error {
	_ = principal
	return s.grant(context.Background(), "write", path)
}

// RevokeWrite 撤销写权限（adapter 预留）。
func (s *SrtWinACLBackend) RevokeWrite(principal, path string) error {
	_ = principal
	return s.run(context.Background(), []string{
		"acl", "revoke", "--holder-pid", s.HolderPID, "--sandbox-user-sid", s.SandboxSID, "--path", strings.TrimSpace(path),
	}, "")
}

// denyHolderPID 返回 deny stamp 使用的 holder PID（未单独配置时复用 HolderPID）。
// 注意：srt-win `acl restore` 在 holder 仍有 grant 记录时拒绝；生产接线应为 deny 使用独立长存活 holder。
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

// GrantDenyRead 显式 deny-read ACE（M2-11 秘密读隔离接线点）：映射 srt-win `acl stamp` stdin {"denyRead":[path]}。
func (s *SrtWinACLBackend) GrantDenyRead(principal, path string) error {
	_ = principal
	path = strings.TrimSpace(path)
	if path == "" {
		return &ACLError{Code: ACLCodeInvalidRequest, Op: ACLOpGrantDenyRead, Detail: "path required"}
	}
	if err := s.stampDeny(context.Background(), ACLOpGrantDenyRead, "denyRead", []string{path}); err != nil {
		return err
	}
	s.denyMu.Lock()
	s.denyTracked(s.denyHolderPID()).read[path] = struct{}{}
	s.denyMu.Unlock()
	return nil
}

func (s *SrtWinACLBackend) GrantDenyWrite(principal, path string) error {
	_ = principal
	path = strings.TrimSpace(path)
	if path == "" {
		return &ACLError{Code: ACLCodeInvalidRequest, Op: ACLOpGrantDenyWrite, Detail: "path required"}
	}
	if err := s.stampDeny(context.Background(), ACLOpGrantDenyWrite, "denyWrite", []string{path}); err != nil {
		return err
	}
	s.denyMu.Lock()
	s.denyTracked(s.denyHolderPID()).write[path] = struct{}{}
	s.denyMu.Unlock()
	return nil
}

// revokeDenyPath 撤销单个路径的 deny 声明。srt-win `acl restore` 只能按 holder 整体释放，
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
	if err := s.restoreAllDenies(context.Background()); err != nil {
		set[path] = struct{}{}
		return err
	}
	var remainingRead, remainingWrite []string
	for p := range d.read {
		remainingRead = append(remainingRead, p)
	}
	for p := range d.write {
		remainingWrite = append(remainingWrite, p)
	}
	sort.Strings(remainingRead)
	sort.Strings(remainingWrite)
	if len(remainingRead) > 0 {
		if err := s.stampDeny(context.Background(), op, "denyRead", remainingRead); err != nil {
			return err
		}
	}
	if len(remainingWrite) > 0 {
		if err := s.stampDeny(context.Background(), op, "denyWrite", remainingWrite); err != nil {
			return err
		}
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

// RestoreDenies 释放 holder 的全部 deny ACE（映射 srt-win `acl restore --json`）。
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

// ListPrincipals 列出前缀匹配主体（adapter 预留；当前 srt-win CLI 无稳定枚举，返回 unsupported）。
func (s *SrtWinACLBackend) ListPrincipals(prefix string) ([]string, error) {
	if err := s.validate(); err != nil {
		return nil, err
	}
	return nil, &ACLError{Code: ACLCodeUnsupported, Op: ACLOpList, Principal: prefix, Detail: "srt-win acl enumeration not wired in M2-4"}
}

// RevokePrincipal 按 principal 回收 ACL/SID（adapter 预留；真实回收走 M5-3 ACL-SID reaper）。
func (s *SrtWinACLBackend) RevokePrincipal(principal string) error {
	if err := s.validate(); err != nil {
		return err
	}
	return &ACLError{Code: ACLCodeUnsupported, Op: ACLOpRevokeAll, Principal: principal, Detail: "srt-win principal reaper not wired in M2-4"}
}

var _ ACLBackend = (*FakeACLBackend)(nil)
var _ ACLBackend = (*SrtWinACLBackend)(nil)
