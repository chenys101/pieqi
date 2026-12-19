package contract

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

// FileIdentity 卷 ID / 文件 ID（与 internal/sandbox.FileIdentity 对齐；Valid=false 表示不可取）。
type FileIdentity struct {
	VolumeSerial uint64 `json:"volume_serial,omitempty"`
	FileID       uint64 `json:"file_id,omitempty"`
	Valid        bool   `json:"valid,omitempty"`
}

// ResolveRequest Resolve 规范化请求（真实路径解析在 sandboxd 侧用 OS API + 同句柄完成）。
type ResolveRequest struct {
	RequestID              string   `json:"request_id"`
	RequestedPath          string   `json:"requested_path"`
	BaseDir                string   `json:"base_dir,omitempty"`
	AuthorizedReparsePaths []string `json:"authorized_reparse_paths,omitempty"`
}

// ResolveResult Resolve 结果（保留请求路径/规范化真实目标/身份/是否 reparse）。
type ResolveResult struct {
	RequestID        string       `json:"request_id"`
	OK               bool         `json:"ok"`
	RequestedPath    string       `json:"requested_path,omitempty"`
	CanonicalPath    string       `json:"canonical_path,omitempty"`
	Exists           bool         `json:"exists,omitempty"`
	IsReparse        bool         `json:"is_reparse,omitempty"`
	ReparseAncestors []string     `json:"reparse_ancestors,omitempty"`
	Identity         FileIdentity `json:"identity,omitempty"`
	Error            *WireError   `json:"error,omitempty"`
}

// ValidateWriteRequest 一次写/删除/重命名校验请求（必须携带只读 LeasePlan + LeaseID + Operation + 路径）。
//
// 同句柄语义：ValidateWrite 只返回校验后的 canonical 路径/身份；实际写入必须由打开并校验
// 同一 OS 句柄的进程执行（sandboxd 或受其约束的 helper），不得按路径二次打开后写入。
type ValidateWriteRequest struct {
	RequestID       string    `json:"request_id"`
	Plan            LeasePlan `json:"plan"`
	LeaseID         string    `json:"lease_id"`
	Operation       Operation `json:"operation"`
	RequestedPath   string    `json:"requested_path"`
	DestinationPath string    `json:"destination_path,omitempty"`
	TaskID          string    `json:"task_id,omitempty"`
	Attempt         int       `json:"attempt,omitempty"`
	Principal       string    `json:"principal,omitempty"`
}

// ValidateWriteResult 校验结果；失败时 Rejection 必填（结构化拒绝，fail-closed）。
type ValidateWriteResult struct {
	RequestID       string        `json:"request_id"`
	OK              bool          `json:"ok"`
	LeaseID         string        `json:"lease_id,omitempty"`
	Operation       Operation     `json:"operation,omitempty"`
	RequestedPath   string        `json:"requested_path,omitempty"`
	CanonicalPath   string        `json:"canonical_path,omitempty"`
	Identity        *FileIdentity `json:"identity,omitempty"`
	IsReparse       bool          `json:"is_reparse,omitempty"`
	AppliedRevision uint64        `json:"applied_revision,omitempty"`
	Rejection       *WireError    `json:"rejection,omitempty"`
}

// ServerView 服务端强制约束（不随 wire 请求下发，防止客户端弱化策略）：
// 已应用 revision、服务端 Forbidden 路径集、租约状态/过期时间、时钟。
type ServerView struct {
	AppliedRevision uint64               `json:"applied_revision"`
	ForbiddenPaths  []string             `json:"forbidden_paths,omitempty"`
	LeaseStates     map[string]string    `json:"lease_states,omitempty"`
	LeaseExpiresAt  map[string]time.Time `json:"lease_expires_at,omitempty"`
	Now             time.Time            `json:"now,omitempty"`
}

func rejectWrite(req ValidateWriteRequest, code, detail string) ValidateWriteResult {
	return ValidateWriteResult{
		RequestID:     req.RequestID,
		OK:            false,
		LeaseID:       req.LeaseID,
		Operation:     req.Operation,
		RequestedPath: req.RequestedPath,
		Rejection:     NewError(code, detail),
	}
}

var shortNameRe = regexp.MustCompile(`(?i)~[0-9]+`)

func isReservedDeviceName(comp string) bool {
	base := comp
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = base[:i]
	}
	base = strings.ToUpper(strings.TrimRight(base, " "))
	switch base {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return true
	default:
		return false
	}
}

