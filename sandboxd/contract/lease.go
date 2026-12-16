package contract

import (
	"fmt"
	"strings"
)

// VersionRange 契约版本区间 {min,max}（闭区间）。
type VersionRange struct {
	Min int `json:"min"`
	Max int `json:"max"`
}

func (v VersionRange) valid() bool {
	return v.Min >= 1 && v.Max >= v.Min
}

// FeatureFlag 能力位（协商用；按 v5 冻结清单细分 event_sources / git_layout / loopback_mode）。
type FeatureFlag string

const (
	FeatureGitLayoutC               FeatureFlag = "git_layout:C"
	FeatureGitLayoutD               FeatureFlag = "git_layout:D"
	FeatureDenyRead                 FeatureFlag = "deny_read"
	FeaturePerAttemptPrincipal      FeatureFlag = "per_attempt_principal"
	FeatureExecStreaming            FeatureFlag = "exec_streaming"
	FeatureLoopbackNamedPipe        FeatureFlag = "loopback_mode:named_pipe"
	FeatureEventSourcesPolicy       FeatureFlag = "event_sources:policy"
	FeatureEventSourcesToolBest     FeatureFlag = "event_sources:tool_best_effort"
	FeatureEventSourcesWindowsAudit FeatureFlag = "event_sources:windows_audit"
	FeatureEventSourcesNetworkProxy FeatureFlag = "event_sources:network_proxy"
)

var knownFeatureFlags = map[FeatureFlag]struct{}{
	FeatureGitLayoutC:               {},
	FeatureGitLayoutD:               {},
	FeatureDenyRead:                 {},
	FeaturePerAttemptPrincipal:      {},
	FeatureExecStreaming:            {},
	FeatureLoopbackNamedPipe:        {},
	FeatureEventSourcesPolicy:       {},
	FeatureEventSourcesToolBest:     {},
	FeatureEventSourcesWindowsAudit: {},
	FeatureEventSourcesNetworkProxy: {},
}

// IsKnownFeatureFlag 报告能力位是否在冻结集合内（未知能力协商必须拒绝）。
func IsKnownFeatureFlag(f FeatureFlag) bool {
	_, ok := knownFeatureFlags[f]
	return ok
}

// ServerProfile sandboxd 自报的版本/能力（能力声明在 M5-1 必须由 SelfTest/doctor 实测背书）。
type ServerProfile struct {
	Versions VersionRange  `json:"versions"`
	Features []FeatureFlag `json:"features"`
	Backend  string        `json:"backend,omitempty"`
}

// HelloRequest 会话建立握手请求。
type HelloRequest struct {
	RequestID        string        `json:"request_id"`
	Versions         VersionRange  `json:"versions"`
	RequiredFeatures []FeatureFlag `json:"required_features,omitempty"`
	OptionalFeatures []FeatureFlag `json:"optional_features,omitempty"`
	ClientVersion    string        `json:"client_version,omitempty"`
	PolicyVersion    string        `json:"policy_version,omitempty"`
}

// HelloResponse 会话建立握手响应（不兼容一律 fail-closed，返回可行动错误）。
type HelloResponse struct {
	RequestID         string        `json:"request_id"`
	OK                bool          `json:"ok"`
	NegotiatedVersion int           `json:"negotiated_version,omitempty"`
	Features          []FeatureFlag `json:"features,omitempty"`
	Backend           string        `json:"backend,omitempty"`
	Error             *WireError    `json:"error,omitempty"`
}

