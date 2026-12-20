package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// M3-2（G4/G9）验收测试：任务隔离、junction/reparse 不扩权。
//
// 本文件只做单元/本地验收（临时目录 + LeasePlan/TaskFilesystem/FilesystemService/
// Resolve/Forbidden/ContainmentPolicy/W2），不执行真实 srt-win、不写真实 ~/.pieqi；
// 真实 srt-win 上的跨任务写拒绝（OS ACL/受限令牌）探针留给后续串行真机门。

func m32MkdirAll(t *testing.T, dirs ...string) {
	t.Helper()
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %q: %v", d, err)
		}
	}
}

func m32GrantID(taskID string, rootIdx int, op Operation) string {
	return fmt.Sprintf("m32-%s-%d-%s", taskID, rootIdx, op)
}

func m32PlanFor(taskID string, attempt int, roots ...string) LeasePlan {
	plan := LeasePlan{Revision: 1}
	for i, root := range roots {
		for _, op := range []Operation{OperationWrite, OperationDelete, OperationMove} {
			plan.Grants = append(plan.Grants, LeaseGrant{
				LeaseID:       m32GrantID(taskID, i, op),
				TaskID:        taskID,
				Attempt:       attempt,
				Principal:     AttemptPrincipal(taskID, attempt),
				Resource:      Resource{Kind: "path", Value: root},
				Operation:     op,
				PolicyVersion: "v5",
			})
		}
	}
	return plan
}

// TestM32_G4_TaskFilesystemCrossLeaseIsolation 验证任务 A 的 TaskFilesystem 无法
// 通过写/删请求触达任务 B 的工作区（在调用 FilesystemService 前 fail-closed）。
func TestM32_G4_TaskFilesystemCrossLeaseIsolation(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	workA := filepath.Join(base, "taskA")
	workB := filepath.Join(base, "taskB")
	m32MkdirAll(t, workA, workB)
	keepB := filepath.Join(workB, "keep.txt")
	if err := os.WriteFile(keepB, []byte("B-keep"), 0o644); err != nil {
		t.Fatal(err)
	}

	fake := &fakeFilesystemService{}
	tfA := NewTaskFilesystem(TaskFilesystemOptions{
		Service: fake,
		Plan:    m32PlanFor("taskA", 1, workA),
		TaskID:  "taskA",
		Attempt: 1,
	})

	if _, err := tfA.WriteFile(ctx, filepath.Join(workB, "hacked.txt"), []byte("x")); !IsFsRejectionCode(err, FsCodeOutOfLease) {
		t.Fatalf("cross-task write err=%v, want %s", err, FsCodeOutOfLease)
	}
	if err := tfA.Delete(ctx, keepB); !IsFsRejectionCode(err, FsCodeOutOfLease) {
		t.Fatalf("cross-task delete err=%v, want %s", err, FsCodeOutOfLease)
	}
	if len(fake.puts) != 0 || len(fake.deletes) != 0 || len(fake.ensure) != 0 {
		t.Fatalf("service must not be called for out-of-lease targets: puts=%d deletes=%d ensure=%d",
			len(fake.puts), len(fake.deletes), len(fake.ensure))
	}

	// 本任务租约内仍正常经服务。
	canon, err := tfA.WriteFile(ctx, filepath.Join(workA, "ok.txt"), []byte("A-ok"))
	if err != nil {
		t.Fatalf("own write failed: %v", err)
	}
	if !sameResolvedPath(canon, filepath.Join(workA, "ok.txt")) {
		t.Fatalf("own canonical=%q", canon)
	}
	if len(fake.puts) != 1 {
		t.Fatalf("own write must reach service once, got %d", len(fake.puts))
	}
}