// CanonicalizeLexical 契约级路径词法规范化（拒绝 ..、8.3、UNC/设备路径、冒号/ADS、保留设备名）。
//
// 注意：这只是线协议边界语义验证；真实 junction/reparse/硬链接/最近存在祖先解析与
// 句柄身份一致性必须由 sandboxd 用 OS API 完成（见 Resolve 语义）。
func CanonicalizeLexical(raw string) (string, *WireError) {
	p := strings.TrimSpace(raw)
	if p == "" || strings.ContainsRune(p, 0) {
		return "", NewError(CodeInvalidPath, "path is empty or contains NUL")
	}
	lower := strings.ToLower(p)
	bs := string([]byte{92})
	if strings.HasPrefix(lower, bs+bs+"?"+bs) || strings.HasPrefix(lower, bs+bs+"."+bs) ||
		strings.HasPrefix(lower, "//?/") || strings.HasPrefix(lower, "//./") {
		return "", NewError(CodeUNCDevicePath, "extended/device path prefix is not allowed")
	}
	p = strings.ReplaceAll(p, bs, "/")
	if strings.HasPrefix(p, "//") {
		return "", NewError(CodeUNCDevicePath, "UNC path is not allowed")
	}
	var prefix, rest string
	if len(p) >= 2 && isASCIIAlpha(p[0]) && p[1] == ':' {
		prefix = strings.ToUpper(string(p[0])) + ":"
		rest = p[2:]
		if !strings.HasPrefix(rest, "/") {
			return "", NewError(CodeInvalidPath, "drive-relative path is not allowed")
		}
	} else if strings.HasPrefix(p, "/") {
		rest = p
	} else {
		return "", NewError(CodeInvalidPath, "path must be absolute")
	}
	var comps []string
	for _, part := range strings.Split(rest, "/") {
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			return "", NewError(CodePathTraversal, "path contains '..' segment")
		}
		if strings.Contains(part, ":") {
			return "", NewError(CodeColonADS, "colon/ADS segment is not allowed")
		}
		if shortNameRe.MatchString(part) {
			return "", NewError(CodeShortName83, "8.3 short name segment is not allowed")
		}
		if isReservedDeviceName(part) {
			return "", NewError(CodeReservedDeviceName, "Windows reserved device name is not allowed")
		}
		comps = append(comps, part)
	}
	if prefix == "" {
		return "/" + strings.Join(comps, "/"), nil
	}
	if len(comps) == 0 {
		return prefix + "/", nil
	}
	return prefix + "/" + strings.Join(comps, "/"), nil
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func pathKey(p string) string {
	s := strings.ToLower(strings.TrimSpace(p))
	for len(s) > 1 && strings.HasSuffix(s, "/") {
		if len(s) == 3 && s[1] == ':' {
			break
		}
		s = strings.TrimSuffix(s, "/")
	}
	return s
}

// PathWithin 报告 child 是否位于 root 子树内（Windows 大小写不敏感；基于规范化路径）。
func PathWithin(child, root string) bool {
	c, r := pathKey(child), pathKey(root)
	if c == "" || r == "" {
		return false
	}
	if c == r {
		return true
	}
	prefix := r
	if !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	return strings.HasPrefix(c, prefix)
}

func pathsIntersect(a, b string) bool {
	return PathWithin(a, b) || PathWithin(b, a)
}

func pathHasComponent(p, comp string) bool {
	for _, seg := range strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == rune(92) }) {
		if strings.EqualFold(seg, comp) {
			return true
		}
	}
	return false
}

func writeOpAllowed(op Operation) bool {
	switch op {
	case OperationWrite, OperationDelete, OperationMove:
		return true
	default:
		return false
	}
}

func checkForbidden(canonical string, view ServerView) *WireError {
	for _, fp := range view.ForbiddenPaths {
		fc, ferr := CanonicalizeLexical(fp)
		if ferr != nil {
			continue
		}
		if pathsIntersect(canonical, fc) {
			return NewError(CodeForbiddenPath, fmt.Sprintf("target %q intersects server Forbidden path %q", canonical, fc))
		}
	}
	if pathHasComponent(canonical, ".git") {
		return NewError(CodeForbiddenGitPointer, "write to .git pointer/metadata is denied")
	}
	return nil
}

