package sandbox

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pieqi/internal/model"

	"github.com/chenys101/pieqi/sandboxd/contract"
)

func contractPlanDigestForTest(p contract.LeasePlan) (string, error) {
	return contract.PlanDigest(p)
}

func planTestTask(id string, attempt int, work string) *model.Task {
	return &model.Task{
		ID:            id,
		LogicalTaskID: "lt-" + id,
		Attempt:       attempt,
		SandboxMode:   model.SandboxModeSandbox,
		WorktreePath:  work,
		ProjectPath:   work,
	}
}

func TestPlanLeaseForTask_ValidationAndGeneration(t *testing.T) {
	work := t.TempDir()
	task := planTestTask("t-plan", 1, work)
	emptyPolicy := LeasePlanPolicy{
		SecretDenies: func(*model.Task) ([]DenySpec, error) { return nil, nil },
		TTL:          time.Minute,
		MaxUses:      7,
	}
	plain := &model.Task{ID: "plain", WorktreePath: work}
	if _, _, err := PlanLeaseForTask(plain, emptyPolicy); LeasePlanErrorCode(err) != LeasePlanCodeNotSandbox {
		t.Fatalf("non-sandbox err=%v code=%q", err, LeasePlanErrorCode(err))
	}
	if _, _, err := PlanLeaseForTask(&model.Task{SandboxMode: model.SandboxModeSandbox, WorktreePath: work}, emptyPolicy); LeasePlanErrorCode(err) != LeasePlanCodeTaskInvalid {
		t.Fatalf("missing task id err=%v code=%q", err, LeasePlanErrorCode(err))
	}
	noScope := planTestTask("t-noscope", 1, "")
	if _, _, err := PlanLeaseForTask(noScope, emptyPolicy); LeasePlanErrorCode(err) != LeasePlanCodeScopeMissing {
		t.Fatalf("missing worktree err=%v code=%q", err, LeasePlanErrorCode(err))
	}
	if _, _, err := PlanLeaseForTask(task, LeasePlanPolicy{}); LeasePlanErrorCode(err) != LeasePlanCodeSecretPolicyMissing {
		t.Fatalf("missing secret policy err=%v code=%q", err, LeasePlanErrorCode(err))
	}
	badPolicy := LeasePlanPolicy{SecretDenies: func(*model.Task) ([]DenySpec, error) { return nil, errors.New("policy store down") }}
	if _, _, err := PlanLeaseForTask(task, badPolicy); LeasePlanErrorCode(err) != LeasePlanCodeSecretPolicyFailed {
		t.Fatalf("policy error err=%v code=%q", err, LeasePlanErrorCode(err))
	}
	badTTL := emptyPolicy
	badTTL.TTL = -time.Second
	if _, _, err := PlanLeaseForTask(task, badTTL); LeasePlanErrorCode(err) != LeasePlanCodeInvalidTTLOrMaxUses {
		t.Fatalf("negative ttl err=%v code=%q", err, LeasePlanErrorCode(err))
	}

	plan, specs, err := PlanLeaseForTask(task, emptyPolicy)
	if err != nil {
		t.Fatalf("PlanLeaseForTask: %v", err)
	}
	if len(specs) != 0 || len(plan.Grants) != 3 {
		t.Fatalf("specs=%v grants=%d want 0/3", specs, len(plan.Grants))
	}
	seen := map[string]bool{}
	ops := map[Operation]bool{}
	for _, g := range plan.Grants {
		if g.TaskID != task.ID || g.Attempt != 1 || g.LogicalTaskID != "lt-t-plan" ||
			g.Principal != AttemptPrincipal(task.ID, 1) ||
			g.Resource.Kind != "path" || !sameResolvedPath(g.Resource.Value, work) ||
			g.TTL != time.Minute || g.MaxUses != 7 || g.PolicyVersion != model.SandboxPolicyVersion {
			t.Fatalf("grant wrong: %+v", g)
		}
		if seen[g.LeaseID] {
			t.Fatalf("duplicate lease id %q", g.LeaseID)
		}
		seen[g.LeaseID] = true
		ops[g.Operation] = true
	}
	for _, op := range []Operation{OperationWrite, OperationDelete, OperationMove} {
		if !ops[op] {
			t.Fatalf("missing operation %q in plan: %+v", op, plan.Grants)
		}
	}
	work2 := t.TempDir()
	multi := emptyPolicy
	multi.WriteRoots = func(*model.Task) ([]string, error) { return []string{work, work2, work}, nil }
	plan2, _, err := PlanLeaseForTask(task, multi)
	if err != nil || len(plan2.Grants) != 6 {
		t.Fatalf("multi-root plan grants=%d err=%v want 6", len(plan2.Grants), err)
	}
	if !strings.Contains(plan2.Grants[0].LeaseID, "t-plan") {
		t.Fatalf("lease id should bind task: %q", plan2.Grants[0].LeaseID)
	}
}

