package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pieqi/internal/model"
)

// UC-4 存量需求关单判据回归（design.md §4 / requirement.md UC-4，AC-4.1～4.3）。
//
// 夹具形态按 design.md §4：只保留判据用到的字段，从运行库只读导出并脱敏
// （不含真实 cwd、人名片断、证据原文；UUID 截为 id8）。doc_ac_count 表达
// UC-1 口径的 requirement.md 文档 AC 数，关单用例经 readPlanDocForGate 缝注入，
// 不碰真实磁盘（design §2.3 / tasks.md B-2）。
// 复用同包 TK-01 夹具的 gateTestStore / stubGateDoc / docWithACs：不另起一套
// 「怎么造 store / 怎么读文档」的真相。
type regressionSnapshot struct {
	DocACCount  int `json:"doc_ac_count"`
	Requirement struct {
		ID          string `json:"id"`
		Title       string `json:"title"`
		Status      string `json:"status"`
		ProjectPath string `json:"project_path"`
		Acceptance  []struct {
			ID         string `json:"id"`
			Text       string `json:"text"`
			Verifiable bool   `json:"verifiable"`
			Deferred   bool   `json:"deferred"`
		} `json:"acceptance"`
		Issues []struct {
			ID       string   `json:"id"`
			Status   string   `json:"status"`
			CoversAC []string `json:"covers_ac"`
		} `json:"issues"`
	} `json:"requirement"`
	Tasks []struct {
		ID       string   `json:"id"`
		Status   string   `json:"status"`
		CoversAC []string `json:"covers_ac"`
	} `json:"tasks"`
}

// loadRegressionSnapshot 缺失 / 不可读 / 解析失败一律 t.Fatalf 并点名文件，
// 不静默跳过（design §4「快照缺失时测试失败并点名缺哪个文件」）。
func loadRegressionSnapshot(t *testing.T, filename string) *regressionSnapshot {
	t.Helper()
	path := filepath.Join("testdata", filename)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("UC-4 回归快照缺失或不可读：%s（%v）；按 design §4 不得静默跳过", path, err)
	}
	var snap regressionSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		t.Fatalf("UC-4 回归快照 JSON 解析失败：%s（%v）", path, err)
	}
	if snap.Requirement.ID == "" {
		t.Fatalf("UC-4 回归快照缺少 requirement.id：%s", path)
	}
	return &snap
}

// toModel 还原成 DeriveRequirementOutcome / MarkDone 直接消费的领域对象。
// 票的 RequirementID 恒等于本快照需求的 id（夹具是「一个需求 + 它的票」）。
func (s *regressionSnapshot) toModel() (*model.Requirement, []*model.Task) {
	req := &model.Requirement{
		ID:          s.Requirement.ID,
		Title:       s.Requirement.Title,
		Status:      model.RequirementStatus(s.Requirement.Status),
		ProjectPath: s.Requirement.ProjectPath,
	}
	for _, a := range s.Requirement.Acceptance {
		req.Acceptance = append(req.Acceptance, model.AcceptanceItem{
			ID: a.ID, Text: a.Text, Verifiable: a.Verifiable, Deferred: a.Deferred,
			// human_result / evidence_ref / evidence_kind 在真实库中均为空：
			// effectiveEvidenceKind → none，acHasEvidence=false（无证据）。
		})
	}
	for _, i := range s.Requirement.Issues {
		req.Issues = append(req.Issues, model.Issue{
			ID: i.ID, Status: model.IssueStatus(i.Status), CoversAC: i.CoversAC,
		})
	}
	tasks := make([]*model.Task, 0, len(s.Tasks))
	for _, tk := range s.Tasks {
		tasks = append(tasks, &model.Task{
			ID: tk.ID, RequirementID: req.ID,
			Status: model.TaskStatus(tk.Status), CoversAC: tk.CoversAC,
		})
	}
	return req, tasks
}