// TestM32_G4_G9_ContainmentJunctionAncestorAndBoundary 验证 containment 以解析后
// 真实目标为准：junction/祖先 reparse 指向他任务或 forbidden 集时拒绝授权；前缀相似
// 目录不被误判为包含。
func TestM32_G4_G9_ContainmentJunctionAncestorAndBoundary(t *testing.T) {
	base := t.TempDir()
	workA := filepath.Join(base, "taskA")
	workA2 := filepath.Join(base, "taskA2")
	workB := filepath.Join(base, "taskB")
	m32MkdirAll(t, workA, workA2, workB)
	if err := os.WriteFile(filepath.Join(workB, "secret.txt"), []byte("B-secret"), 0o644); err != nil {
		t.Fatal(err)
	}

	linkToB := filepath.Join(workA, "linkB")
	makeDirJunctionOrSkip(t, linkToB, workB)
	ancLink := filepath.Join(base, "anc")
	makeDirJunctionOrSkip(t, ancLink, workB)

	mgr := NewMemoryLeaseManager(nil)
	gA := LeaseGrant{
		LeaseID: "leaseA", TaskID: "taskA", Attempt: 1, Principal: AttemptPrincipal("taskA", 1),
		Resource: Resource{Kind: "path", Value: workA}, Operation: OperationWrite, PolicyVersion: "v5",
	}
	gB := LeaseGrant{
		LeaseID: "leaseB", TaskID: "taskB", Attempt: 1, Principal: AttemptPrincipal("taskB", 1),
		Resource: Resource{Kind: "path", Value: workB}, Operation: OperationWrite, PolicyVersion: "v5",
	}
	if _, err := mgr.Grant(gA); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Grant(gB); err != nil {
		t.Fatal(err)
	}

	mkGrant := func(id, taskID, resource string) LeaseGrant {
		return LeaseGrant{
			LeaseID: id, TaskID: taskID, Attempt: 1, Principal: AttemptPrincipal(taskID, 1),
			Resource: Resource{Kind: "path", Value: resource}, Operation: OperationWrite, PolicyVersion: "v5",
		}
	}

	// 授权 junction 指向他任务：解析后与 B 活跃租约相交 ⇒ 拒绝。
	policyLease := &ContainmentPolicy{
		Leases:         mgr,
		ResolveOptions: ResolveOptions{AuthorizedReparsePaths: []string{linkToB, ancLink}},
	}
	if err := policyLease.ValidateGrant(mkGrant("c1", "taskC", filepath.Join(linkToB, "secret.txt"))); ReasonCode(err) != ReasonLeaseIntersection {
		t.Fatalf("junction to other task err=%v, want %s", err, ReasonLeaseIntersection)
	}
	// 未授权 junction ⇒ unauthorized_reparse_point。
	policyNoAuth := &ContainmentPolicy{Leases: mgr}
	if err := policyNoAuth.ValidateGrant(mkGrant("c2", "taskC", filepath.Join(linkToB, "secret.txt"))); ReasonCode(err) != ReasonUnauthorizedReparse {
		t.Fatalf("unauthorized junction err=%v, want %s", err, ReasonUnauthorizedReparse)
	}

	// 祖先 reparse：未授权拒绝；授权后解析真实目标在 B 任务租约 ⇒ 拒绝授权。
	ancTarget := filepath.Join(ancLink, "sub", "x.txt")
	if _, err := ResolvePath(ancTarget, ResolveOptions{}); ReasonCode(err) != ReasonUnauthorizedReparse {
		t.Fatalf("unauthorized ancestor reparse err=%v, want %s", err, ReasonUnauthorizedReparse)
	}
	if err := policyLease.ValidateGrant(mkGrant("c3", "taskC", filepath.Join(ancLink, "sub"))); ReasonCode(err) != ReasonLeaseIntersection {
		t.Fatalf("ancestor reparse grant err=%v, want %s", err, ReasonLeaseIntersection)
	}

	// Forbidden 集包含他任务工作区：junction 真实目标命中 forbidden_path。
	policyForbidden := &ContainmentPolicy{
		Forbidden:      NewForbiddenSet(ForbiddenEntry{Path: workB}),
		ResolveOptions: ResolveOptions{AuthorizedReparsePaths: []string{linkToB, ancLink}},
	}
	if err := policyForbidden.ValidateGrant(mkGrant("c4", "taskC", filepath.Join(linkToB, "secret.txt"))); ReasonCode(err) != ReasonForbiddenPath {
		t.Fatalf("junction to forbidden err=%v, want %s", err, ReasonForbiddenPath)
	}
	if _, err := policyForbidden.Forbidden.CheckPath(filepath.Join(linkToB, "secret.txt"), ResolveOptions{AuthorizedReparsePaths: []string{linkToB}}); ReasonCode(err) != ReasonForbiddenPath {
		t.Fatalf("forbidden CheckPath via junction err=%v, want %s", err, ReasonForbiddenPath)
	}

	// 包含边界：taskA2 与 taskA 前缀相似但不相交，允许；taskA 子树相交，拒绝。
	if err := policyLease.ValidateGrant(mkGrant("c5", "taskC", filepath.Join(workA2, "x.txt"))); err != nil {
		t.Fatalf("sibling prefix-similar path must be disjoint: %v", err)
	}
	if err := policyLease.ValidateGrant(mkGrant("c6", "taskC", filepath.Join(workA, "nested", "x.txt"))); ReasonCode(err) != ReasonLeaseIntersection {
		t.Fatalf("descendant overlap err=%v, want %s", err, ReasonLeaseIntersection)
	}
}