// EvaluateValidateWrite 纯契约校验（不执行 I/O）：revision → 字段/路径 → 租约/身份/过期 → 包含关系 → 禁止路径。
//
// 真实 sandboxd 实现还必须在此基础上完成同句柄校验（不跟随 reparse，取最终路径/卷 ID/文件 ID）
// 并保证写入使用同一句柄；本函数是线协议语义的可测试参考。
func EvaluateValidateWrite(req ValidateWriteRequest, view ServerView) ValidateWriteResult {
	if req.Plan.Revision == 0 {
		return rejectWrite(req, CodeInvalidRequest, "LeasePlan.revision must be > 0")
	}
	if req.Plan.Revision != view.AppliedRevision {
		return rejectWrite(req, CodeStaleRevision,
			fmt.Sprintf("plan revision %d != sandboxd applied revision %d", req.Plan.Revision, view.AppliedRevision))
	}
	if strings.TrimSpace(req.LeaseID) == "" {
		return rejectWrite(req, CodeLeaseNotFound, "lease_id is required")
	}
	if !writeOpAllowed(req.Operation) {
		return rejectWrite(req, CodeOperationNotAllowed,
			fmt.Sprintf("operation %q is not a validate_write mutation operation", req.Operation))
	}
	canon, werr := CanonicalizeLexical(req.RequestedPath)
	if werr != nil {
		return rejectWrite(req, werr.Code, werr.Message)
	}
	var dst string
	if req.Operation == OperationMove {
		if strings.TrimSpace(req.DestinationPath) == "" {
			return rejectWrite(req, CodeInvalidRequest, "destination_path is required for move/rename")
		}
		dst, werr = CanonicalizeLexical(req.DestinationPath)
		if werr != nil {
			return rejectWrite(req, werr.Code, werr.Message)
		}
	} else if strings.TrimSpace(req.DestinationPath) != "" {
		return rejectWrite(req, CodeInvalidRequest, "destination_path is only valid for move/rename")
	}
	var grant *LeaseGrant
	for i := range req.Plan.Grants {
		if req.Plan.Grants[i].LeaseID == req.LeaseID {
			g := req.Plan.Grants[i]
			grant = &g
			break
		}
	}
	if grant == nil {
		return rejectWrite(req, CodeLeaseNotFound, fmt.Sprintf("lease %q not in LeasePlan", req.LeaseID))
	}
	if !grant.Resource.isPathResource() {
		return rejectWrite(req, CodeOperationNotAllowed,
			fmt.Sprintf("lease %q resource %q is not a path resource", req.LeaseID, grant.Resource.Kind))
	}
	if grant.Operation != req.Operation {
		return rejectWrite(req, CodeOperationNotAllowed,
			fmt.Sprintf("lease %q operation %q does not allow %q", req.LeaseID, grant.Operation, req.Operation))
	}
	if t := strings.TrimSpace(req.TaskID); t != "" && grant.TaskID != t {
		return rejectWrite(req, CodeOutOfLease, fmt.Sprintf("lease %q task_id %q != %q", req.LeaseID, grant.TaskID, t))
	}
	if req.Attempt > 0 && normalizedAttempt(grant.Attempt) != req.Attempt {
		return rejectWrite(req, CodeOutOfLease, fmt.Sprintf("lease %q attempt %d != %d", req.LeaseID, normalizedAttempt(grant.Attempt), req.Attempt))
	}
	if p := strings.TrimSpace(req.Principal); p != "" && grant.Principal != p {
		return rejectWrite(req, CodeOutOfLease, fmt.Sprintf("lease %q principal mismatch", req.LeaseID))
	}
	if state, ok := view.LeaseStates[req.LeaseID]; ok && state != "" && state != "active" {
		return rejectWrite(req, CodeOutOfLease, fmt.Sprintf("lease %q state is %q", req.LeaseID, state))
	}
	if exp, ok := view.LeaseExpiresAt[req.LeaseID]; ok && !exp.IsZero() {
		now := view.Now
		if now.IsZero() {
			now = time.Now()
		}
		if !now.Before(exp) {
			return rejectWrite(req, CodeOutOfLease, fmt.Sprintf("lease %q expired at %s", req.LeaseID, exp.Format(time.RFC3339Nano)))
		}
	}
	leaseRoot, werr := CanonicalizeLexical(grant.Resource.Value)
	if werr != nil {
		return rejectWrite(req, CodeInvalidRequest, "invalid lease resource path: "+werr.Message)
	}
	if !PathWithin(canon, leaseRoot) {
		return rejectWrite(req, CodeOutOfLease,
			fmt.Sprintf("target %q is outside lease %q root %q", canon, req.LeaseID, leaseRoot))
	}
	if dst != "" && !PathWithin(dst, leaseRoot) {
		return rejectWrite(req, CodeOutOfLease,
			fmt.Sprintf("destination %q is outside lease %q root %q", dst, req.LeaseID, leaseRoot))
	}
	if ferr := checkForbidden(canon, view); ferr != nil {
		return rejectWrite(req, ferr.Code, ferr.Message)
	}
	if dst != "" {
		if ferr := checkForbidden(dst, view); ferr != nil {
			return rejectWrite(req, ferr.Code, ferr.Message)
		}
	}
	return ValidateWriteResult{
		RequestID:       req.RequestID,
		OK:              true,
		LeaseID:         req.LeaseID,
		Operation:       req.Operation,
		RequestedPath:   req.RequestedPath,
		CanonicalPath:   canon,
		IsReparse:       false,
		AppliedRevision: view.AppliedRevision,
	}
}

func normalizedAttempt(a int) int {
	if a <= 0 {
		return 1
	}
	return a
}
