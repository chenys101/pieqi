package core

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"pieqi/internal/model"
)

func TestInspectAndMergeRequirementBranch(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	repo := initRepo(t, testTempDir(t), "main")
	mustGit(t, repo, "checkout", "-b", "task/x")
	if err := os.WriteFile(filepath.Join(repo, "feat.txt"), []byte("f"), 0644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "add", "feat.txt")
	mustGit(t, repo, "-c", "user.email=t@t.com", "-c", "user.name=t", "commit", "-m", "feat")
	mustGit(t, repo, "checkout", "main")

	st := InspectRequirementGit(context.Background(), repo, "task/x")
	if st.Error != "" || !st.BranchExists || st.Merged || st.Ahead != 1 || st.Base != "main" || !st.OnBase {
		t.Fatalf("status=%+v", st)
	}
	if !strings.Contains(st.Note, "领先") {
		t.Fatalf("note=%q", st.Note)
	}

	res, err := MergeRequirementBranch(context.Background(), repo, "task/x")
	if err != nil {
		t.Fatal(err)
	}
	if !res.Merged || res.Commit == "" {
		t.Fatalf("result=%+v", res)
	}
	st = InspectRequirementGit(context.Background(), repo, "task/x")
	if !st.Merged || st.Ahead != 0 || st.Behind != 0 {
		t.Fatalf("after merge: %+v", st)
	}

	// 幂等：已合入不是错误，也不重复造 merge 提交。
	res2, err := MergeRequirementBranch(context.Background(), repo, "task/x")
	if err != nil {
		t.Fatal(err)
	}
	if !res2.Merged || !res2.AlreadyMerged {
		t.Fatalf("second merge=%+v", res2)
	}
}

func TestMergeRequirementBranch_RefusesDirtyAndWrongBranch(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	repo := initRepo(t, testTempDir(t), "main")
	mustGit(t, repo, "checkout", "-b", "task/y")
	if err := os.WriteFile(filepath.Join(repo, "y.txt"), []byte("y"), 0644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "add", "y.txt")
	mustGit(t, repo, "-c", "user.email=t@t.com", "-c", "user.name=t", "commit", "-m", "y")

	// 不在基线：不替人切分支。
	res, err := MergeRequirementBranch(context.Background(), repo, "task/y")
	if err != nil {
		t.Fatal(err)
	}
	if res.Merged || !strings.Contains(res.Message, "先切到") {
		t.Fatalf("wrong-branch result=%+v", res)
	}

	mustGit(t, repo, "checkout", "main")
	// 脏工作区：合并在别人的未提交改动上，失败原因会指向错误的地方。
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("dirty"), 0644); err != nil {
		t.Fatal(err)
	}
	res, err = MergeRequirementBranch(context.Background(), repo, "task/y")
	if err != nil {
		t.Fatal(err)
	}
	if res.Merged || !strings.Contains(res.Message, "未提交") {
		t.Fatalf("dirty result=%+v", res)
	}
}