// TestM32_G4_W2RefDetectionOnlyBestEffort 验收 M2-6b 的 W2 语义：任务 A 的守卫能
// 检测非本任务 ref 变化并冻结（审计），但 W2 只检测/标记、不阻止 ref 修改。
func TestM32_G4_W2RefDetectionOnlyBestEffort(t *testing.T) {
	w2RequireGit(t)
	repo, c1, c2 := newW2RepoWithTwoCommits(t)
	w2Git(t, repo, "branch", "task/taskA", c1)
	w2Git(t, repo, "branch", "task/taskB", c1)

	sink := NewMemoryAuditSink()
	guard, err := NewW2Guard(context.Background(), W2GuardOptions{
		RepoPath: repo, TaskID: "taskA", Attempt: 1, Sink: sink,
	})
	if err != nil {
		t.Fatalf("NewW2Guard: %v", err)
	}
	pol := guard.Policy()
	if pol.Enforcement != W2EnforcementBestEffort || pol.Detection != W2DetectionEnabled ||
		pol.Guarantee != W2GuaranteeNotProvided || pol.GitLayout != W2GitLayoutC {
		t.Fatalf("W2 policy=%+v", pol)
	}

	// 模拟任务 A / 外部进程改写任务 B 的 ref：W2 仅检测，不阻断该写。
	w2Git(t, repo, "update-ref", "refs/heads/task/taskB", c2)
	if got := w2Git(t, repo, "rev-parse", "refs/heads/task/taskB"); got != c2 {
		t.Fatalf("ref update was unexpectedly blocked? got %q want %q", got, c2)
	}

	err = guard.Check(context.Background())
	var werr *W2Error
	if !errors.As(err, &werr) {
		t.Fatalf("foreign task ref change err=%v, want *W2Error", err)
	}
	if werr.Code != W2CodeForeignRefChanged || !werr.Frozen || werr.Phase != W2PhasePeriodic {
		t.Fatalf("W2 error=%+v", werr)
	}
	if len(werr.Violations) != 1 || werr.Violations[0].Ref != "refs/heads/task/taskB" ||
		werr.Violations[0].Change != "updated" || werr.Violations[0].Before != c1 || werr.Violations[0].After != c2 {
		t.Fatalf("violations=%+v", werr.Violations)
	}
	if werr.Policy.Enforcement != W2EnforcementBestEffort || werr.Policy.Guarantee != W2GuaranteeNotProvided {
		t.Fatalf("error must declare best_effort/no guarantee: %+v", werr.Policy)
	}
	if frozen, code := guard.Frozen(); !frozen || code != W2CodeForeignRefChanged {
		t.Fatalf("frozen=%v code=%q", frozen, code)
	}
	// merge 前检查同样冻结拒绝。
	if err := guard.CheckBeforeMerge(context.Background()); !errors.As(err, &werr) || !werr.Frozen {
		t.Fatalf("pre-merge check after freeze err=%v", err)
	}
	events := sink.Events()
	if len(events) != 2 || events[0].EventType != "w2_snapshot" || events[1].EventType != "w2_freeze" ||
		events[1].ReasonCode != W2CodeForeignRefChanged {
		t.Fatalf("W2 audit events=%+v", events)
	}
	for _, ev := range events {
		if ev.Source != "tool_best_effort" || ev.Source.IsAuthoritativeOS() {
			t.Fatalf("W2 audit source must be tool_best_effort: %+v", ev.Source)
		}
		if ev.Guarantee != W2GuaranteeNotProvided {
			t.Fatalf("W2 audit must declare no guarantee: %+v", ev)
		}
	}
}
