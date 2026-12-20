package model

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/chenys101/pieqi/sandboxd/contract"
)

func TestTaskMetaPayloadHash_DeterministicCanonicalAndSensitive(t *testing.T) {
	base := TaskMetaPayload{
		Schema:          TaskMetaPayloadSchema,
		SandboxMode:     SandboxModeOff,
		Backend:         SandboxBackendNone,
		ContractVersion: SandboxContractVersion,
		PolicyVersion:   SandboxPolicyVersion,
		ParserVersion:   SandboxParserVersion,
		Agent:           "claude",
	}
	h1, err := ComputeTaskMetaPayloadHash(base)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h1, "sha256:") || len(h1) != len("sha256:")+64 {
		t.Fatalf("hash format=%q", h1)
	}
	// 值归一（空模式与 off、空白 trim、大写 backend）不改哈希。
	norm := base
	norm.SandboxMode = ""
	norm.Backend = " NONE "
	norm.Agent = " claude "
	norm.PolicyVersion = " v5 "
	h2, err := ComputeTaskMetaPayloadHash(norm)
	if err != nil {
		t.Fatal(err)
	}
	if h1 != h2 {
		t.Fatalf("canonical normalization mismatch: %q vs %q", h1, h2)
	}
	canon, err := CanonicalTaskMetaPayloadJSON(base)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(canon), " ") || strings.Contains(string(canon), "\n") {
		t.Fatalf("canonical JSON must not contain whitespace: %s", canon)
	}
	if !strings.Contains(string(canon), `"schema":"pieqi.taskmeta.payload.v1"`) {
		t.Fatalf("schema missing: %s", canon)
	}
	// 变化敏感性：模式/后端/契约/策略/解析器/agent 任一变化 hash 都变。
	mutations := []struct {
		name string
		fn   func(*TaskMetaPayload)
	}{
		{"sandbox_mode", func(p *TaskMetaPayload) { p.SandboxMode = SandboxModeSandbox }},
		{"backend", func(p *TaskMetaPayload) { p.Backend = SandboxBackendSrtWin }},
		{"contract", func(p *TaskMetaPayload) { p.ContractVersion++ }},
		{"policy", func(p *TaskMetaPayload) { p.PolicyVersion = "v6" }},
		{"parser", func(p *TaskMetaPayload) { p.ParserVersion = "2" }},
		{"agent", func(p *TaskMetaPayload) { p.Agent = "qoder" }},
		{"schema", func(p *TaskMetaPayload) { p.Schema = "pieqi.taskmeta.payload.v2" }},
	}
	for _, m := range mutations {
		p := base
		m.fn(&p)
		got, err := ComputeTaskMetaPayloadHash(p)
		if err != nil {
			t.Fatal(err)
		}
		if got == h1 {
			t.Fatalf("hash did not change when %s changed", m.name)
		}
	}
}

func TestNewTaskMetaVersion_NonSandboxDefaultsAndSandboxBackend(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	plain := &Task{ID: "t1", Agent: "claude"}
	m, err := NewTaskMetaVersion(plain, TaskMetaSourceCreate, now)
	if err != nil {
		t.Fatal(err)
	}
	if m.Backend != SandboxBackendNone || m.ContractVersion != contract.ContractVersion ||
		m.PolicyVersion != SandboxPolicyVersion || m.ParserVersion != SandboxParserVersion ||
		m.RecordedAt != now || m.Source != TaskMetaSourceCreate || m.PayloadHash == "" {
		t.Fatalf("non-sandbox meta wrong: %+v", m)
	}
	if SandboxContractVersion != contract.ContractVersion {
		t.Fatalf("model contract version=%d, sandboxd contract=%d", SandboxContractVersion, contract.ContractVersion)
	}
	sb := &Task{ID: "t2", Agent: "claude", SandboxMode: SandboxModeSandbox}
	m2, err := NewTaskMetaVersion(sb, TaskMetaSourceAttemptNext, now)
	if err != nil {
		t.Fatal(err)
	}
	if m2.Backend != SandboxBackendSrtWin || m2.Source != TaskMetaSourceAttemptNext {
		t.Fatalf("sandbox meta wrong: %+v", m2)
	}
	if m2.PayloadHash == m.PayloadHash {
		t.Fatal("sandbox vs non-sandbox payload hash must differ")
	}
	// 非法/缺失输入 fail-closed。
	if _, err := NewTaskMetaVersion(nil, TaskMetaSourceCreate, now); err == nil {
		t.Fatal("nil task must fail")
	}
	if _, err := NewTaskMetaVersion(plain, "", now); err == nil {
		t.Fatal("empty source must fail")
	}
}