// NegotiateHello 执行 {min,max} 区间求交 + feature flags 协商。
func NegotiateHello(req HelloRequest, srv ServerProfile) HelloResponse {
	resp := HelloResponse{RequestID: req.RequestID, Backend: srv.Backend}
	fail := func(code, msg string) HelloResponse {
		resp.OK = false
		resp.Error = NewError(code, msg)
		return resp
	}
	if !req.Versions.valid() {
		return fail(CodeInvalidRequest, fmt.Sprintf("invalid client version range %d..%d", req.Versions.Min, req.Versions.Max))
	}
	if !srv.Versions.valid() {
		return fail(CodeInvalidRequest, fmt.Sprintf("invalid server version range %d..%d", srv.Versions.Min, srv.Versions.Max))
	}
	for _, f := range req.RequiredFeatures {
		if !IsKnownFeatureFlag(f) {
			return fail(CodeUnsupportedFeature, fmt.Sprintf("unknown required feature %q", f))
		}
	}
	supported := make(map[FeatureFlag]struct{}, len(srv.Features))
	for _, f := range srv.Features {
		supported[f] = struct{}{}
	}
	for _, f := range req.RequiredFeatures {
		if _, ok := supported[f]; !ok {
			return fail(CodeUnsupportedFeature, fmt.Sprintf("required feature %q is not supported by sandboxd", f))
		}
	}
	lo := req.Versions.Min
	if srv.Versions.Min > lo {
		lo = srv.Versions.Min
	}
	hi := req.Versions.Max
	if srv.Versions.Max < hi {
		hi = srv.Versions.Max
	}
	if lo > hi {
		return fail(CodeVersionIncompatible, fmt.Sprintf("no common contract version: client %d..%d, server %d..%d",
			req.Versions.Min, req.Versions.Max, srv.Versions.Min, srv.Versions.Max))
	}
	// 取共同区间的最高版本；M5-1 若引入破坏性变更需 bump 主版本。
	resp.NegotiatedVersion = hi
	seen := make(map[FeatureFlag]struct{})
	add := func(f FeatureFlag) {
		if _, ok := seen[f]; ok {
			return
		}
		seen[f] = struct{}{}
		resp.Features = append(resp.Features, f)
	}
	for _, f := range req.RequiredFeatures {
		add(f)
	}
	for _, f := range req.OptionalFeatures {
		// 未知 optional 能力按前向兼容忽略；已知且服务端支持则接受。
		if !IsKnownFeatureFlag(f) {
			continue
		}
		if _, ok := supported[f]; ok {
			add(f)
		}
	}
	resp.OK = true
	return resp
}

// Operation 租约操作类型（与 internal/sandbox.Operation 字符串一致）。
type Operation string

const (
	OperationRead    Operation = "read"
	OperationWrite   Operation = "write"
	OperationDelete  Operation = "delete"
	OperationMove    Operation = "move"
	OperationExec    Operation = "exec"
	OperationNetwork Operation = "network"
	OperationConnect Operation = "connect"
)

func validPlanOperation(op Operation) bool {
	switch op {
	case OperationRead, OperationWrite, OperationDelete, OperationMove,
		OperationExec, OperationNetwork, OperationConnect:
		return true
	default:
		return false
	}
}

// Resource 租约资源（kind=path/resource 值；与现有 LeaseGrant.Resource 一致）。
type Resource struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

func (r Resource) isPathResource() bool {
	switch strings.ToLower(strings.TrimSpace(r.Kind)) {
	case "path", "file", "dir", "directory":
		return true
	default:
		return false
	}
}

// LeaseGrant 一条租约授权（绑定 LogicalTaskID/TaskID/Attempt/Principal/Resource/Operation/TTL/MaxUses/PolicyVersion）。
//
// 注意：现有 internal/sandbox.LeaseGrant 的 TTL 是 Go time.Duration（JSON 整数纳秒），
// 本 spike 冻结 wire 单位用 ttl_seconds。M5-1 迁移必须统一编码并在文档记录（见契约文档冲突节）。
type LeaseGrant struct {
	LeaseID       string    `json:"lease_id"`
	LogicalTaskID string    `json:"logical_task_id,omitempty"`
	TaskID        string    `json:"task_id"`
	Attempt       int       `json:"attempt"`
	Principal     string    `json:"principal"`
	Resource      Resource  `json:"resource"`
	Operation     Operation `json:"operation"`
	TTLSeconds    int64     `json:"ttl_seconds"`
	MaxUses       int       `json:"max_uses"`
	PolicyVersion string    `json:"policy_version"`
}

