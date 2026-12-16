package model

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/chenys101/pieqi/sandboxd/contract"
)

// M5-5：任务元数据版本记录（contract/backend/payload hash/policy/parser 版本）。
//
// 口径（docs/notes/sandbox-v5-plan.md / sandbox-m5-5-meta-version.md）：
//   - 每个 Task（一个 Attempt）在创建时固化一份 TaskMetaVersion，运行期不漂移；
//   - Attempt+1 是新 TaskID/新 Attempt，重新固化自己的元数据，不复制旧 Attempt 运行态；
//   - 非沙箱任务 backend=none，行为不变；旧任务/旧 DB 缺失时按 unknown/空兼容读取（懒回填）；
//   - contract_version 单一来源 sandboxd/contract.ContractVersion（M5-1）；
//   - policy_version / parser_version 单一来源在本文件的 SandboxPolicyVersion / SandboxParserVersion
//     （internal/sandbox 的 PolicyVersion / ResolverVersion 直接别名到这里，避免硬编码散落）。

const (
	// SandboxContractVersion 当前 sandboxd wire 契约版本（与 sandboxd/contract.ContractVersion 同源）。
	SandboxContractVersion = contract.ContractVersion
	// SandboxPolicyVersion 当前权限/租约策略版本（LeaseGrant.PolicyVersion 与审计字段口径）。
	SandboxPolicyVersion = "v5"
	// SandboxParserVersion 当前 canonical parser 版本（resolver 请求 ParserVersion 口径）。
	SandboxParserVersion = "1"

	// TaskMetaPayloadSchema 任务元数据 payload canonical JSON 的 schema 标识（变更需升级版本）。
	TaskMetaPayloadSchema = "pieqi.taskmeta.payload.v1"
)

// SandboxBackend 任务使用的沙箱后端标识（v1 仅作记录/枚举，不因该字段改变行为）。
type SandboxBackend string

const (
	// SandboxBackendNone 非沙箱任务。
	SandboxBackendNone SandboxBackend = "none"
	// SandboxBackendSrtWin 沙箱模式 v1 目标进程后端（实际 sandboxd 握手写入留后续票）。
	SandboxBackendSrtWin SandboxBackend = "srt-win"
	// SandboxBackendFsHelper 宿主写服务 fs-helper（预留枚举；不是 v1 进程沙箱后端）。
	SandboxBackendFsHelper SandboxBackend = "fs-helper"
	// SandboxBackendUnknown 旧任务/缺失或非法记录的兼容占位（不伪造为已知后端）。
	SandboxBackendUnknown SandboxBackend = "unknown"
)

// 任务元数据来源（写入 TaskMetaVersion.Source，便于区分固化时机）。
const (
	TaskMetaSourceCreate      = "task_create"
	TaskMetaSourceAttemptNext = "attempt_next"
	TaskMetaSourceLegacy      = "legacy_unknown"
)

// TaskMetaVersion 任务元数据版本记录（M5-5），随 Task JSON payload 持久化。
//
// 字段最小必要；写入后固化，TaskStore.Update 不允许改写（见 task_store.go）。
type TaskMetaVersion struct {
	ContractVersion int            `json:"contract_version"`
	Backend         SandboxBackend `json:"backend"`
	PayloadHash     string         `json:"payload_hash,omitempty"`
	PolicyVersion   string         `json:"policy_version,omitempty"`
	ParserVersion   string         `json:"parser_version,omitempty"`
	RecordedAt      time.Time      `json:"recorded_at,omitempty"`
	Source          string         `json:"source,omitempty"`
}

// TaskMetaPayload 参与 payload_hash 计算的规范化任务计划/配置摘要。
//
// 不直接存原文；哈希为 canonical JSON（固定字段顺序、无多余空白、模式归一）的 SHA-256。
// 当前尚无持久化 LeasePlan 载荷（sandbox_leases 留 M5-6），故以任务执行计划摘要
// （沙箱模式/后端/三版本+agent）作为 payload 口径；后续接入租约计划时升级 schema。
// 不含任何凭据/绝对路径/用户隐私字段。
type TaskMetaPayload struct {
	Schema          string         `json:"schema"`
	SandboxMode     SandboxMode    `json:"sandbox_mode_at_start"`
	Backend         SandboxBackend `json:"backend"`
	ContractVersion int            `json:"contract_version"`
	PolicyVersion   string         `json:"policy_version"`
	ParserVersion   string         `json:"parser_version"`
	Agent           string         `json:"agent,omitempty"`
}

// NormalizeSandboxBackend 归一 backend 字符串（空按 unknown 兼容；不伪造已知后端）。
func NormalizeSandboxBackend(v SandboxBackend) SandboxBackend {
	s := SandboxBackend(strings.ToLower(strings.TrimSpace(string(v))))
	if s == "" {
		return SandboxBackendUnknown
	}
	return s
}

// BackendForTaskMode 返回某沙箱模式对应的 v1 后端标识：非沙箱 none，沙箱 srt-win。
func BackendForTaskMode(mode SandboxMode) SandboxBackend {
	if NormalizeSandboxMode(string(mode)).IsSandbox() {
		return SandboxBackendSrtWin
	}
	return SandboxBackendNone
}