func TestReapRequirementWorktrees_Guards(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	repo := initRepo(t, testTempDir(t), "main")
	mustGit(t, repo, "checkout", "-b", "req/z")
	if err := os.WriteFile(filepath.Join(repo, "z.txt"), []byte("z"), 0644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "add", "z.txt")
	mustGit(t, repo, "-c", "user.email=t@t.com", "-c", "user.name=t", "commit", "-m", "z")

	wt := filepath.Join(repo, ".worktrees", "t1")
	mustGit(t, repo, "worktree", "add", "-b", "task/t1", wt, "req/z")
	if err := os.WriteFile(filepath.Join(wt, "w.txt"), []byte("w"), 0644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, wt, "add", "w.txt")
	mustGit(t, wt, "-c", "user.email=t@t.com", "-c", "user.name=t", "commit", "-m", "w")

	tasks := []*model.Task{{
		ID: "t1", Title: "one", Status: model.TaskCompleted,
		WorktreePath: wt, RequirementID: "r1",
	}}

	// 分支有未合入提交 ⇒ 不能删。
	res := ReapRequirementWorktrees(context.Background(), repo, tasks, "req/z", false)
	if len(res.Items) != 1 || res.Items[0].Action != "skipped" ||
		!strings.Contains(res.Items[0].Reason, "未合入") {
		t.Fatalf("unmerged: %+v", res)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Fatal("worktree should still exist")
	}

	mustGit(t, repo, "checkout", "req/z")
	mustGit(t, repo, "merge", "--no-ff", "--no-edit", "task/t1")

	// 干跑：只出清单。
	res = ReapRequirementWorktrees(context.Background(), repo, tasks, "req/z", true)
	if len(res.Items) != 1 || res.Items[0].Action != "would_remove" || res.Removed != 0 {
		t.Fatalf("dry: %+v", res)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Fatal("dry run must not delete")
	}

	// 真删。
	res = ReapRequirementWorktrees(context.Background(), repo, tasks, "req/z", false)
	if len(res.Items) != 1 || res.Items[0].Action != "removed" || res.Removed != 1 {
		t.Fatalf("reap: %+v", res)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Fatalf("worktree should be gone: %v", err)
	}
	if gitRefExists(context.Background(), repo, "task/t1") {
		t.Fatal("branch should be deleted")
	}
	// 幂等：再跑一次不该报错，也不该重复计数。
	res = ReapRequirementWorktrees(context.Background(), repo, tasks, "req/z", false)
	if res.Removed != 0 {
		t.Fatalf("second reap: %+v", res)
	}
}

func TestReapRequirementWorktrees_SkipsDirty(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	repo := initRepo(t, testTempDir(t), "main")
	wt := filepath.Join(repo, ".worktrees", "t2")
	mustGit(t, repo, "worktree", "add", "-b", "task/t2", wt, "main")
	if err := os.WriteFile(filepath.Join(wt, "README.md"), []byte("uncommitted"), 0644); err != nil {
		t.Fatal(err)
	}
	tasks := []*model.Task{{ID: "t2", Status: model.TaskCompleted, WorktreePath: wt}}
	res := ReapRequirementWorktrees(context.Background(), repo, tasks, "main", false)
	if len(res.Items) != 1 || res.Items[0].Action != "skipped" ||
		!strings.Contains(res.Items[0].Reason, "未提交") {
		t.Fatalf("dirty: %+v", res)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Fatal("dirty worktree must survive")
	}
}

func TestHumanVerifyBatch_WritesEvidenceAndOneEvent(t *testing.T) {
	ts := newTestTaskStore(t)
	rs := NewRequirementStore(ts.Backend())
	rs.SetTaskStore(ts)
	req, err := rs.Create(&model.Requirement{
		Title:       "batch",
		ProjectPath: testTempDir(t),
		Acceptance: []model.AcceptanceItem{
			{ID: "AC-1.1", Text: "works", Verifiable: true},
			{ID: "AC-1.2", Text: "breaks", Verifiable: true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := rs.HumanVerifyBatch(req.ID, []HumanVerifyItem{
		{AC: "AC-1.1", Pass: true, Detail: "手工跑了一遍导出，文件对得上"},
		{AC: "AC-1.2", Pass: false, Detail: "空表导出报 panic"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Acceptance[0].HumanResult != "pass" || !strings.Contains(got.Acceptance[0].EvidenceRef, "人验：") {
		t.Fatalf("ac1=%+v", got.Acceptance[0])
	}
	if got.Acceptance[1].HumanResult != "fail" {
		t.Fatalf("ac2=%+v", got.Acceptance[1])
	}
	// fail 要开 Issue，且挂到这条 AC 上（否则修完也不知道在修哪条）。
	if len(got.Issues) != 1 || got.Issues[0].CoversAC[0] != "AC-1.2" {
		t.Fatalf("issues=%+v", got.Issues)
	}
	n := 0
	for _, ev := range got.Events {
		if strings.HasPrefix(ev.Text, "human verify ") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("want 1 summary event, got %d: %+v", n, got.Events)
	}
	if _, err := rs.HumanVerifyBatch(req.ID, []HumanVerifyItem{{AC: "AC-9.9", Pass: true}}); err == nil {
		t.Fatal("unknown ac should fail")
	}
}