// LeasePlan pieqi 持有的带 revision 的租约计划（单一真相；sandboxd 物化并回报 applied revision）。
type LeasePlan struct {
	Revision uint64       `json:"revision"`
	Grants   []LeaseGrant `json:"grants,omitempty"`
}

// ValidateLeasePlan 校验计划结构（不做策略交集/只做契约字段校验）。
func ValidateLeasePlan(plan LeasePlan) *WireError {
	if plan.Revision == 0 {
		return NewError(CodeInvalidRequest, "LeasePlan.revision must be > 0")
	}
	seen := make(map[string]struct{}, len(plan.Grants))
	for i := range plan.Grants {
		g := plan.Grants[i]
		id := strings.TrimSpace(g.LeaseID)
		if id == "" {
			return NewError(CodeInvalidRequest, fmt.Sprintf("grant[%d].lease_id is required", i))
		}
		if _, dup := seen[id]; dup {
			return NewError(CodeInvalidRequest, fmt.Sprintf("duplicate lease_id %q in LeasePlan", id))
		}
		seen[id] = struct{}{}
		if strings.TrimSpace(g.TaskID) == "" || strings.TrimSpace(g.Principal) == "" || strings.TrimSpace(g.Resource.Value) == "" {
			return NewError(CodeInvalidRequest, fmt.Sprintf("grant %q requires task_id/principal/resource.value", id))
		}
		if !validPlanOperation(g.Operation) {
			return NewError(CodeInvalidRequest, fmt.Sprintf("grant %q has unsupported operation %q", id, g.Operation))
		}
		if g.TTLSeconds < 0 || g.MaxUses < 0 {
			return NewError(CodeInvalidRequest, fmt.Sprintf("grant %q ttl_seconds/max_uses must be >= 0", id))
		}
	}
	return nil
}

// ApplyLeasePlanRequest LeasePlan 物化请求（LeasePlan revision 握手；无 Snapshot）。
type ApplyLeasePlanRequest struct {
	RequestID               string    `json:"request_id"`
	Plan                    LeasePlan `json:"plan"`
	ExpectedAppliedRevision uint64    `json:"expected_applied_revision,omitempty"`
}

// ApplyLeasePlanResponse 物化结果：返回 sandboxd 实际生效的 applied revision。
type ApplyLeasePlanResponse struct {
	RequestID       string     `json:"request_id"`
	OK              bool       `json:"ok"`
	AppliedRevision uint64     `json:"applied_revision,omitempty"`
	Error           *WireError `json:"error,omitempty"`
}

// ApplyLeasePlan 纯状态迁移：校验 revision 握手并返回新的 applied revision。
//
// 规则（fail-closed）：
//   - plan.Revision == 0 或计划结构非法 → invalid_request；
//   - ExpectedAppliedRevision != 0 且 != currentApplied → stale_revision（调用方先对账）；
//   - plan.Revision < currentApplied → stale_revision（绝不回退单一真相）；
//   - plan.Revision == currentApplied → 幂等成功返回 currentApplied；
//   - plan.Revision > currentApplied → 成功返回 plan.Revision。
func ApplyLeasePlan(currentApplied uint64, req ApplyLeasePlanRequest) (uint64, *WireError) {
	if err := ValidateLeasePlan(req.Plan); err != nil {
		return currentApplied, err
	}
	if req.ExpectedAppliedRevision != 0 && req.ExpectedAppliedRevision != currentApplied {
		return currentApplied, &WireError{
			Code:    CodeStaleRevision,
			Message: fmt.Sprintf("expected applied revision %d != current %d", req.ExpectedAppliedRevision, currentApplied),
		}
	}
	if req.Plan.Revision < currentApplied {
		return currentApplied, &WireError{
			Code:    CodeStaleRevision,
			Message: fmt.Sprintf("plan revision %d < current applied revision %d", req.Plan.Revision, currentApplied),
		}
	}
	return req.Plan.Revision, nil
}