// AC-4.1 以 ed5e2024 快照（AC-3.4 因覆盖它的开放 Issue 判红 + 25 条 AC 全部无证据）
// 运行纯派生 DeriveRequirementOutcome：can_mark_done 必须为 false。
func TestRegressionEd5e2024Blocked(t *testing.T) {
	snap := loadRegressionSnapshot(t, "req_ed5e2024_snapshot.json")
	req, tasks := snap.toModel()

	// 夹具保真度自检：与 UC-4 / tasks.md B-2 描述的真实形态对齐。
	if len(req.Acceptance) != 25 {
		t.Fatalf("ed5e2024 快照应有 25 条 AC，got %d", len(req.Acceptance))
	}
	openAC34 := false
	for _, iss := range req.Issues {
		if iss.Status != model.IssueOpen {
			continue
		}
		for _, ac := range iss.CoversAC {
			if ac == "AC-3.4" {
				openAC34 = true
			}
		}
	}
	if !openAC34 {
		t.Fatal("ed5e2024 快照应有 1 个覆盖 AC-3.4 的 open Issue")
	}

	out := DeriveRequirementOutcome(req, tasks)
	if out == nil {
		t.Fatal("DeriveRequirementOutcome 不应返回 nil")
	}
	if out.CanMarkDone {
		t.Fatalf("AC-4.1 回归失败：ed5e2024 can_mark_done 应为 false，acceptance=%d open_issues=%d missing_evidence=%d",
			len(out.Acceptance), len(out.OpenIssues), len(out.MissingEvidence))
	}
	for _, row := range out.Acceptance {
		if row.ID == "AC-3.4" && row.State != model.ACRed {
			t.Fatalf("AC-3.4 应因开放 Issue 判红，got %s", row.State)
		}
	}
}

// AC-4.2 以 b2c60d9e 快照（22 条 pending、无证据）运行派生 can_mark_done=false，
// 且经 MarkDone 关单被拒（文档 22 条 / 库内 22 条 pending → 证据比例闸 0/22 拦下）。
func TestRegressionB2c60d9eBlocked(t *testing.T) {
	snap := loadRegressionSnapshot(t, "req_b2c60d9e_snapshot.json")
	req, tasks := snap.toModel()

	if len(req.Acceptance) != 22 {
		t.Fatalf("b2c60d9e 快照应有 22 条 AC，got %d", len(req.Acceptance))
	}
	if len(req.Issues) != 0 {
		t.Fatalf("b2c60d9e 快照应无开放 Issue，got %d", len(req.Issues))
	}

	// ① 纯派生：不改坏旧的 CanMarkDone 公式（票绿 alone 不算证据）。
	out := DeriveRequirementOutcome(req, tasks)
	if out == nil || out.CanMarkDone {
		t.Fatal("AC-4.2 回归失败：b2c60d9e 派生 can_mark_done 应为 false")
	}
	if len(out.MissingEvidence) != 22 {
		t.Fatalf("22 条 AC 应全部计入证据缺口，got %d", len(out.MissingEvidence))
	}

	// ② 关单命令：按 UC-1 口径注入文档（doc 22 条），闸门须拒绝。
	// checkMarkDoneGates 只依赖 req.Acceptance，与票无关，故快照票由上面的
	// 纯派生 DeriveRequirementOutcome(req, tasks) 直接消费，无需再灌入 store。
	rs := gateTestStore(t)
	rsReq, err := rs.Create(&model.Requirement{
		ID: req.ID, Title: req.Title,
		ProjectPath: t.TempDir(), // 夹具 project_path 已脱敏；Create 用真实临时目录
		Acceptance:  req.Acceptance, Issues: req.Issues,
	})
	if err != nil {
		t.Fatalf("建隔离需求失败：%v", err)
	}
	stubGateDoc(t, docWithACs(snap.DocACCount), nil)

	got, err := rs.MarkDone(rsReq.ID)
	if err == nil {
		t.Fatalf("AC-4.2 回归失败：b2c60d9e 关单应被拒，却返回 %+v", got)
	}
	if got != nil {
		t.Fatalf("关单被拒时应返回 nil 需求，got=%+v", got)
	}
	if !strings.Contains(err.Error(), "证据比例不足") || !strings.Contains(err.Error(), "0/22") {
		t.Fatalf("关单拒绝原因应为证据比例闸 0/22，got %q", err.Error())
	}
}
