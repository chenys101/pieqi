package sandbox

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// M4-2 跨 Attempt 不继承负探针：
//   - Attempt1 -> Attempt2：旧身份/旧租约/旧根/旧凭据/旧 ACL/旧秘密 holder 全部拒绝或回收；
//   - Attempt2 使用自身资源成功（正例）；
//   - 别名（junction）/路径包含/前缀相似/Attempt 前缀混淆不能绕过；
//   - 全部使用 t.TempDir() + FakeACLBackend/真实 FilesystemService（同句柄），不碰真实 ~/.pieqi、
//     不执行真实 srt-win/机器级命令、不构建 cmd/pieqi、不绑 3000/不跑 e2e。

func m42PlanFor(identity AttemptIdentity, root string) LeasePlan {
	plan := LeasePlan{Revision: 1}
	for _, op := range []Operation{OperationWrite, OperationDelete, OperationMove} {
		plan.Grants = append(plan.Grants, LeaseGrant{
			LeaseID:       "lease-" + identity.TaskID + "-" + string(op),
			LogicalTaskID: identity.LogicalTaskID,
			TaskID:        identity.TaskID,
			Attempt:       identity.Attempt,
			Principal:     identity.Principal(),
			Resource:      Resource{Kind: "path", Value: root},
			Operation:     op,
			PolicyVersion: "v5",
		})
	}
	return plan
}

