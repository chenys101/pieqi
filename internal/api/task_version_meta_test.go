package api

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pieqi/internal/auth"
	"pieqi/internal/model"
)

func TestAPI_TaskVersionMeta_CreateDetailList(t *testing.T) {
	env := newG5G6APITestEnv(t, 5*time.Second)
	work := filepath.Join(env.home, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	admin := env.hostHeader(t, auth.HostRoleAdmin)
	body := `{"project_path":` + quoteJSON(work) + `,"prompt":"meta create","version_meta":{"contract_version":999,"backend":"fs-helper","payload_hash":"forged"}}`
	code, respBody := env.do(t, "POST", "/api/tasks", body, admin)
	if code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", code, respBody)
	}
	var created model.Task
	if err := json.Unmarshal([]byte(respBody), &created); err != nil {
		t.Fatal(err)
	}
	vm := created.VersionMeta
	if vm == nil {
		t.Fatalf("create response missing version_meta: %s", respBody)
	}
	if vm.Backend != model.SandboxBackendNone || vm.ContractVersion != model.SandboxContractVersion ||
		vm.PolicyVersion != model.SandboxPolicyVersion || vm.ParserVersion != model.SandboxParserVersion ||
		vm.Source != model.TaskMetaSourceCreate || vm.RecordedAt.IsZero() ||
		!strings.HasPrefix(vm.PayloadHash, "sha256:") {
		t.Fatalf("created version_meta wrong: %+v", vm)
	}
	if vm.ContractVersion == 999 || vm.Backend == model.SandboxBackendFsHelper || vm.PayloadHash == "forged" {
		t.Fatalf("client-supplied version_meta must be ignored: %+v", vm)
	}

	// 详情 API 可读。
	code, detailBody := env.do(t, "GET", "/api/tasks/"+created.ID, "", admin)
	if code != http.StatusOK {
		t.Fatalf("detail status=%d body=%s", code, detailBody)
	}
	var detail model.Task
	if err := json.Unmarshal([]byte(detailBody), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.VersionMeta == nil || detail.VersionMeta.Backend != vm.Backend ||
		detail.VersionMeta.ContractVersion != vm.ContractVersion ||
		detail.VersionMeta.PayloadHash != vm.PayloadHash ||
		detail.VersionMeta.PolicyVersion != vm.PolicyVersion ||
		detail.VersionMeta.ParserVersion != vm.ParserVersion {
		t.Fatalf("detail version_meta mismatch: %+v", detail.VersionMeta)
	}

	// 列表 API（TaskSummary 内嵌 Task）可读且不泄露额外敏感信息。
	code, listBody := env.do(t, "GET", "/api/tasks", "", admin)
	if code != http.StatusOK {
		t.Fatalf("list status=%d body=%s", code, listBody)
	}
	var list struct {
		Projects []struct {
			Tasks []struct {
				ID          string                 `json:"id"`
				VersionMeta *model.TaskMetaVersion `json:"version_meta"`
			} `json:"tasks"`
		} `json:"projects"`
	}
	if err := json.Unmarshal([]byte(listBody), &list); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, g := range list.Projects {
		for _, tk := range g.Tasks {
			if tk.ID != created.ID {
				continue
			}
			found = true
			if tk.VersionMeta == nil || tk.VersionMeta.Backend != model.SandboxBackendNone ||
				tk.VersionMeta.PayloadHash != vm.PayloadHash ||
				tk.VersionMeta.ContractVersion != model.SandboxContractVersion {
				t.Fatalf("list version_meta wrong: %+v", tk.VersionMeta)
			}
		}
	}
	if !found {
		t.Fatalf("created task not in list: %s", listBody)
	}
}

func TestAPI_TaskVersionMeta_AttemptNext(t *testing.T) {
	env := newG5G6APITestEnv(t, 5*time.Second)
	work := filepath.Join(env.home, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	src, err := env.store.Create(&model.Task{
		Source: model.SourceHTTP, Agent: "claude", ProjectID: "p",
		ProjectPath: work, WorktreePath: work, Prompt: "retry", Title: "retry",
		Status: model.TaskFailed, SandboxMode: model.SandboxModeSandbox, Error: "boom",
	})
	if err != nil {
		t.Fatal(err)
	}
	if src.VersionMeta == nil || src.VersionMeta.Backend != model.SandboxBackendSrtWin {
		t.Fatalf("seed sandbox meta wrong: %+v", src.VersionMeta)
	}
	oldHash := src.VersionMeta.PayloadHash
	oldMeta := *src.VersionMeta
	admin := env.hostHeader(t, auth.HostRoleAdmin)

	code, respBody := env.do(t, "POST", "/api/tasks/"+src.ID+"/attempts",
		`{"start":false,"sandbox_mode":"off","confirm_sandbox_downgrade":true,"idempotency_key":"meta-attempt"}`, admin)
	if code != http.StatusCreated {
		t.Fatalf("attempt status=%d body=%s", code, respBody)
	}
	var resp attemptRespDTO
	if err := json.Unmarshal([]byte(respBody), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Task == nil || resp.Task.VersionMeta == nil {
		t.Fatalf("attempt response missing version_meta: %s", respBody)
	}
	vm := resp.Task.VersionMeta
	if vm.Source != model.TaskMetaSourceAttemptNext || vm.Backend != model.SandboxBackendNone ||
		vm.ContractVersion != model.SandboxContractVersion ||
		vm.PolicyVersion != model.SandboxPolicyVersion ||
		vm.ParserVersion != model.SandboxParserVersion ||
		vm.PayloadHash == "" || vm.PayloadHash == oldHash || vm.RecordedAt.IsZero() {
		t.Fatalf("Attempt+1 version_meta wrong: %+v oldHash=%s", vm, oldHash)
	}
	// 旧 Attempt 元数据不变。
	prev, ok := env.store.Get(src.ID)
	if !ok || prev.VersionMeta == nil || prev.VersionMeta.Backend != oldMeta.Backend ||
		prev.VersionMeta.PayloadHash != oldMeta.PayloadHash {
		t.Fatalf("old attempt meta changed: %+v", prev.VersionMeta)
	}
	// 幂等重试（200）返回同一条 Attempt 的同一份元数据。
	code2, respBody2 := env.do(t, "POST", "/api/tasks/"+src.ID+"/attempts",
		`{"start":false,"sandbox_mode":"off","confirm_sandbox_downgrade":true,"idempotency_key":"meta-attempt"}`, admin)
	if code2 != http.StatusOK {
		t.Fatalf("idempotent attempt status=%d body=%s", code2, respBody2)
	}
	var resp2 attemptRespDTO
	if err := json.Unmarshal([]byte(respBody2), &resp2); err != nil {
		t.Fatal(err)
	}
	if !resp2.Idempotent || resp2.Task == nil || resp2.Task.VersionMeta == nil ||
		resp2.Task.VersionMeta.PayloadHash != vm.PayloadHash ||
		resp2.Task.VersionMeta.Source != model.TaskMetaSourceAttemptNext ||
		!resp2.Task.VersionMeta.RecordedAt.Equal(vm.RecordedAt) {
		t.Fatalf("idempotent Attempt+1 meta mismatch: %+v", resp2.Task)
	}
}