func TestPlanLeaseForTask_SecretPolicyPreflightAndHardLinkFailClosed(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	secretDir := filepath.Join(base, "secret")
	if err := os.MkdirAll(secretDir, 0o755); err != nil {
		t.Fatal(err)
	}
	secretFile := filepath.Join(secretDir, "secret.txt")
	if err := os.WriteFile(secretFile, []byte("top-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	task := planTestTask("t-secret", 1, work)
	policy := LeasePlanPolicy{
		SecretDenies: func(*model.Task) ([]DenySpec, error) {
			return []DenySpec{{Path: secretDir, DenyRead: true, DenyWrite: true, Reason: "credential"}}, nil
		},
	}
	plan, specs, err := PlanLeaseForTask(task, policy)
	if err != nil || len(plan.Grants) != 3 || len(specs) != 1 {
		t.Fatalf("plan=%d specs=%d err=%v", len(plan.Grants), len(specs), err)
	}
	badPolicy := LeasePlanPolicy{
		SecretDenies: func(*model.Task) ([]DenySpec, error) {
			return []DenySpec{{Path: secretFile}}, nil
		},
	}
	if _, _, err := PlanLeaseForTask(task, badPolicy); ReasonCode(err) != ReasonInvalidPath {
		t.Fatalf("invalid deny spec err=%v code=%q", err, ReasonCode(err))
	}

	requireWindowsHardLinks(t)
	hard := filepath.Join(base, "hard.txt")
	if err := os.Link(secretFile, hard); err != nil {
		t.Skipf("hardlink unavailable: %v", err)
	}
	hlPolicy := LeasePlanPolicy{
		SecretDenies: func(*model.Task) ([]DenySpec, error) {
			return []DenySpec{{Path: secretFile, DenyRead: true, DenyWrite: true}}, nil
		},
	}
	if _, _, err := PlanLeaseForTask(task, hlPolicy); ReasonCode(err) != ReasonHardLinkDetected {
		t.Fatalf("hardlink plan err=%v code=%q want %s", err, ReasonCode(err), ReasonHardLinkDetected)
	}
}

func TestLeaseApply_MaterializePlanDenyBeforeAllowAtomic(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "work")
	secretDir := filepath.Join(base, "secret")
	for _, d := range []string{work, secretDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(secretDir, "secret.txt"), []byte("s"), 0o600); err != nil {
		t.Fatal(err)
	}
	task := planTestTask("t-mat", 1, work)
	spec := DenySpec{Path: secretDir, DenyRead: true, DenyWrite: true, Reason: "credential"}
	plan, specs, err := PlanLeaseForTask(task, LeasePlanPolicy{
		SecretDenies: func(*model.Task) ([]DenySpec, error) { return []DenySpec{spec}, nil },
	})
	if err != nil {
		t.Fatal(err)
	}

	reg := NewAttemptRegistry()
	if err := reg.Activate(NewAttemptIdentity(task.EffectiveLogicalTaskID(), task.ID, 1)); err != nil {
		t.Fatal(err)
	}
	mgr := NewMemoryLeaseManagerWithAttempts(nil, reg)
	backend := NewFakeACLBackend()
	secrets := NewSecretDenyManager(backend)
	svc := NewLeaseApplyService(mgr, backend)
	svc.Secrets = secrets
	svc.Attempts = reg
	holder := SecretHolder(task.ID, 1)

	rev, err := svc.MaterializePlanWithSecrets(plan, map[string][]DenySpec{holder: specs})
	if err != nil {
		t.Fatalf("materialize: %v", err)
	}
	if rev != 1 || mgr.CurrentRevision() != 1 || svc.AppliedRevision() != 1 {
		t.Fatalf("rev=%d manager=%d applied=%d want 1/1/1", rev, mgr.CurrentRevision(), svc.AppliedRevision())
	}
	if len(mgr.Plan().Grants) != 3 {
		t.Fatalf("plan grants=%+v", mgr.Plan())
	}
	if !secrets.HasHolder(holder) || len(secrets.Snapshot()) == 0 {
		t.Fatalf("secret deny holder not applied: %+v", secrets.Snapshot())
	}
	calls := backend.Calls()
	firstAllow := -1
	lastDeny := -1
	denyCount := 0
	for i, c := range calls {
		switch c.Op {
		case ACLOpGrantDenyRead, ACLOpGrantDenyWrite:
			denyCount++
			lastDeny = i
		case ACLOpGrantWrite:
			if firstAllow < 0 {
				firstAllow = i
			}
		}
	}
	if denyCount < 2 || firstAllow < 0 || lastDeny >= firstAllow {
		t.Fatalf("deny must be applied before allow: calls=%+v", calls)
	}
	rev2, err := svc.MaterializePlanWithSecrets(plan, map[string][]DenySpec{holder: specs})
	if err != nil || rev2 != 1 || mgr.CurrentRevision() != 1 {
		t.Fatalf("idempotent materialize rev=%d err=%v manager=%d", rev2, err, mgr.CurrentRevision())
	}
	planAfter := mgr.Plan()
	if planAfter.Revision != 1 || len(planAfter.Grants) != 3 {
		t.Fatalf("plan after materialize=%+v", planAfter)
	}
}

func TestLeaseApply_MaterializePlanFailClosedRollbackNoRevision(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "work")
	secretDir := filepath.Join(base, "secret")
	for _, d := range []string{work, secretDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(secretDir, "secret.txt"), []byte("s"), 0o600); err != nil {
		t.Fatal(err)
	}
	task := planTestTask("t-fail", 1, work)
	spec := DenySpec{Path: secretDir, DenyRead: true, DenyWrite: true}
	plan, specs, err := PlanLeaseForTask(task, LeasePlanPolicy{
		SecretDenies: func(*model.Task) ([]DenySpec, error) { return []DenySpec{spec}, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	holder := SecretHolder(task.ID, 1)

	reg := NewAttemptRegistry()
	_ = reg.Activate(NewAttemptIdentity(task.EffectiveLogicalTaskID(), task.ID, 1))
	mgr := NewMemoryLeaseManagerWithAttempts(nil, reg)
	backend := NewFakeACLBackend()
	secrets := NewSecretDenyManager(backend)
	svc := NewLeaseApplyService(mgr, backend)
	svc.Secrets = secrets
	svc.Attempts = reg
	backend.SetFailure(func(op, principal, path string) error {
		if op == ACLOpGrantDenyRead {
			return errors.New("deny backend failed token=sk-DENYSECRET1234567890")
		}
		return nil
	})
	if _, err := svc.MaterializePlanWithSecrets(plan, map[string][]DenySpec{holder: specs}); err == nil {
		t.Fatal("deny failure must fail closed")
	}
	if mgr.CurrentRevision() != 0 || len(mgr.Plan().Grants) != 0 || svc.AppliedRevision() != 0 {
		t.Fatalf("revision/plan advanced on deny failure: rev=%d plan=%+v applied=%d", mgr.CurrentRevision(), mgr.Plan(), svc.AppliedRevision())
	}
	if len(secrets.Snapshot()) != 0 || secrets.HasHolder(holder) {
		t.Fatalf("secret state leaked after deny failure: %+v", secrets.Snapshot())
	}
	for _, c := range backend.Calls() {
		if c.Op == ACLOpGrantWrite {
			t.Fatalf("allow ACL applied despite deny failure: %+v", backend.Calls())
		}
	}

	backend2 := NewFakeACLBackend()
	secrets2 := NewSecretDenyManager(backend2)
	svc2 := NewLeaseApplyService(mgr, backend2)
	svc2.Secrets = secrets2
	svc2.Attempts = reg
	backend2.SetFailure(func(op, principal, path string) error {
		if op == ACLOpGrantWrite {
			return errors.New("allow backend failed")
		}
		return nil
	})
	if _, err := svc2.MaterializePlanWithSecrets(plan, map[string][]DenySpec{holder: specs}); err == nil {
		t.Fatal("allow failure must fail closed")
	}
	if mgr.CurrentRevision() != 0 || len(mgr.Plan().Grants) != 0 {
		t.Fatalf("revision/plan advanced on allow failure: rev=%d plan=%+v", mgr.CurrentRevision(), mgr.Plan())
	}
	if len(backend2.Entries()) != 0 || len(secrets2.Snapshot()) != 0 || secrets2.HasHolder(holder) {
		t.Fatalf("partial materialization leaked: entries=%+v secrets=%+v", backend2.Entries(), secrets2.Snapshot())
	}

	backend3 := NewFakeACLBackend()
	secrets3 := NewSecretDenyManager(backend3)
	repo := &memLeaseRepo{}
	pm, err := OpenPersistentLeaseManager(repo, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	preg := NewAttemptRegistry()
	_ = preg.Activate(NewAttemptIdentity(task.EffectiveLogicalTaskID(), task.ID, 1))
	pm.SetAttemptRegistry(preg)
	svc3 := NewLeaseApplyService(pm, backend3)
	svc3.Secrets = secrets3
	svc3.Attempts = preg
	repo.failSave = errors.New("disk full")
	if _, err := svc3.MaterializePlanWithSecrets(plan, map[string][]DenySpec{holder: specs}); err == nil {
		t.Fatal("persist failure must fail closed")
	}
	if pm.CurrentRevision() != 0 || len(pm.Plan().Grants) != 0 || len(backend3.Entries()) != 0 || len(secrets3.Snapshot()) != 0 {
		t.Fatalf("persist failure leaked state: rev=%d plan=%+v entries=%+v secrets=%+v",
			pm.CurrentRevision(), pm.Plan(), backend3.Entries(), secrets3.Snapshot())
	}
}

func TestPersistentLeaseManager_GrantPlanPersistReloadAndDigest(t *testing.T) {
	repo := &memLeaseRepo{}
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	pm, err := OpenPersistentLeaseManager(repo, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	reg := NewAttemptRegistry()
	pm.SetAttemptRegistry(reg)
	task := planTestTask("t-persist", 1, t.TempDir())
	if err := reg.Activate(NewAttemptIdentity(task.EffectiveLogicalTaskID(), task.ID, 1)); err != nil {
		t.Fatal(err)
	}
	plan, _, err := PlanLeaseForTask(task, LeasePlanPolicy{
		SecretDenies: func(*model.Task) ([]DenySpec, error) { return nil, nil },
		TTL:          time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	rev, err := pm.GrantPlan(plan.Grants)
	if err != nil || rev != 1 {
		t.Fatalf("GrantPlan rev=%d err=%v", rev, err)
	}
	rows, savedRev, err := repo.ListSandboxLeases()
	if err != nil || savedRev != 1 || len(rows) != 3 {
		t.Fatalf("repo rows=%d rev=%d err=%v", len(rows), savedRev, err)
	}
	pm2, err := OpenPersistentLeaseManager(repo, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	c1, err := pm.ContractPlan()
	if err != nil {
		t.Fatal(err)
	}
	c2, err := pm2.ContractPlan()
	if err != nil {
		t.Fatal(err)
	}
	if c1.Revision != c2.Revision || len(c2.Grants) != 3 {
		t.Fatalf("contract plan mismatch after reload: %+v vs %+v", c1, c2)
	}
	d1, err := contractPlanDigestForTest(c1)
	if err != nil {
		t.Fatal(err)
	}
	d2, err := contractPlanDigestForTest(c2)
	if err != nil {
		t.Fatal(err)
	}
	if d1 == "" || d1 != d2 {
		t.Fatalf("digest mismatch: %q vs %q", d1, d2)
	}
	rev2, err := pm2.GrantPlan(plan.Grants)
	if err != nil || rev2 != 1 || pm2.CurrentRevision() != 1 {
		t.Fatalf("idempotent GrantPlan rev=%d err=%v current=%d", rev2, err, pm2.CurrentRevision())
	}
	repo.failSave = errors.New("disk full")
	task2 := planTestTask("t-persist2", 1, t.TempDir())
	reg2 := NewAttemptRegistry()
	pm2.SetAttemptRegistry(reg2)
	_ = reg2.Activate(NewAttemptIdentity(task2.EffectiveLogicalTaskID(), task2.ID, 1))
	plan2, _, err := PlanLeaseForTask(task2, LeasePlanPolicy{SecretDenies: func(*model.Task) ([]DenySpec, error) { return nil, nil }})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pm2.GrantPlan(plan2.Grants); err == nil || LeaseStoreErrorCode(err) != LeaseStoreCodePersistFailed {
		t.Fatalf("persist failure err=%v code=%q", err, LeaseStoreErrorCode(err))
	}
	if pm2.CurrentRevision() != 1 || len(pm2.Plan().Grants) != 3 {
		t.Fatalf("state advanced after persist failure: rev=%d plan=%+v", pm2.CurrentRevision(), pm2.Plan())
	}
}

func TestPlanLeaseForTask_ReadRootsGenerateReadOnlyLeaseAndDedup(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "work")
	privateRoot := filepath.Join(base, "private")
	for _, d := range []string{work, privateRoot} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	task := planTestTask("t-read", 1, work)
	policy := LeasePlanPolicy{
		SecretDenies: func(*model.Task) ([]DenySpec, error) { return nil, nil },
		// 重复读根 + 与写根相同的路径：读根去重，且同路径已在写根时不生成 read 租约。
		ReadRoots: func(*model.Task) ([]string, error) {
			return []string{privateRoot, privateRoot, filepath.Join(headOfPath(privateRoot), "private"), work}, nil
		},
	}
	plan, _, err := PlanLeaseForTask(task, policy)
	if err != nil {
		t.Fatalf("PlanLeaseForTask: %v", err)
	}
	var writeRoots, readRoots []string
	for _, g := range plan.Grants {
		switch g.Operation {
		case OperationRead:
			readRoots = append(readRoots, g.Resource.Value)
			wantID := "lease:" + task.ID + ":1:read:" + CanonicalHostPath(privateRoot)
			if g.LeaseID != wantID {
				t.Fatalf("read lease id=%q want %q", g.LeaseID, wantID)
			}
			if g.Principal != AttemptPrincipal(task.ID, 1) || g.LogicalTaskID != "lt-t-read" || g.Attempt != 1 {
				t.Fatalf("read grant binding wrong: %+v", g)
			}
		case OperationWrite, OperationDelete, OperationMove:
			writeRoots = append(writeRoots, g.Resource.Value)
		default:
			t.Fatalf("unexpected operation %q", g.Operation)
		}
	}
	if len(writeRoots) != 3 {
		t.Fatalf("write grants=%v want only worktree x3 (read root must not enter write grants)", writeRoots)
	}
	for _, r := range writeRoots {
		if r != work {
			t.Fatalf("read root leaked into write grant: %q", r)
		}
	}
	if len(readRoots) != 1 || readRoots[0] != CanonicalHostPath(privateRoot) {
		t.Fatalf("read grants=%v want one canonical private root", readRoots)
	}

	badErr := LeasePlanPolicy{
		SecretDenies: func(*model.Task) ([]DenySpec, error) { return nil, nil },
		ReadRoots:    func(*model.Task) ([]string, error) { return nil, errors.New("read roots unavailable") },
	}
	if _, _, err := PlanLeaseForTask(task, badErr); LeasePlanErrorCode(err) != LeasePlanCodeScopeInvalid {
		t.Fatalf("read roots error err=%v code=%q want %s", err, LeasePlanErrorCode(err), LeasePlanCodeScopeInvalid)
	}
	emptyRead := LeasePlanPolicy{
		SecretDenies: func(*model.Task) ([]DenySpec, error) { return nil, nil },
		ReadRoots:    func(*model.Task) ([]string, error) { return []string{"  "}, nil },
	}
	if _, _, err := PlanLeaseForTask(task, emptyRead); LeasePlanErrorCode(err) != LeasePlanCodeScopeMissing {
		t.Fatalf("empty read root err=%v code=%q want %s", err, LeasePlanErrorCode(err), LeasePlanCodeScopeMissing)
	}
	fileRoot := filepath.Join(base, "not-a-dir")
	if err := os.WriteFile(fileRoot, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	fileRead := LeasePlanPolicy{
		SecretDenies: func(*model.Task) ([]DenySpec, error) { return nil, nil },
		ReadRoots:    func(*model.Task) ([]string, error) { return []string{fileRoot}, nil },
	}
	// 精确文件读根（CodeBuddy 宿主三文件）允许：只生成 read grant，不进入写 grant。
	fileReadPlan, _, err := PlanLeaseForTask(task, fileRead)
	if err != nil {
		t.Fatalf("file read root: %v", err)
	}
	fileReadGrants := 0
	for _, g := range fileReadPlan.Grants {
		if g.Operation == OperationRead && strings.EqualFold(filepath.Clean(g.Resource.Value), CanonicalHostPath(fileRoot)) {
			fileReadGrants++
		}
		if g.Operation != OperationRead && strings.EqualFold(filepath.Clean(g.Resource.Value), CanonicalHostPath(fileRoot)) {
			t.Fatalf("file read root leaked into non-read grant: %+v", g)
		}
	}
	if fileReadGrants != 1 {
		t.Fatalf("file read grants=%d want 1", fileReadGrants)
	}
	// 写根仍必须是目录（不能把文件当写根）。
	fileWrite := LeasePlanPolicy{
		SecretDenies: func(*model.Task) ([]DenySpec, error) { return nil, nil },
		WriteRoots:   func(*model.Task) ([]string, error) { return []string{fileRoot}, nil },
	}
	if _, _, err := PlanLeaseForTask(task, fileWrite); LeasePlanErrorCode(err) != LeasePlanCodeScopeInvalid {
		t.Fatalf("file write root err=%v code=%q want %s", err, LeasePlanErrorCode(err), LeasePlanCodeScopeInvalid)
	}
}

func headOfPath(p string) string { return filepath.Dir(p) }

func TestLeaseApply_ReadRootGrantReadAndRevokeRead(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "work")
	privateRoot := filepath.Join(base, "private")
	for _, d := range []string{work, privateRoot} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	task := planTestTask("t-read-apply", 1, work)
	plan, _, err := PlanLeaseForTask(task, LeasePlanPolicy{
		SecretDenies: func(*model.Task) ([]DenySpec, error) { return nil, nil },
		ReadRoots:    func(*model.Task) ([]string, error) { return []string{privateRoot}, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	reg := NewAttemptRegistry()
	if err := reg.Activate(NewAttemptIdentity(task.EffectiveLogicalTaskID(), task.ID, 1)); err != nil {
		t.Fatal(err)
	}
	mgr := NewMemoryLeaseManagerWithAttempts(nil, reg)
	backend := NewFakeACLBackend()
	svc := NewLeaseApplyService(mgr, backend)
	svc.Attempts = reg

	if _, err := svc.MaterializePlanWithSecrets(plan, nil); err != nil {
		t.Fatalf("materialize: %v", err)
	}
	canonPrivate := CanonicalHostPath(privateRoot)
	canonWork := CanonicalHostPath(work)
	grantReadForPrivate, grantWriteForPrivate, grantWriteForWork := false, false, false
	for _, c := range backend.Calls() {
		if c.Op == ACLOpGrantRead && strings.EqualFold(filepath.Clean(c.Path), filepath.Clean(canonPrivate)) {
			grantReadForPrivate = true
		}
		if (c.Op == ACLOpGrantWrite || c.Op == ACLOpGrantRead) && strings.EqualFold(filepath.Clean(c.Path), filepath.Clean(canonPrivate)) && c.Op == ACLOpGrantWrite {
			grantWriteForPrivate = true
		}
		if c.Op == ACLOpGrantWrite && strings.EqualFold(filepath.Clean(c.Path), filepath.Clean(canonWork)) {
			grantWriteForWork = true
		}
	}
	if !grantReadForPrivate {
		t.Fatalf("read root missing GrantRead: calls=%+v", backend.Calls())
	}
	if grantWriteForPrivate {
		t.Fatalf("read root must not get GrantWrite: calls=%+v", backend.Calls())
	}
	if !grantWriteForWork {
		t.Fatalf("write root missing GrantWrite: calls=%+v", backend.Calls())
	}

	if _, err := svc.RevokeTask(task.ID, 1); err != nil {
		t.Fatalf("RevokeTask: %v", err)
	}
	revokeReadForPrivate := false
	for _, c := range backend.Calls() {
		if c.Op == ACLOpRevokeRead && strings.EqualFold(filepath.Clean(c.Path), filepath.Clean(canonPrivate)) {
			revokeReadForPrivate = true
		}
	}
	if !revokeReadForPrivate {
		t.Fatalf("read root missing RevokeRead: calls=%+v", backend.Calls())
	}
	if len(backend.Entries()) != 0 {
		t.Fatalf("ACL entries left after revoke: %+v", backend.Entries())
	}
}