// TaskMetaPayloadForTask 构造任务的规范化计划/配置摘要（M5-5 payload）。
func TaskMetaPayloadForTask(t *Task, backend SandboxBackend, contractVersion int, policyVersion, parserVersion string) TaskMetaPayload {
	agent := ""
	mode := SandboxModeOff
	if t != nil {
		agent = strings.TrimSpace(t.Agent)
		mode = t.EffectiveSandboxMode()
	}
	return TaskMetaPayload{
		Schema:          TaskMetaPayloadSchema,
		SandboxMode:     mode,
		Backend:         NormalizeSandboxBackend(backend),
		ContractVersion: contractVersion,
		PolicyVersion:   strings.TrimSpace(policyVersion),
		ParserVersion:   strings.TrimSpace(parserVersion),
		Agent:           agent,
	}
}

// CanonicalTaskMetaPayloadJSON 返回 canonical JSON：固定字段顺序、无多余空白、值归一。
func CanonicalTaskMetaPayloadJSON(p TaskMetaPayload) ([]byte, error) {
	p.Schema = strings.TrimSpace(p.Schema)
	p.SandboxMode = NormalizeSandboxMode(string(p.SandboxMode))
	p.Backend = SandboxBackend(strings.ToLower(strings.TrimSpace(string(p.Backend))))
	p.PolicyVersion = strings.TrimSpace(p.PolicyVersion)
	p.ParserVersion = strings.TrimSpace(p.ParserVersion)
	p.Agent = strings.TrimSpace(p.Agent)
	b, err := json.Marshal(p)
	if err != nil {
		return nil, fmt.Errorf("marshal task meta payload: %w", err)
	}
	return b, nil
}

// ComputeTaskMetaPayloadHash 返回 canonical JSON 的 SHA-256 摘要（带 sha256: 前缀）。
func ComputeTaskMetaPayloadHash(p TaskMetaPayload) (string, error) {
	b, err := CanonicalTaskMetaPayloadJSON(p)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

// NewTaskMetaVersion 为新任务/新 Attempt 生成待固化版本元数据（服务端唯一来源，不接受客户端传入）。
func NewTaskMetaVersion(t *Task, source string, now time.Time) (*TaskMetaVersion, error) {
	if t == nil {
		return nil, fmt.Errorf("task meta version: nil task")
	}
	source = strings.TrimSpace(source)
	if source == "" {
		return nil, fmt.Errorf("task meta version: source required")
	}
	backend := BackendForTaskMode(t.EffectiveSandboxMode())
	payload := TaskMetaPayloadForTask(t, backend, SandboxContractVersion, SandboxPolicyVersion, SandboxParserVersion)
	hash, err := ComputeTaskMetaPayloadHash(payload)
	if err != nil {
		return nil, err
	}
	return &TaskMetaVersion{
		ContractVersion: SandboxContractVersion,
		Backend:         backend,
		PayloadHash:     hash,
		PolicyVersion:   SandboxPolicyVersion,
		ParserVersion:   SandboxParserVersion,
		RecordedAt:      now,
		Source:          source,
	}, nil
}

// LegacyTaskMetaVersion 旧任务/旧 DB 缺记录时的兼容占位：unknown/空，不伪造当前版本为历史事实。
func LegacyTaskMetaVersion() *TaskMetaVersion {
	return &TaskMetaVersion{
		ContractVersion: 0,
		Backend:         SandboxBackendUnknown,
		Source:          TaskMetaSourceLegacy,
	}
}

// EffectiveVersionMeta 返回可读版本元数据（nil-safe；缺失返回 legacy unknown 副本）。
// 已存在但 backend 为空的残缺记录只归一 backend=unknown，不回填/编造其他版本字段。
func (t *Task) EffectiveVersionMeta() TaskMetaVersion {
	if t == nil || t.VersionMeta == nil {
		return *LegacyTaskMetaVersion()
	}
	m := *t.VersionMeta
	m.Backend = NormalizeSandboxBackend(m.Backend)
	if strings.TrimSpace(m.Source) == "" && m.ContractVersion == 0 && m.PayloadHash == "" &&
		m.PolicyVersion == "" && m.ParserVersion == "" && m.RecordedAt.IsZero() {
		m.Source = TaskMetaSourceLegacy
	}
	return m
}

// BackfillTaskVersionMeta 加载期懒回填旧任务缺失/残缺的版本元数据（幂等；返回是否有变更）。
func BackfillTaskVersionMeta(t *Task) bool {
	if t == nil {
		return false
	}
	if t.VersionMeta == nil {
		t.VersionMeta = LegacyTaskMetaVersion()
		return true
	}
	changed := false
	if strings.TrimSpace(string(t.VersionMeta.Backend)) == "" {
		t.VersionMeta.Backend = SandboxBackendUnknown
		changed = true
	}
	if strings.TrimSpace(t.VersionMeta.Source) == "" && t.VersionMeta.ContractVersion == 0 &&
		t.VersionMeta.PayloadHash == "" && t.VersionMeta.PolicyVersion == "" &&
		t.VersionMeta.ParserVersion == "" && t.VersionMeta.RecordedAt.IsZero() {
		t.VersionMeta.Source = TaskMetaSourceLegacy
		changed = true
	}
	return changed
}

// CloneTaskMetaVersion 深拷贝（值类型字段），供冻结/快照隔离使用。
func CloneTaskMetaVersion(m *TaskMetaVersion) *TaskMetaVersion {
	if m == nil {
		return nil
	}
	cp := *m
	return &cp
}
