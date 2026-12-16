package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"pieqi/internal/model"
)

func TestTaskVersionMeta_CreatePersistAndFrozen(t *testing.T) {
	dir := t.TempDir()
	s := newTestTaskStoreDir(t, dir)

	meta, err := s.Create(&model.Task{
		Source: model.SourceHTTP, ProjectID: "p", ProjectPath: dir, Prompt: "plain", Agent: "claude",
	})
	if err != nil {
		t.Fatal(err)
	}
	if meta.VersionMeta == nil {
		t.Fatal("created task missing version_meta")
	}
	vm := *meta.VersionMeta
	if vm.Backend != model.SandboxBackendNone || vm.ContractVersion != model.SandboxContractVersion ||
		vm.PolicyVersion != model.SandboxPolicyVersion || vm.ParserVersion != model.SandboxParserVersion ||
		vm.Source != model.TaskMetaSourceCreate || vm.RecordedAt.IsZero() ||
		vm.PayloadHash == "" {
		t.Fatalf("non-sandbox version meta wrong: %+v", vm)
	}

	// 运行期 Update 不得改版本元数据（即使 mutator 故意改字段/换指针）。
	updated, err := s.Update(meta.ID, func(tk *model.Task) bool {
		tk.Status = model.TaskRunning
		tk.VersionMeta.ContractVersion = 999
		tk.VersionMeta.Backend = model.SandboxBackendSrtWin
		tk.VersionMeta.PayloadHash = "tampered"
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.VersionMeta == nil || updated.VersionMeta.ContractVersion != vm.ContractVersion ||
		updated.VersionMeta.Backend != vm.Backend || updated.VersionMeta.PayloadHash != vm.PayloadHash {
		t.Fatalf("version meta drifted on Update: %+v", updated.VersionMeta)
	}
	// Get 返回的副本修改不得影响 store（snapshot 深拷 meta）。
	got, _ := s.Get(meta.ID)
	got.VersionMeta.PayloadHash = "mutated-copy"
	got2, _ := s.Get(meta.ID)
	if got2.VersionMeta.PayloadHash != vm.PayloadHash {
		t.Fatalf("snapshot meta aliased: %+v", got2.VersionMeta)
	}

	// 关闭重开：持久化保留，加载不重算/不改写。
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s2 := newTestTaskStoreDir(t, dir)
	reloaded, ok := s2.Get(meta.ID)
	if !ok || reloaded.VersionMeta == nil {
		t.Fatalf("reloaded task missing meta: ok=%v task=%+v", ok, reloaded)
	}
	rm := reloaded.VersionMeta
	if rm.ContractVersion != vm.ContractVersion || rm.Backend != vm.Backend ||
		rm.PayloadHash != vm.PayloadHash || rm.PolicyVersion != vm.PolicyVersion ||
		rm.ParserVersion != vm.ParserVersion || rm.Source != vm.Source ||
		!rm.RecordedAt.Equal(vm.RecordedAt) {
		t.Fatalf("persisted meta mismatch: got=%+v want=%+v", rm, vm)
	}
}

func TestTaskVersionMeta_LegacyLoadBackfillMalformedCompat(t *testing.T) {
	dir := t.TempDir()
	s := newTestTaskStoreDir(t, dir)

	// 旧任务 payload 无 version_meta（omitempty 省略）。
	old := &model.Task{ID: "legacy-old", ProjectID: "p", Prompt: "legacy", Status: model.TaskCompleted,
		CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if err := s.Backend().UpsertTask(old); err != nil {
		t.Fatal(err)
	}
	// 残缺记录：backend 缺失，contract 已记录。
	partial := &model.Task{ID: "partial-meta", ProjectID: "p", Prompt: "partial", Status: model.TaskCompleted,
		VersionMeta: &model.TaskMetaVersion{ContractVersion: 1}, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if err := s.Backend().UpsertTask(partial); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s2 := newTestTaskStoreDir(t, dir)
	loaded, ok := s2.Get("legacy-old")
	if !ok || loaded.VersionMeta == nil {
		t.Fatalf("legacy task meta not backfilled: ok=%v task=%+v", ok, loaded)
	}
	if loaded.VersionMeta.Backend != model.SandboxBackendUnknown || loaded.VersionMeta.ContractVersion != 0 ||
		loaded.VersionMeta.PayloadHash != "" || loaded.VersionMeta.PolicyVersion != "" ||
		loaded.VersionMeta.ParserVersion != "" || loaded.VersionMeta.Source != model.TaskMetaSourceLegacy {
		t.Fatalf("legacy backfill wrong: %+v", loaded.VersionMeta)
	}
	part, ok := s2.Get("partial-meta")
	if !ok || part.VersionMeta == nil || part.VersionMeta.Backend != model.SandboxBackendUnknown ||
		part.VersionMeta.ContractVersion != 1 || part.VersionMeta.PolicyVersion != "" {
		t.Fatalf("partial meta compat wrong: %+v", part)
	}

	// 回填可持久化且重复打开幂等。
	if err := s2.Close(); err != nil {
		t.Fatal(err)
	}
	s3 := newTestTaskStoreDir(t, dir)
	again, ok := s3.Get("legacy-old")
	if !ok || again.VersionMeta == nil || again.VersionMeta.Backend != model.SandboxBackendUnknown ||
		again.VersionMeta.Source != model.TaskMetaSourceLegacy {
		t.Fatalf("legacy meta not idempotent after reopen: %+v", again)
	}

	// 旧 JSON 迁移（无 version_meta）同样在 load 回填。
	jdir := t.TempDir()
	raw, _ := json.Marshal(map[string]any{"id": "legacy-json", "status": "completed", "prompt": "from json"})
	if err := os.WriteFile(filepath.Join(jdir, "legacy-json.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	s4 := newTestTaskStoreDir(t, jdir)
	migrated, ok := s4.Get("legacy-json")
	if !ok || migrated.VersionMeta == nil ||
		migrated.VersionMeta.Backend != model.SandboxBackendUnknown ||
		migrated.VersionMeta.Source != model.TaskMetaSourceLegacy {
		t.Fatalf("migrated JSON task meta missing/wrong: %+v", migrated)
	}
}

func TestTaskVersionMeta_AttemptNextFreshAndOldUnchanged(t *testing.T) {
	dir := t.TempDir()
	s := newTestTaskStoreDir(t, dir)
	src, err := s.Create(&model.Task{
		Source: model.SourceHTTP, Agent: "claude", ProjectID: "p", ProjectPath: dir,
		Prompt: "retry", Status: model.TaskFailed, SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	if src.VersionMeta == nil || src.VersionMeta.Backend != model.SandboxBackendSrtWin {
		t.Fatalf("sandbox source meta wrong: %+v", src.VersionMeta)
	}
	old := *src.VersionMeta

	off := model.SandboxModeOff
	res, err := CreateNextAttempt(context.Background(), s, nil, src.ID, AttemptCreateOptions{
		SandboxMode: &off, ConfirmSandboxDowngrade: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	next := res.Task
	if next.VersionMeta == nil {
		t.Fatal("Attempt+1 missing version_meta")
	}
	if next.VersionMeta.Source != model.TaskMetaSourceAttemptNext ||
		next.VersionMeta.Backend != model.SandboxBackendNone ||
		next.VersionMeta.ContractVersion != model.SandboxContractVersion ||
		next.VersionMeta.PolicyVersion != model.SandboxPolicyVersion ||
		next.VersionMeta.ParserVersion != model.SandboxParserVersion ||
		next.VersionMeta.PayloadHash == "" || next.VersionMeta.PayloadHash == old.PayloadHash {
		t.Fatalf("Attempt+1 meta wrong: %+v (old hash=%s)", next.VersionMeta, old.PayloadHash)
	}
	if next.VersionMeta.RecordedAt.Before(old.RecordedAt) {
		t.Fatalf("Attempt+1 recorded_at before source: %v < %v", next.VersionMeta.RecordedAt, old.RecordedAt)
	}
	// 旧 Attempt 元数据不变（不错误复用/覆盖旧 Attempt 记录）。
	prev, _ := s.Get(src.ID)
	if prev.VersionMeta == nil || *prev.VersionMeta != old {
		t.Fatalf("source Attempt meta mutated: got=%+v want=%+v", prev.VersionMeta, old)
	}
	// 持久化：重开后新 Attempt 元数据保持。
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s2 := newTestTaskStoreDir(t, dir)
	got, ok := s2.Get(next.ID)
	if !ok || got.VersionMeta == nil ||
		got.VersionMeta.ContractVersion != next.VersionMeta.ContractVersion ||
		got.VersionMeta.Backend != next.VersionMeta.Backend ||
		got.VersionMeta.PayloadHash != next.VersionMeta.PayloadHash ||
		got.VersionMeta.PolicyVersion != next.VersionMeta.PolicyVersion ||
		got.VersionMeta.ParserVersion != next.VersionMeta.ParserVersion ||
		got.VersionMeta.Source != next.VersionMeta.Source ||
		!got.VersionMeta.RecordedAt.Equal(next.VersionMeta.RecordedAt) {
		t.Fatalf("persisted Attempt+1 meta mismatch: ok=%v got=%+v want=%+v", ok, got.VersionMeta, next.VersionMeta)
	}
}

func TestTaskVersionMeta_BackendPolicyParserAlignment(t *testing.T) {
	dir := t.TempDir()
	s := newTestTaskStoreDir(t, dir)
	m, err := s.Create(&model.Task{ProjectID: "p", Prompt: "align", Agent: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	if m.VersionMeta.ContractVersion != model.SandboxContractVersion ||
		m.VersionMeta.PolicyVersion != model.SandboxPolicyVersion ||
		m.VersionMeta.ParserVersion != model.SandboxParserVersion {
		t.Fatalf("version alignment wrong: %+v", m.VersionMeta)
	}
}