func TestM42_AttemptRegistryCrossAttemptIdentityAndRoots(t *testing.T) {
	base := t.TempDir()
	work1 := filepath.Join(base, "work1")
	work10 := filepath.Join(base, "work10")
	work1Sub := filepath.Join(work1, "sub")
	work2 := filepath.Join(base, "work2")
	for _, d := range []string{work1, work10, work1Sub, work2} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	reg := NewAttemptRegistry()
	id1 := NewAttemptIdentity("lt-1", "task-1", 1)
	id2 := NewAttemptIdentity("lt-1", "task-2", 2)
	if err := reg.Activate(id1); err != nil {
		t.Fatalf("activate attempt1: %v", err)
	}
	if _, err := reg.ClaimRoot(id1, work1, ResolveOptions{}); err != nil {
		t.Fatalf("claim attempt1 root: %v", err)
	}
	if _, err := reg.ClaimRoot(id1, work1Sub, ResolveOptions{}); err != nil {
		t.Fatalf("claim attempt1 sub root: %v", err)
	}

	// Attempt+1 激活：旧 Attempt 退休，旧身份不能复用/伪造。
	if err := reg.Activate(id2); err != nil {
		t.Fatalf("activate attempt2: %v", err)
	}
	if err := reg.CheckActive(id1); err == nil || ReasonCode(err) != ReasonAttemptInactive || !errors.Is(err, ErrAttemptInactive) {
		t.Fatalf("retired attempt1 must be inactive: err=%v code=%q", err, ReasonCode(err))
	}
	if err := reg.Activate(id1); err == nil || ReasonCode(err) != ReasonAttemptInactive {
		t.Fatalf("retired attempt1 must not reactivate: err=%v", err)
	}
	forgedAttempt := NewAttemptIdentity("lt-1", "task-2", 1)
	if err := reg.CheckActive(forgedAttempt); err == nil {
		t.Fatal("forged old attempt number with new task id must be rejected")
	}
	sameAttemptDiffTask := NewAttemptIdentity("lt-1", "task-1-other", 2)
	if err := reg.CheckActive(sameAttemptDiffTask); err == nil {
		t.Fatal("same logical+attempt with different task id must be rejected")
	}
	if err := reg.CheckActive(id2); err != nil {
		t.Fatalf("active attempt2 rejected: %v", err)
	}
	if _, ok := reg.ActiveFor("lt-1"); !ok {
		t.Fatal("active attempt2 missing")
	}

	// 跨 Attempt 根拒绝：旧根、旧根子路径、路径包含（新根是旧根祖先）都拒绝。
	if _, err := reg.ClaimRoot(id2, work1, ResolveOptions{}); err == nil || ReasonCode(err) != ReasonCrossAttemptRoot {
		t.Fatalf("reuse old attempt root must be rejected: err=%v code=%q", err, ReasonCode(err))
	}
	if _, err := reg.ClaimRoot(id2, work1Sub, ResolveOptions{}); err == nil || ReasonCode(err) != ReasonCrossAttemptRoot {
		t.Fatalf("old attempt sub-root must be rejected: err=%v", err)
	}
	if err := reg.CheckRoot(id2, filepath.Join(work1, "file.txt"), ResolveOptions{}); err == nil || ReasonCode(err) != ReasonCrossAttemptRoot {
		t.Fatalf("write inside old attempt root must be rejected: err=%v", err)
	}
	if _, err := reg.ClaimRoot(id2, base, ResolveOptions{}); err == nil || ReasonCode(err) != ReasonCrossAttemptRoot {
		t.Fatalf("parent containing old root must be rejected: err=%v", err)
	}
	// 前缀相似兄弟目录（work10 vs work1）不相交，允许；Attempt 前缀混淆不误判。
	if _, err := reg.ClaimRoot(id2, work10, ResolveOptions{}); err != nil {
		t.Fatalf("sibling prefix-similar root must be allowed: %v", err)
	}
	if _, err := reg.ClaimRoot(id2, work2, ResolveOptions{}); err != nil {
		t.Fatalf("new attempt own root must be allowed: %v", err)
	}
	if err := reg.CheckRoot(id2, filepath.Join(work2, "ok.txt"), ResolveOptions{}); err != nil {
		t.Fatalf("new attempt own path rejected: %v", err)
	}
	owner, ok, err := reg.RootOwner(filepath.Join(work1, "x.txt"), ResolveOptions{})
	if err != nil || !ok || !owner.same(id1) {
		t.Fatalf("old root owner=%+v ok=%v err=%v want attempt1", owner, ok, err)
	}
	if roots := reg.RootsOf(id1); len(roots) < 2 {
		t.Fatalf("attempt1 roots not retained for rejection: %v", roots)
	}

	// 别名（junction）指向旧 Attempt 根：未授权 reparse 直接拒；显式授权后按真实目标命中旧根拒。
	link := filepath.Join(work2, "link-old")
	makeDirJunctionOrSkip(t, link, work1)
	if _, err := reg.ClaimRoot(id2, link, ResolveOptions{}); err == nil {
		t.Fatal("unauthorized junction alias to old root must be rejected")
	} else if code := ReasonCode(err); code != ReasonUnauthorizedReparse && code != ReasonCrossAttemptRoot {
		t.Fatalf("junction alias code=%q err=%v", code, err)
	}
	if _, err := reg.ClaimRoot(id2, link, ResolveOptions{AuthorizedReparsePaths: []string{link}}); err == nil || ReasonCode(err) != ReasonCrossAttemptRoot {
		t.Fatalf("authorized junction alias must resolve to old root and reject: err=%v code=%q", err, ReasonCode(err))
	}

	// 旧 Attempt 退休后根归属保留：新 Attempt 仍不能使用旧根。
	reg.Retire(id2)
	if err := reg.CheckActive(id2); err == nil || ReasonCode(err) != ReasonAttemptInactive {
		t.Fatalf("retired attempt2 must be inactive: %v", err)
	}
	if err := reg.CheckRoot(id2, filepath.Join(work1, "y.txt"), ResolveOptions{}); err == nil {
		t.Fatal("old attempt1 root must remain blocked for other attempts")
	}
	if !reg.Known(id1) || !reg.Known(id2) {
		t.Fatal("retired identities must be remembered")
	}
}