func TestTaskVersionMeta_JSONOmitEmptyAndLegacyCompat(t *testing.T) {
	// 默认 Task JSON 不含 version_meta。
	raw, _ := json.Marshal(&Task{ID: "t1"})
	if strings.Contains(string(raw), "version_meta") {
		t.Fatalf("default task must omit version_meta: %s", raw)
	}
	// 旧任务 JSON 无 version_meta：零值 nil；Effective 返回 legacy unknown/空，不伪造当前版本。
	var old Task
	if err := json.Unmarshal([]byte(`{"id":"old","prompt":"p"}`), &old); err != nil {
		t.Fatal(err)
	}
	if old.VersionMeta != nil {
		t.Fatalf("old task version_meta should be nil: %+v", old.VersionMeta)
	}
	eff := old.EffectiveVersionMeta()
	if eff.Backend != SandboxBackendUnknown || eff.ContractVersion != 0 ||
		eff.PolicyVersion != "" || eff.ParserVersion != "" || eff.PayloadHash != "" ||
		eff.Source != TaskMetaSourceLegacy {
		t.Fatalf("legacy effective meta wrong: %+v", eff)
	}
	var nilTask *Task
	if got := nilTask.EffectiveVersionMeta(); got.Backend != SandboxBackendUnknown {
		t.Fatalf("nil task effective meta=%+v", got)
	}
	// 懒回填幂等。
	if !BackfillTaskVersionMeta(&old) {
		t.Fatal("first backfill should report change")
	}
	if BackfillTaskVersionMeta(&old) {
		t.Fatal("second backfill should be idempotent")
	}
	// round-trip 保留字段（contract_version 始终输出，即使 0）。
	b, err := json.Marshal(&Task{
		ID: "t2",
		VersionMeta: &TaskMetaVersion{
			ContractVersion: SandboxContractVersion,
			Backend:         SandboxBackendNone,
			PayloadHash:     "sha256:abc",
			PolicyVersion:   SandboxPolicyVersion,
			ParserVersion:   SandboxParserVersion,
			RecordedAt:      time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC),
			Source:          TaskMetaSourceCreate,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"version_meta":{"contract_version":1,"backend":"none","payload_hash":"sha256:abc"`,
		`"policy_version":"v5"`, `"parser_version":"1"`, `"source":"task_create"`,
	} {
		if !strings.Contains(string(b), want) {
			t.Fatalf("JSON missing %s: %s", want, b)
		}
	}
	// 残缺记录：backend 为空只归一 unknown，保留已记录字段、不编造缺项。
	partial := &Task{ID: "t3", VersionMeta: &TaskMetaVersion{ContractVersion: 1, Backend: ""}}
	got := partial.EffectiveVersionMeta()
	if got.Backend != SandboxBackendUnknown || got.ContractVersion != 1 || got.PolicyVersion != "" {
		t.Fatalf("partial effective meta=%+v", got)
	}
	before := *partial.VersionMeta
	if !BackfillTaskVersionMeta(partial) || partial.VersionMeta.Backend != SandboxBackendUnknown ||
		partial.VersionMeta.ContractVersion != before.ContractVersion || partial.VersionMeta.PolicyVersion != "" {
		t.Fatalf("partial backfill wrong: %+v", partial.VersionMeta)
	}
}
