package sandbox

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func w2RequireGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
}

func w2Git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("w2 fixture git %v in %s: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func newW2RepoWithTwoCommits(t *testing.T) (repo, c1, c2 string) {
	t.Helper()
	dir := t.TempDir()
	global := filepath.Join(dir, "global.gitconfig")
	system := filepath.Join(dir, "system.gitconfig")
	if err := os.WriteFile(global, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(system, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_CONFIG_SYSTEM", system)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "0")

	repo = filepath.Join(dir, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	w2Git(t, repo, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}
	w2Git(t, repo, "add", "a.txt")
	w2Git(t, repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-m", "c1")
	c1 = w2Git(t, repo, "rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("two"), 0o644); err != nil {
		t.Fatal(err)
	}
	w2Git(t, repo, "add", "a.txt")
	w2Git(t, repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-m", "c2")
	c2 = w2Git(t, repo, "rev-parse", "HEAD")
	return repo, c1, c2
}

func TestW2_SnapshotCoverageAndPolicyDeclaration(t *testing.T) {
	w2RequireGit(t)
	repo, _, _ := newW2RepoWithTwoCommits(t)
	w2Git(t, repo, "branch", "task/t1", "main")
	w2Git(t, repo, "branch", "task/t2", "main")
	w2Git(t, repo, "branch", "feature/x", "main")

	snap, err := SnapshotTaskRefs(context.Background(), repo)
	if err != nil {
		t.Fatalf("SnapshotTaskRefs: %v", err)
	}
	if _, ok := snap["refs/heads/task/t1"]; !ok {
		t.Fatalf("snapshot missing own task ref: %+v", snap)
	}
	if _, ok := snap["refs/heads/task/t2"]; !ok {
		t.Fatalf("snapshot missing other task ref: %+v", snap)
	}
	for _, ref := range []string{"refs/heads/task/t1", "refs/heads/task/t2"} {
		if len(snap[ref]) != 40 {
			t.Fatalf("snapshot oid for %s invalid: %q", ref, snap[ref])
		}
	}
	if _, ok := snap["refs/heads/main"]; ok {
		t.Fatalf("snapshot must only cover refs/heads/task/**: %+v", snap)
	}
	if _, ok := snap["refs/heads/feature/x"]; ok {
		t.Fatalf("snapshot must not include non-task ref: %+v", snap)
	}

	policy := DefaultW2Policy()
	if policy.Enforcement != W2EnforcementBestEffort || policy.Detection != W2DetectionEnabled ||
		policy.Guarantee != W2GuaranteeNotProvided || policy.GitLayout != W2GitLayoutC {
		t.Fatalf("policy declaration=%+v", policy)
	}
	if !strings.Contains(policy.ResidualRisk, "objects") || !strings.Contains(policy.ResidualRisk, "not a W2 proof") {
		t.Fatalf("residual risk must document layout C shared objects and not treat serial as proof: %q", policy.ResidualRisk)
	}

	sink := NewMemoryAuditSink()
	guard, err := NewW2Guard(context.Background(), W2GuardOptions{
		RepoPath: repo, TaskID: "t1", Attempt: 1, Sink: sink,
	})
	if err != nil {
		t.Fatalf("NewW2Guard: %v", err)
	}
	if got := guard.Snapshot(); len(got) != 2 {
		t.Fatalf("guard snapshot=%+v, want 2 task refs", got)
	}
	events := sink.Events()
	if len(events) != 1 || events[0].EventType != "w2_snapshot" {
		t.Fatalf("snapshot audit events=%+v, want single w2_snapshot", events)
	}
	if events[0].Source.IsAuthoritativeOS() || events[0].Source != "tool_best_effort" {
		t.Fatalf("w2 audit source must be tool_best_effort (not authoritative OS): %+v", events[0].Source)
	}
	if events[0].Enforcement != W2EnforcementBestEffort || events[0].Guarantee != W2GuaranteeNotProvided {
		t.Fatalf("audit event missing best_effort/no-guarantee declaration: %+v", events[0])
	}
}

func TestW2_OwnRefChangeAllowedForeignRefChangeFreezes(t *testing.T) {
	w2RequireGit(t)
	repo, c1, c2 := newW2RepoWithTwoCommits(t)
	w2Git(t, repo, "branch", "task/t1", c1)
	w2Git(t, repo, "branch", "task/t2", c1)

	sink := NewMemoryAuditSink()
	guard, err := NewW2Guard(context.Background(), W2GuardOptions{
		RepoPath: repo, TaskID: "t1", Attempt: 1, Sink: sink,
	})
	if err != nil {
		t.Fatalf("NewW2Guard: %v", err)
	}
	// 本任务 ref 变化允许（不触发冻结）。
	w2Git(t, repo, "update-ref", "refs/heads/task/t1", c2)
	if err := guard.Check(context.Background()); err != nil {
		t.Fatalf("own ref change must be allowed: %v", err)
	}
	if frozen, _ := guard.Frozen(); frozen {
		t.Fatal("own ref change must not freeze guard")
	}
	// 非本任务 ref 变化 ⇒ 冻结并返回结构化错误。
	w2Git(t, repo, "update-ref", "refs/heads/task/t2", c2)
	err = guard.Check(context.Background())
	var werr *W2Error
	if !errors.As(err, &werr) {
		t.Fatalf("foreign ref change err=%v, want *W2Error", err)
	}
	if werr.Code != W2CodeForeignRefChanged || !werr.Frozen || werr.Phase != W2PhasePeriodic {
		t.Fatalf("violation error=%+v", werr)
	}
	if len(werr.Violations) != 1 || werr.Violations[0].Ref != "refs/heads/task/t2" ||
		werr.Violations[0].Change != "updated" || werr.Violations[0].Before != c1 || werr.Violations[0].After != c2 {
		t.Fatalf("violations=%+v", werr.Violations)
	}
	if werr.Policy.Enforcement != W2EnforcementBestEffort || werr.Policy.Detection != W2DetectionEnabled ||
		werr.Policy.Guarantee != W2GuaranteeNotProvided {
		t.Fatalf("error policy declaration=%+v", werr.Policy)
	}
	if frozen, code := guard.Frozen(); !frozen || code != W2CodeForeignRefChanged {
		t.Fatalf("guard frozen=%v code=%q", frozen, code)
	}
	// 独立审计事件（不依赖 reflog）：snapshot + freeze。
	events := sink.Events()
	if len(events) != 2 || events[1].EventType != "w2_freeze" || events[1].Verdict != "deny" ||
		events[1].ReasonCode != W2CodeForeignRefChanged || events[1].Source != "tool_best_effort" {
		t.Fatalf("freeze audit events=%+v", events)
	}

	// 冻结后重试仍拒绝（Check / CheckBeforeMerge 都拒），且不重复写 freeze 审计。
	for _, call := range []func(context.Context) error{guard.Check, guard.CheckBeforeMerge} {
		err := call(context.Background())
		var retry *W2Error
		if !errors.As(err, &retry) || !retry.Frozen || retry.Code != W2CodeForeignRefChanged {
			t.Fatalf("retry after freeze err=%v, want frozen *W2Error", err)
		}
	}
	if len(sink.Events()) != 2 {
		t.Fatalf("frozen retry must not append duplicate freeze events: %+v", sink.Events())
	}
}

func TestW2_NewForeignTaskRefCreatedDetectedAndNewRefIsForeign(t *testing.T) {
	w2RequireGit(t)
	repo, c1, _ := newW2RepoWithTwoCommits(t)
	w2Git(t, repo, "branch", "task/t1", c1)
	guard, err := NewW2Guard(context.Background(), W2GuardOptions{
		RepoPath: repo, TaskID: "t1", Attempt: 1, Sink: NewMemoryAuditSink(),
	})
	if err != nil {
		t.Fatal(err)
	}
	// 新建另一个任务 ref 也算非本任务 ref 变化。
	w2Git(t, repo, "branch", "task/t9", c1)
	err = guard.CheckBeforeMerge(context.Background())
	var werr *W2Error
	if !errors.As(err, &werr) || werr.Code != W2CodeForeignRefChanged || werr.Phase != W2PhasePreMerge {
		t.Fatalf("pre-merge check err=%v, want pre_merge foreign ref violation", err)
	}
	if len(werr.Violations) != 1 || werr.Violations[0].Change != "created" || werr.Violations[0].Ref != "refs/heads/task/t9" {
		t.Fatalf("violations=%+v", werr.Violations)
	}
	// 非 task ref（main/feature）不在 W2 快照范围，变化不触发冻结。
	guard2, err := NewW2Guard(context.Background(), W2GuardOptions{
		RepoPath: repo, TaskID: "t9", Attempt: 1, Sink: NewMemoryAuditSink(),
	})
	if err != nil {
		t.Fatal(err)
	}
	// main 变化（不影响 refs/heads/task/** 中非 t9 的 ref）。
	w2Git(t, repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "--allow-empty", "-m", "main-move")
	if err := guard2.Check(context.Background()); err != nil {
		t.Fatalf("non-task ref change must not be in W2 scope: %v", err)
	}
	// 本任务 ref 删除允许；其他任务 ref 删除检出。
	w2Git(t, repo, "update-ref", "-d", "refs/heads/task/t9")
	if err := guard2.Check(context.Background()); err != nil {
		t.Fatalf("own ref deletion must be ignored: %v", err)
	}
	w2Git(t, repo, "update-ref", "-d", "refs/heads/task/t1")
	err = guard2.Check(context.Background())
	var deleted *W2Error
	if !errors.As(err, &deleted) || len(deleted.Violations) != 1 ||
		deleted.Violations[0].Change != "deleted" || deleted.Violations[0].Ref != "refs/heads/task/t1" {
		t.Fatalf("foreign ref deletion err=%v, want deleted violation", err)
	}
}

func TestW2_CheckFailureFailClosedAndSnapshotFailure(t *testing.T) {
	fl := &stubW2Lister{err: errors.New("lister down")}
	_, err := NewW2Guard(context.Background(), W2GuardOptions{
		RepoPath: "unused", TaskID: "t1", Attempt: 1, Lister: fl,
	})
	var werr *W2Error
	if !errors.As(err, &werr) || werr.Code != W2CodeSnapshotFailed || werr.Code == W2CodeFrozen {
		t.Fatalf("snapshot failure err=%v, want *W2Error snapshot_failed", err)
	}
	// 快照成功后 lister 失败：检查 fail-closed 冻结，重试仍拒绝。
	fl2 := &stubW2Lister{snap: RefSnapshot{"refs/heads/task/t1": "abc"}}
	sink := NewMemoryAuditSink()
	guard, err := NewW2Guard(context.Background(), W2GuardOptions{
		RepoPath: "repo", TaskID: "t1", Attempt: 1, Lister: fl2, Sink: sink,
	})
	if err != nil {
		t.Fatal(err)
	}
	fl2.err = errors.New("lister down")
	err = guard.Check(context.Background())
	if !errors.As(err, &werr) || werr.Code != W2CodeCheckFailed || !werr.Frozen {
		t.Fatalf("check failure err=%v, want frozen check_failed", err)
	}
	if frozen, _ := guard.Frozen(); !frozen {
		t.Fatal("check failure must freeze guard")
	}
	if err := guard.CheckBeforeMerge(context.Background()); !errors.As(err, &werr) || !werr.Frozen {
		t.Fatalf("frozen retry after check failure err=%v", err)
	}
}

type stubW2Lister struct {
	snap  RefSnapshot
	err   error
	calls int
}

func (s *stubW2Lister) ListTaskRefs(ctx context.Context, repoPath string) (RefSnapshot, error) {
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	return s.snap.Clone(), nil
}
