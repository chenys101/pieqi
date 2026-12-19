package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pieqi/internal/sandbox"
)

// TestW2PeriodicCheck_FreezesAndMergeRejected 执行期检查 CheckW2Attempt：
// 非本任务 ref 变化 ⇒ 冻结；随后 merge 前检查/合并继续拒绝；审计声明 best_effort + 布局 C 残余风险。
func TestW2PeriodicCheck_FreezesAndMergeRejected(t *testing.T) {
	requireGit(t)
	setTestHostGitRoot(t)
	isolateCoreHygieneEnv(t)
	ResetW2Guards()
	t.Cleanup(ResetW2Guards)

	repo := initRepo(t, t.TempDir(), "main")
	fixtureGit(t, repo, "checkout", "-b", "req/target")
	fixtureGit(t, repo, "checkout", "main")
	fixtureGit(t, repo, "checkout", "-b", "task/t1")
	if err := os.WriteFile(filepath.Join(repo, "task.txt"), []byte("task"), 0o644); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, repo, "add", "task.txt")
	fixtureGit(t, repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-m", "task work")
	t1 := stringsTrim(fixtureGit(t, repo, "rev-parse", "refs/heads/task/t1"))
	fixtureGit(t, repo, "checkout", "main")
	fixtureGit(t, repo, "branch", "task/t2", "main")
	fixtureGit(t, repo, "checkout", "req/target")

	ctx := context.Background()
	sink := sandbox.NewMemoryAuditSink()
	guard, err := StartW2Attempt(ctx, repo, w2CoreTask("t1"), sink)
	if err != nil || guard == nil {
		t.Fatalf("StartW2Attempt guard=%v err=%v", guard, err)
	}
	if err := CheckW2Attempt(ctx, "t1"); err != nil {
		t.Fatalf("clean periodic check failed: %v", err)
	}
	if frozen, _ := guard.Frozen(); frozen {
		t.Fatal("clean periodic check must not freeze")
	}
	fixtureGit(t, repo, "update-ref", "refs/heads/task/t2", t1)

	err = CheckW2Attempt(ctx, "t1")
	var werr *sandbox.W2Error
	if !errors.As(err, &werr) {
		t.Fatalf("periodic check err=%v, want *W2Error", err)
	}
	if werr.Code != sandbox.W2CodeForeignRefChanged || !werr.Frozen || werr.Phase != sandbox.W2PhasePeriodic {
		t.Fatalf("periodic W2 error=%+v", werr)
	}
	if len(werr.Violations) != 1 || werr.Violations[0].Ref != "refs/heads/task/t2" ||
		werr.Violations[0].Change != "updated" {
		t.Fatalf("violations=%+v", werr.Violations)
	}
	if frozen, code := guard.Frozen(); !frozen || code != sandbox.W2CodeForeignRefChanged {
		t.Fatalf("guard frozen=%v code=%q", frozen, code)
	}
	// 冻结后重试仍拒绝，不重复写 freeze 审计。
	if err := CheckW2Attempt(ctx, "t1"); !errors.As(err, &werr) || !werr.Frozen {
		t.Fatalf("retry periodic check err=%v, want frozen *W2Error", err)
	}
	res, err := MergeTaskBranch(ctx, repo, "task/t1", "req/target")
	if !errors.As(err, &werr) || !werr.Frozen {
		t.Fatalf("merge err=%v, want frozen *W2Error", err)
	}
	if res == nil || res.Merged {
		t.Fatalf("frozen merge result=%+v, want rejected", res)
	}
	if _, statErr := os.Stat(filepath.Join(repo, "task.txt")); !os.IsNotExist(statErr) {
		t.Fatalf("frozen merge must not bring task files into target: %v", statErr)
	}

	events := sink.Events()
	var freeze *sandbox.AuditRecord
	freezes := 0
	for i := range events {
		if events[i].EventType == "w2_freeze" {
			freeze = &events[i]
			freezes++
		}
	}
	if freezes != 1 || freeze == nil {
		t.Fatalf("expected single w2_freeze event, got %d: %+v", freezes, events)
	}
	if freeze.Source != "tool_best_effort" || freeze.Enforcement != sandbox.W2EnforcementBestEffort ||
		freeze.Detection != sandbox.W2DetectionEnabled || freeze.Guarantee != sandbox.W2GuaranteeNotProvided {
		t.Fatalf("freeze audit declaration wrong: %+v", freeze)
	}
	if got, _ := freeze.Payload["git_layout"].(string); got != sandbox.W2GitLayoutC {
		t.Fatalf("audit git_layout=%q, want C", got)
	}
	if residual, _ := freeze.Payload["residual_risk"].(string); !strings.Contains(residual, "objects") ||
		!strings.Contains(residual, "not a W2 proof") {
		t.Fatalf("audit residual_risk missing layout C declaration: %q", residual)
	}
	if got, _ := freeze.Payload["phase"].(string); got != sandbox.W2PhasePeriodic {
		t.Fatalf("audit phase=%q, want periodic", got)
	}
	EndW2Attempt("t1")
}

// TestW2Scope_WorktreeChangeNotFrozenByDesign 记录 W2 best_effort 检测范围：仅 refs/heads/task/**；
// 同一任务工作区改动（本任务 agent 正常产出）不属 W2 冻结范围，工作区隔离由 OS ACL（G4/M3-2）承担。
func TestW2Scope_WorktreeChangeNotFrozenByDesign(t *testing.T) {
	requireGit(t)
	ResetW2Guards()
	t.Cleanup(ResetW2Guards)
	repo := initRepo(t, t.TempDir(), "main")
	fixtureGit(t, repo, "branch", "task/t1", "main")

	ctx := context.Background()
	guard, err := StartW2Attempt(ctx, repo, w2CoreTask("t1"), sandbox.NewMemoryAuditSink())
	if err != nil || guard == nil {
		t.Fatalf("StartW2Attempt guard=%v err=%v", guard, err)
	}
	// 工作区脏文件 + 未跟踪文件：不是其他任务 ref 变化，W2 不冻结（由 ACL 工作区隔离约束）。
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("dirty by own agent"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "untracked.txt"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := CheckW2Attempt(ctx, "t1"); err != nil {
		t.Fatalf("own worktree change must not freeze W2: %v", err)
	}
	if frozen, _ := guard.Frozen(); frozen {
		t.Fatal("own worktree change must not freeze guard")
	}
	EndW2Attempt("t1")
}
