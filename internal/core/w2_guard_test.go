package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

func w2CoreTask(id string) *model.Task {
	return &model.Task{ID: id, Attempt: 1, SandboxMode: model.SandboxModeSandbox}
}

func TestW2MergePreCheck_ForeignRefChangeBlocksMergeAndFreezes(t *testing.T) {
	requireGit(t)
	setTestHostGitRoot(t)
	isolateCoreHygieneEnv(t)
	ResetW2Guards()
	t.Cleanup(ResetW2Guards)

	dir := t.TempDir()
	repo := initRepo(t, dir, "main")
	// 需求集成分支 req/target。
	fixtureGit(t, repo, "checkout", "-b", "req/target")
	fixtureGit(t, repo, "checkout", "main")
	// 本任务分支 task/t1（带一个提交）。
	fixtureGit(t, repo, "checkout", "-b", "task/t1")
	if err := os.WriteFile(filepath.Join(repo, "task.txt"), []byte("task"), 0o644); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, repo, "add", "task.txt")
	fixtureGit(t, repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-m", "task work")
	t1 := stringsTrim(fixtureGit(t, repo, "rev-parse", "refs/heads/task/t1"))
	// 其他任务分支 task/t2。
	fixtureGit(t, repo, "checkout", "main")
	fixtureGit(t, repo, "branch", "task/t2", "main")
	fixtureGit(t, repo, "checkout", "req/target")

	sink := sandbox.NewMemoryAuditSink()
	ctx := context.Background()
	guard, err := StartW2Attempt(ctx, repo, w2CoreTask("t1"), sink)
	if err != nil {
		t.Fatalf("StartW2Attempt: %v", err)
	}
	if guard == nil {
		t.Fatal("sandbox task must register W2 guard")
	}
	if g2, err := StartW2Attempt(ctx, repo, w2CoreTask("t1"), sink); err != nil || g2 != guard {
		t.Fatalf("same attempt must reuse guard without resnapshot: g2=%p guard=%p err=%v", g2, guard, err)
	}
	if gPlain, err := StartW2Attempt(ctx, repo, &model.Task{ID: "plain"}, sink); err != nil || gPlain != nil {
		t.Fatalf("non-sandbox task must not register W2 guard: g=%p err=%v", gPlain, err)
	}
	// 模拟非本任务 ref 变化。
	fixtureGit(t, repo, "update-ref", "refs/heads/task/t2", t1)

	res, err := MergeTaskBranch(ctx, repo, "task/t1", "req/target")
	var werr *sandbox.W2Error
	if !errors.As(err, &werr) {
		t.Fatalf("merge err=%v, want *sandbox.W2Error", err)
	}
	if res == nil || res.Merged || res.Message == "" {
		t.Fatalf("merge result=%+v, want rejected", res)
	}
	if werr.Code != sandbox.W2CodeForeignRefChanged || !werr.Frozen || werr.Phase != sandbox.W2PhasePreMerge {
		t.Fatalf("w2 error=%+v", werr)
	}
	if len(werr.Violations) != 1 || werr.Violations[0].Ref != "refs/heads/task/t2" {
		t.Fatalf("violations=%+v", werr.Violations)
	}
	if _, statErr := os.Stat(filepath.Join(repo, "task.txt")); !os.IsNotExist(statErr) {
		t.Fatalf("frozen merge must not bring task files into target: %v", statErr)
	}
	// 冻结后重试仍拒绝。
	res2, err2 := MergeTaskBranch(ctx, repo, "task/t1", "req/target")
	if res2 == nil || res2.Merged || !errors.As(err2, &werr) || !werr.Frozen {
		t.Fatalf("retry merge result=%+v err=%v, want frozen rejection", res2, err2)
	}
	if frozen, code := guard.Frozen(); !frozen || code != sandbox.W2CodeForeignRefChanged {
		t.Fatalf("guard frozen=%v code=%q", frozen, code)
	}
	events := sink.Events()
	if len(events) < 2 || events[0].EventType != "w2_snapshot" || events[len(events)-1].EventType != "w2_freeze" {
		t.Fatalf("expected snapshot+freeze audit events: %+v", events)
	}
	for _, ev := range events {
		if ev.Source.IsAuthoritativeOS() || ev.Source != model.DenialSourceToolBestEffort {
			t.Fatalf("audit source must be tool_best_effort non-authoritative: %+v", ev.Source)
		}
		if ev.Enforcement != sandbox.W2EnforcementBestEffort || ev.Guarantee != sandbox.W2GuaranteeNotProvided {
			t.Fatalf("audit event missing best_effort declaration: %+v", ev)
		}
	}
	EndW2Attempt("t1")
	if W2GuardForTask("t1") != nil {
		t.Fatal("EndW2Attempt did not unregister guard")
	}
}

func TestW2MergePreCheck_OwnRefChangeAllowedMergeSucceeds(t *testing.T) {
	requireGit(t)
	setTestHostGitRoot(t)
	isolateCoreHygieneEnv(t)
	ResetW2Guards()
	t.Cleanup(ResetW2Guards)

	repo := initRepo(t, t.TempDir(), "main")
	fixtureGit(t, repo, "checkout", "-b", "req/target")
	fixtureGit(t, repo, "branch", "task/t1", "main")
	fixtureGit(t, repo, "checkout", "req/target")

	ctx := context.Background()
	sink := sandbox.NewMemoryAuditSink()
	guard, err := StartW2Attempt(ctx, repo, w2CoreTask("t1"), sink)
	if err != nil || guard == nil {
		t.Fatalf("StartW2Attempt: guard=%v err=%v", guard, err)
	}
	// 本任务 ref 变化允许：在 task/t1 上提交新文件。
	fixtureGit(t, repo, "checkout", "task/t1")
	if err := os.WriteFile(filepath.Join(repo, "own.txt"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, repo, "add", "own.txt")
	fixtureGit(t, repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-m", "own change")
	fixtureGit(t, repo, "checkout", "req/target")

	res, err := MergeTaskBranch(ctx, repo, "task/t1", "req/target")
	if err != nil || res == nil || !res.Merged {
		t.Fatalf("own ref change merge should succeed: res=%+v err=%v", res, err)
	}
	if _, statErr := os.Stat(filepath.Join(repo, "own.txt")); statErr != nil {
		t.Fatalf("merged task content missing: %v", statErr)
	}
	if frozen, _ := guard.Frozen(); frozen {
		t.Fatal("own ref change must not freeze guard")
	}
}

func stringsTrim(s string) string {
	return strings.TrimSpace(s)
}