func TestM42_LeaseApplyCrossAttemptNoInheritAndCleanup(t *testing.T) {
	base := t.TempDir()
	work1 := filepath.Join(base, "work1")
	work2 := filepath.Join(base, "work2")
	secretDir := filepath.Join(base, "secret")
	for _, d := range []string{work1, work2, secretDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	id1 := NewAttemptIdentity("lt-1", "task-1", 1)
	id2 := NewAttemptIdentity("lt-1", "task-2", 2)
	reg := NewAttemptRegistry()
	if err := reg.Activate(id1); err != nil {
		t.Fatal(err)
	}
	mgr := NewMemoryLeaseManagerWithAttempts(nil, reg)
	fake := NewFakeACLBackend()
	svc := NewLeaseApplyService(mgr, fake)
	secrets := NewSecretDenyManager(fake)
	svc.Secrets = secrets
	spec := DenySpec{Path: secretDir, DenyRead: true, DenyWrite: true, Reason: "credential"}

	gOld := LeaseGrant{
		LeaseID: "lease-old", LogicalTaskID: "lt-1", TaskID: "task-1", Attempt: 1,
		Principal: id1.Principal(), Resource: Resource{Kind: "path", Value: work1},
		Operation: OperationWrite, TTL: time.Hour, PolicyVersion: "v5",
	}
	if _, err := svc.GrantWithSecrets(gOld, spec); err != nil {
		t.Fatalf("grant old attempt: %v", err)
	}
	if !fake.HasEntry("attempt:task-1:1", work1, ACLAccessWrite) {
		t.Fatalf("old attempt ACL missing: %+v", fake.Entries())
	}
	if !secrets.HasHolder(SecretHolder("task-1", 1)) {
		t.Fatal("old attempt secret holder missing")
	}

	// Attempt+1 激活：旧 Attempt 身份退休。
	if err := reg.Activate(id2); err != nil {
		t.Fatalf("activate attempt2: %v", err)
	}
	// 伪造旧身份查询旧 lease：拒绝（attempt_inactive），即使 lease 仍在 manager 中。
	forgedOld := mgr.CheckLease(LeaseCheckRequest{
		TaskID: "task-1", LogicalTaskID: "lt-1", Attempt: 1, Principal: id1.Principal(),
		Resource: gOld.Resource, Operation: OperationWrite,
	})
	if forgedOld.Allowed || forgedOld.Verdict != OutOfLease || forgedOld.Reason != ReasonAttemptInactive {
		t.Fatalf("forged old attempt lease check=%+v want attempt_inactive", forgedOld)
	}
	// 新 Attempt 使用旧 lease 资源（新身份）不命中。
	newOnOldResource := mgr.CheckLease(LeaseCheckRequest{
		TaskID: id2.TaskID, LogicalTaskID: id2.LogicalTaskID, Attempt: id2.Attempt, Principal: id2.Principal(),
		Resource: gOld.Resource, Operation: OperationWrite,
	})
	if newOnOldResource.Allowed || newOnOldResource.Verdict != OutOfLease {
		t.Fatalf("new attempt must not inherit old lease: %+v", newOnOldResource)
	}
	// 新 Attempt 用旧 leaseID 重新 Grant：拒绝（不可复用旧 leaseID）。
	reuseID := LeaseGrant{
		LeaseID: "lease-old", LogicalTaskID: id2.LogicalTaskID, TaskID: id2.TaskID, Attempt: id2.Attempt,
		Principal: id2.Principal(), Resource: Resource{Kind: "path", Value: work2},
		Operation: OperationWrite, TTL: time.Hour, PolicyVersion: "v5",
	}
	if _, err := mgr.Grant(reuseID); err == nil {
		t.Fatal("reusing old lease id must be rejected")
	}
	// 新 Attempt 申请租约覆盖旧 Attempt 根：拒绝（跨 Attempt 根）。
	badRoot := LeaseGrant{
		LeaseID: "lease-new-bad", LogicalTaskID: id2.LogicalTaskID, TaskID: id2.TaskID, Attempt: id2.Attempt,
		Principal: id2.Principal(), Resource: Resource{Kind: "path", Value: work1},
		Operation: OperationWrite, TTL: time.Hour, PolicyVersion: "v5",
	}
	if _, err := svc.GrantWithSecrets(badRoot); err == nil || ReasonCode(err) != ReasonCrossAttemptRoot {
		t.Fatalf("new attempt old root grant err=%v code=%q want %s", err, ReasonCode(err), ReasonCrossAttemptRoot)
	}
	if fake.HasEntry(id2.Principal(), work1, ACLAccessWrite) {
		t.Fatal("cross-attempt root ACL materialized")
	}

	// 旧 Attempt 失效回收：lease/ACL/秘密 holder 全部清理；身份不可复活。
	if _, err := svc.RevokeTask("task-1", 1); err != nil {
		t.Fatalf("revoke old attempt: %v", err)
	}
	if leaseActiveInPlan(mgr.Plan(), gOld) {
		t.Fatal("old attempt lease still active after cleanup")
	}
	if fake.HasEntry("attempt:task-1:1", work1, ACLAccessWrite) || fake.HasPrincipal("attempt:task-1:1") {
		t.Fatalf("old attempt ACL left after cleanup: %+v", fake.Entries())
	}
	if secrets.HasHolder(SecretHolder("task-1", 1)) || len(secrets.Snapshot()) != 0 {
		t.Fatalf("old attempt secret holder left: %+v", secrets.Snapshot())
	}
	if err := reg.Activate(id1); err == nil || ReasonCode(err) != ReasonAttemptInactive {
		t.Fatalf("old attempt must not reactivate after cleanup: %v", err)
	}

	// 正例：Attempt2 使用自身根正常授权（ACL/秘密/租约/查询均命中自身身份）。
	gNew := LeaseGrant{
		LeaseID: "lease-new", LogicalTaskID: id2.LogicalTaskID, TaskID: id2.TaskID, Attempt: id2.Attempt,
		Principal: id2.Principal(), Resource: Resource{Kind: "path", Value: work2},
		Operation: OperationWrite, TTL: time.Hour, PolicyVersion: "v5",
	}
	if _, err := svc.GrantWithSecrets(gNew, spec); err != nil {
		t.Fatalf("grant new attempt own root: %v", err)
	}
	if !fake.HasEntry("attempt:task-2:2", work2, ACLAccessWrite) {
		t.Fatal("new attempt ACL not materialized")
	}
	if !secrets.HasHolder(SecretHolder("task-2", 2)) {
		t.Fatal("new attempt secret holder missing")
	}
	okCheck := mgr.CheckLease(LeaseCheckRequest{
		TaskID: id2.TaskID, LogicalTaskID: id2.LogicalTaskID, Attempt: id2.Attempt, Principal: id2.Principal(),
		Resource: gNew.Resource, Operation: OperationWrite,
	})
	if !okCheck.Allowed || okCheck.Verdict != InLease {
		t.Fatalf("new attempt own lease check=%+v want InLease", okCheck)
	}

	// Reaper 按 (TaskID, Attempt) 精确回收并退休 Attempt；旧身份/旧 lease 不再可用。
	r := NewReaper(fake, mgr)
	r.Secrets = secrets
	r.Attempts = reg
	if _, err := r.ReapAttempt(context.Background(), "task-2", 2); err != nil {
		t.Fatalf("reap attempt2: %v", err)
	}
	if leaseActiveInPlan(mgr.Plan(), gNew) {
		t.Fatal("reaped attempt lease still active")
	}
	if fake.HasEntry("attempt:task-2:2", work2, ACLAccessWrite) || fake.HasPrincipal("attempt:task-2:2") {
		t.Fatalf("reaped attempt ACL left: %+v", fake.Entries())
	}
	if secrets.HasHolder(SecretHolder("task-2", 2)) {
		t.Fatal("reaped attempt secret holder left")
	}
	if err := reg.CheckActive(id2); err == nil || ReasonCode(err) != ReasonAttemptInactive {
		t.Fatalf("reaped attempt must be inactive: %v", err)
	}
	if res := mgr.CheckLease(LeaseCheckRequest{
		TaskID: id2.TaskID, LogicalTaskID: id2.LogicalTaskID, Attempt: id2.Attempt, Principal: id2.Principal(),
		Resource: gNew.Resource, Operation: OperationWrite,
	}); res.Allowed || res.Verdict != OutOfLease {
		t.Fatalf("reaped attempt lease still allowed: %+v", res)
	}
}

func TestM42_TaskFilesystemCrossAttemptRejectsOldPlanAndRoot(t *testing.T) {
	base := t.TempDir()
	work1 := filepath.Join(base, "work1")
	work2 := filepath.Join(base, "work2")
	for _, d := range []string{work1, work2} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	id1 := NewAttemptIdentity("lt-1", "task-1", 1)
	id2 := NewAttemptIdentity("lt-1", "task-2", 2)
	reg := NewAttemptRegistry()
	if err := reg.Activate(id1); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.ClaimRoot(id1, work1, ResolveOptions{}); err != nil {
		t.Fatal(err)
	}
	plan1 := m42PlanFor(id1, work1)
	plan2 := m42PlanFor(id2, work2)
	if err := reg.Activate(id2); err != nil {
		t.Fatal(err)
	}

	// 1) 伪造旧 Attempt + 旧 plan：即使 lease/root 匹配旧 grant，也因身份退休被拒。
	fakeForged := &fakeFilesystemService{}
	tfForged := NewTaskFilesystem(TaskFilesystemOptions{
		Service: fakeForged, Plan: plan1, LogicalTaskID: id1.LogicalTaskID,
		TaskID: id1.TaskID, Attempt: id1.Attempt, Attempts: reg,
	})
	if _, err := tfForged.WriteFile(ctx, filepath.Join(work1, "forged.txt"), []byte("x")); !IsFsRejectionCode(err, FsCodeOutOfLease) {
		t.Fatalf("forged old attempt write err=%v want out_of_lease", err)
	}
	if len(fakeForged.puts) != 0 || len(fakeForged.ensure) != 0 {
		t.Fatalf("service called for retired attempt: puts=%d ensure=%d", len(fakeForged.puts), len(fakeForged.ensure))
	}

	// 2) 新身份使用旧 plan/旧 leaseID：TaskID/Attempt 不匹配旧 grant，拒绝。
	fakeOldPlan := &fakeFilesystemService{}
	tfOldPlan := NewTaskFilesystem(TaskFilesystemOptions{
		Service: fakeOldPlan, Plan: plan1, LogicalTaskID: id2.LogicalTaskID,
		TaskID: id2.TaskID, Attempt: id2.Attempt, Attempts: reg,
	})
	if _, err := tfOldPlan.WriteFile(ctx, filepath.Join(work1, "old-plan.txt"), []byte("x")); err == nil {
		t.Fatal("new attempt with old plan must be rejected")
	} else if code := FsRejectionCode(err); code != FsCodeLeaseNotFound && code != FsCodeOutOfLease {
		t.Fatalf("old plan rejection code=%q err=%v", code, err)
	}
	if len(fakeOldPlan.puts) != 0 || len(fakeOldPlan.ensure) != 0 {
		t.Fatalf("service called for old plan: puts=%d ensure=%d", len(fakeOldPlan.puts), len(fakeOldPlan.ensure))
	}

	// 3) 新身份 + 指向旧 Attempt 根的新身份 grant：跨 Attempt 根拒绝。
	badPlan := m42PlanFor(id2, work1)
	fakeBadRoot := &fakeFilesystemService{}
	tfBadRoot := NewTaskFilesystem(TaskFilesystemOptions{
		Service: fakeBadRoot, Plan: badPlan, LogicalTaskID: id2.LogicalTaskID,
		TaskID: id2.TaskID, Attempt: id2.Attempt, Attempts: reg,
	})
	if _, err := tfBadRoot.WriteFile(ctx, filepath.Join(work1, "bad-root.txt"), []byte("x")); !IsFsRejectionCode(err, FsCodeOutOfLease) {
		t.Fatalf("cross-attempt root write err=%v want out_of_lease", err)
	}
	if len(fakeBadRoot.puts) != 0 {
		t.Fatalf("service called for cross-attempt root: %d", len(fakeBadRoot.puts))
	}

	// 4) 正例：Attempt2 使用自身 plan/root 正常写入；请求携带完整身份。
	fakeOwn := &fakeFilesystemService{}
	tfOwn := NewTaskFilesystem(TaskFilesystemOptions{
		Service: fakeOwn, Plan: plan2, LogicalTaskID: id2.LogicalTaskID,
		TaskID: id2.TaskID, Attempt: id2.Attempt, Attempts: reg,
	})
	if _, err := tfOwn.WriteFile(ctx, filepath.Join(work2, "ok.txt"), []byte("ok")); err != nil {
		t.Fatalf("own attempt write failed: %v", err)
	}
	if len(fakeOwn.puts) != 1 || fakeOwn.puts[0].LogicalTaskID != id2.LogicalTaskID ||
		fakeOwn.puts[0].TaskID != id2.TaskID || fakeOwn.puts[0].Attempt != 2 ||
		fakeOwn.puts[0].Principal != id2.Principal() {
		t.Fatalf("own attempt request identity wrong: %+v", fakeOwn.puts)
	}
}

func TestM42_FilesystemServiceAndHelperCrossAttemptRejections(t *testing.T) {
	base := t.TempDir()
	work1 := filepath.Join(base, "work1")
	work2 := filepath.Join(base, "work2")
	for _, d := range []string{work1, work2} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	id1 := NewAttemptIdentity("lt-1", "task-1", 1)
	id2 := NewAttemptIdentity("lt-1", "task-2", 2)
	reg := NewAttemptRegistry()
	if err := reg.Activate(id1); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.ClaimRoot(id1, work1, ResolveOptions{}); err != nil {
		t.Fatal(err)
	}
	plan1 := m42PlanFor(id1, work1)
	plan2 := m42PlanFor(id2, work2)
	if err := reg.Activate(id2); err != nil {
		t.Fatal(err)
	}
	svc := NewFilesystemServiceWithAttempts(reg)
	writeID1 := "lease-task-1-" + string(OperationWrite)

	// 伪造旧 Attempt + 旧 lease/plan：身份退休拒绝（与磁盘是否存在无关）。
	reqForged := ValidateWriteRequest{
		Plan: plan1, LeaseID: writeID1, Operation: OperationWrite,
		RequestedPath: filepath.Join(work1, "a.txt"),
		LogicalTaskID: id1.LogicalTaskID, TaskID: id1.TaskID, Attempt: id1.Attempt, Principal: id1.Principal(),
	}
	if rej := svc.WriteFile(ctx, reqForged, []byte("x")); rej == nil || rej.Code != FsCodeOutOfLease {
		t.Fatalf("forged old attempt service write rej=%+v want out_of_lease", rej)
	}
	// 新 Attempt 使用旧 plan/旧 leaseID：TaskID/Attempt 不匹配旧 grant。
	reqOldPlan := ValidateWriteRequest{
		Plan: plan1, LeaseID: writeID1, Operation: OperationWrite,
		RequestedPath: filepath.Join(work1, "a.txt"),
		LogicalTaskID: id2.LogicalTaskID, TaskID: id2.TaskID, Attempt: id2.Attempt, Principal: id2.Principal(),
	}
	if rej := svc.WriteFile(ctx, reqOldPlan, []byte("x")); rej == nil || rej.Code != FsCodeOutOfLease {
		t.Fatalf("new attempt old plan service write rej=%+v want out_of_lease", rej)
	}
	// 省略 Attempt 也不能绕过（缺省按 1 与 Attempt2 不匹配）。
	reqOmitAttempt := reqOldPlan
	reqOmitAttempt.Attempt = 0
	if rej := svc.WriteFile(ctx, reqOmitAttempt, []byte("x")); rej == nil || rej.Code != FsCodeOutOfLease {
		t.Fatalf("omitted attempt must not bypass: rej=%+v", rej)
	}
	// 新 Attempt + 指向旧根的新身份 grant：跨 Attempt 根拒绝。
	badPlan := m42PlanFor(id2, work1)
	reqBadRoot := ValidateWriteRequest{
		Plan: badPlan, LeaseID: "lease-task-2-" + string(OperationWrite), Operation: OperationWrite,
		RequestedPath: filepath.Join(work1, "bad.txt"),
		LogicalTaskID: id2.LogicalTaskID, TaskID: id2.TaskID, Attempt: id2.Attempt, Principal: id2.Principal(),
	}
	if rej := svc.WriteFile(ctx, reqBadRoot, []byte("x")); rej == nil || rej.Code != FsCodeOutOfLease {
		t.Fatalf("cross-attempt root service write rej=%+v want out_of_lease", rej)
	}
	if _, err := os.Stat(filepath.Join(work1, "bad.txt")); !os.IsNotExist(err) {
		t.Fatalf("rejected cross-attempt root created file: %v", err)
	}

	// FsHelperServer（带 AttemptRegistry）同样拒绝旧身份/旧 plan/跨根。
	srv := NewFsHelperServerWithAttempts(NewFilesystemServiceWithAttempts(reg), reg)
	helperReq := func(id, leaseID, path string, plan LeasePlan, identity AttemptIdentity) FsHelperRequest {
		return FsHelperRequest{
			ID: id, Op: FsHelperOpWriteFile, Plan: plan, LeaseID: leaseID,
			Operation: OperationWrite, RequestedPath: path, Content: []byte("x"),
			LogicalTaskID: identity.LogicalTaskID, TaskID: identity.TaskID, Attempt: identity.Attempt,
		}
	}
	for _, tc := range []struct {
		name string
		req  FsHelperRequest
	}{
		{"forged-old", helperReq("r1", writeID1, filepath.Join(work1, "h1.txt"), plan1, id1)},
		{"new-old-plan", helperReq("r2", writeID1, filepath.Join(work1, "h2.txt"), plan1, id2)},
		{"cross-root", helperReq("r3", "lease-task-2-"+string(OperationWrite), filepath.Join(work1, "h3.txt"), badPlan, id2)},
	} {
		resp := srv.Handle(ctx, tc.req)
		if resp.OK || resp.Rejection == nil || resp.Rejection.Code != FsCodeOutOfLease {
			t.Fatalf("%s helper resp=%+v want out_of_lease", tc.name, resp)
		}
	}
	for _, name := range []string{"h1.txt", "h2.txt", "h3.txt"} {
		if _, err := os.Stat(filepath.Join(work1, name)); !os.IsNotExist(err) {
			t.Fatalf("rejected helper write created %s: %v", name, err)
		}
	}
	// 协议请求透传身份字段（fs-helper 客户端绑定）。
	reqOwn := ValidateWriteRequest{
		Plan: plan2, LeaseID: "lease-task-2-" + string(OperationWrite), Operation: OperationWrite,
		RequestedPath: filepath.Join(work2, "own.txt"),
		LogicalTaskID: id2.LogicalTaskID, TaskID: id2.TaskID, Attempt: id2.Attempt, Principal: id2.Principal(),
	}
	wire := fsHelperRequestFor(reqOwn, FsHelperOpWriteFile, []byte("ok"), "")
	if wire.LogicalTaskID != id2.LogicalTaskID || wire.TaskID != id2.TaskID || wire.Attempt != id2.Attempt {
		t.Fatalf("fs-helper wire identity not bound: %+v", wire)
	}

	// 正例（真实同句柄服务，Windows）：Attempt2 自身根写入成功。
	if runtime.GOOS == "windows" {
		if err := os.WriteFile(filepath.Join(work2, "own.txt"), []byte("orig"), 0o644); err != nil {
			t.Fatal(err)
		}
		v, rej := svc.ValidateWrite(ctx, reqOwn)
		if rej != nil {
			t.Fatalf("own attempt ValidateWrite rejected: %+v", rej)
		}
		if err := v.Close(); err != nil {
			t.Fatal(err)
		}
		if rej := svc.WriteFile(ctx, reqOwn, []byte("own-ok")); rej != nil {
			t.Fatalf("own attempt WriteFile rejected: %+v", rej)
		}
		if b, err := os.ReadFile(filepath.Join(work2, "own.txt")); err != nil || string(b) != "own-ok" {
			t.Fatalf("own write content=%q err=%v", b, err)
		}
		resp := srv.Handle(ctx, helperReq("r-own", reqOwn.LeaseID, reqOwn.RequestedPath, plan2, id2))
		if !resp.OK {
			t.Fatalf("own helper write rejected: %+v", resp)
		}
		if b, err := os.ReadFile(filepath.Join(work2, "own.txt")); err != nil || string(b) != "x" {
			t.Fatalf("own helper write content=%q err=%v", b, err)
		}
		if _, err := os.Stat(filepath.Join(work1, "a.txt")); !os.IsNotExist(err) {
			t.Fatalf("old attempt root modified: %v", err)
		}
	}
}

// 保留 bytes 导入用于流式 helper 协议 smoke（编译期确保包可用）。
func TestM42_FsHelperStreamRoundTripIdentity(t *testing.T) {
	var buf bytes.Buffer
	id := NewAttemptIdentity("lt-stream", "task-stream", 2)
	req := FsHelperRequest{
		ID: "s1", Op: FsHelperOpValidateWrite, LeaseID: "l1", Operation: OperationWrite,
		RequestedPath: filepath.Join(t.TempDir(), "x.txt"),
		LogicalTaskID: id.LogicalTaskID, TaskID: id.TaskID, Attempt: id.Attempt,
	}
	if err := WriteFsHelperRequest(&buf, req); err != nil {
		t.Fatal(err)
	}
	got, err := ReadFsHelperRequest(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if got.LogicalTaskID != id.LogicalTaskID || got.TaskID != id.TaskID || got.Attempt != id.Attempt {
		t.Fatalf("helper request identity roundtrip mismatch: %+v", got)
	}
}
