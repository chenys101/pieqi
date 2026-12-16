package sandbox

import (
	"context"
	"testing"
	"time"

	"github.com/chenys101/pieqi/sandboxd/drill"
	"github.com/chenys101/pieqi/sandboxd/lifecycle"
	"github.com/chenys101/pieqi/sandboxd/version"
	"pieqi/internal/model"
)

func TestReaper_ReconcileReclaimsOrphanLeasesAndRetiresAttempts(t *testing.T) {
	ctx := context.Background()
	fake := NewFakeACLBackend()
	for _, p := range []string{"attempt:t-active:1", "attempt:t-old:1", "attempt:t-old:2", "host:admin"} {
		if err := fake.GrantWrite(p, "C:/repo/a.go"); err != nil {
			t.Fatal(err)
		}
	}
	lm := NewMemoryLeaseManager(nil)
	for _, g := range []LeaseGrant{
		m24Grant("l-active", "t-active", 1, "C:/repo/active.go", OperationWrite),
		m24Grant("l-old1", "t-old", 1, "C:/repo/old1.go", OperationWrite),
		m24Grant("l-old2", "t-old", 2, "C:/repo/a.go", OperationWrite),
	} {
		if _, err := lm.Grant(g); err != nil {
			t.Fatal(err)
		}
	}
	// 仅有 manager 租约、没有后端 ACL principal 的孤儿租约（崩溃残留）。
	if _, err := lm.Grant(m24Grant("l-ghost", "t-ghost", 1, "C:/repo/ghost.go", OperationWrite)); err != nil {
		t.Fatal(err)
	}
	attempts := NewAttemptRegistry()
	for _, id := range []AttemptIdentity{
		NewAttemptIdentity("t-active", "t-active", 1),
		NewAttemptIdentity("t-old", "t-old", 1),
		NewAttemptIdentity("t-old", "t-old", 2),
	} {
		if err := attempts.Activate(id); err != nil {
			t.Fatal(err)
		}
	}
	r := NewReaper(fake, lm)
	r.Attempts = attempts
	active := []ActiveAttempt{{TaskID: "t-active", Attempt: 1}}
	res, err := r.Reconcile(ctx, active)
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if res.Count != 3 || len(res.Reclaimed) != 3 {
		t.Fatalf("reconcile result=%+v, want reclaim old1/old2/ghost", res)
	}
	if !fake.HasPrincipal("attempt:t-active:1") || !fake.HasPrincipal("host:admin") {
		t.Fatal("reconcile removed active or non-attempt principal")
	}
	if fake.HasPrincipal("attempt:t-old:1") || fake.HasPrincipal("attempt:t-old:2") {
		t.Fatal("reconcile left orphan ACL principals")
	}
	plan := lm.Plan()
	if len(plan.Grants) != 1 || plan.Grants[0].LeaseID != "l-active" {
		t.Fatalf("reconcile left orphan leases or removed active: %+v", plan.Grants)
	}
	if attempts.IsActive(NewAttemptIdentity("t-old", "t-old", 1)) ||
		attempts.IsActive(NewAttemptIdentity("t-old", "t-old", 2)) {
		t.Fatal("reconcile did not retire orphan attempts")
	}
	if !attempts.IsActive(NewAttemptIdentity("t-active", "t-active", 1)) {
		t.Fatal("reconcile retired active attempt")
	}
	res2, err := r.Reconcile(ctx, active)
	if err != nil || res2.Count != 0 {
		t.Fatalf("repeat reconcile result=%+v err=%v", res2, err)
	}
}

func TestM56Drill_FullFlowWithRealReaperAndMetaVersion(t *testing.T) {
	ctx := context.Background()
	fake := NewFakeACLBackend()
	lm := NewMemoryLeaseManager(nil)
	attempts := NewAttemptRegistry()
	lm.SetAttemptRegistry(attempts)
	reaper := NewReaper(fake, lm)
	reaper.Attempts = attempts

	h, err := drill.New(drill.Config{
		RootDir: t.TempDir(),
		VerifySignature: func(string) (drill.SignatureStatus, error) {
			return drill.SignatureStatus{Signed: true, Publisher: "CN=Pieqi Drill", Hash: "sha256:drill"}, nil
		},
		ExpectedPublisher: "CN=Pieqi Drill",
		ExpectedHash:      "sha256:drill",
		Reconcile: func(ctx context.Context, active []drill.AttemptRef) (drill.ReconcileReport, error) {
			aa := make([]ActiveAttempt, 0, len(active))
			for _, a := range active {
				aa = append(aa, ActiveAttempt{TaskID: a.TaskID, Attempt: a.Attempt})
			}
			res, err := reaper.Reconcile(ctx, aa)
			if err != nil {
				return drill.ReconcileReport{}, err
			}
			return drill.ReconcileReport{
				Reclaimed: res.Reclaimed, Kept: res.Kept,
				ReclaimedSecret: res.ReclaimedSecret, Count: res.Count,
			}, nil
		},
	})
	if err != nil {
		t.Fatalf("drill.New: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })

	if err := h.InstallGuarded(); err != nil {
		t.Fatalf("InstallGuarded: %v", err)
	}
	if err := h.Manager().GrantConsent(lifecycle.ConsentVersion, h.Now()); err != nil {
		t.Fatalf("GrantConsent: %v", err)
	}
	if err := h.Manager().EnableAutostart(ctx, h.DefaultAutostartSpec()); err != nil {
		t.Fatalf("EnableAutostart: %v", err)
	}
	rep, err := h.RunDoctorLive(ctx)
	if err != nil || rep.Health != "healthy" {
		t.Fatalf("doctor health=%s err=%v", rep.Health, err)
	}
	if err := h.StartWithDoctorGate(ctx); err != nil {
		t.Fatalf("StartWithDoctorGate: %v", err)
	}
	oldPID := h.State().PID
	target := lifecycle.VersionInfo{Version: "0.2.0", ContractVersion: version.ContractVersion()}
	if err := h.Manager().Upgrade(ctx, target, time.Second); err != nil {
		t.Fatalf("Upgrade: %v", err)
	}
	if h.Process().Alive(oldPID) || h.State().InstalledVersion != "0.2.0" {
		t.Fatalf("upgrade state=%+v alive=%v", h.State(), h.Process().Alive(oldPID))
	}
	if err := h.Manager().Rollback(ctx, time.Second); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	if err := h.Manager().Repair(ctx); err != nil {
		t.Fatalf("Repair: %v", err)
	}
	if err := h.VerifyVersionConsistency(); err != nil {
		t.Fatalf("VerifyVersionConsistency: %v", err)
	}

	// 任务元数据版本（M5-5）与 drill 生命周期/doctor/contract 版本一致。
	task := &model.Task{Agent: "claude", SandboxMode: model.SandboxModeSandbox}
	meta, err := model.NewTaskMetaVersion(task, model.TaskMetaSourceCreate, h.Now())
	if err != nil {
		t.Fatalf("NewTaskMetaVersion: %v", err)
	}
	snap := h.VersionSnapshot()
	if meta.ContractVersion != snap.ContractVersion ||
		meta.PolicyVersion != snap.PolicyVersion ||
		meta.ParserVersion != snap.ParserVersion ||
		string(meta.Backend) != snap.Backend {
		t.Fatalf("meta=%+v snapshot=%+v mismatch", meta, snap)
	}

	// 崩溃残留：活跃 Attempt 保留，旧 Attempt 的 ACL/租约/Attempt 身份被真实 Reaper 回收。
	for _, p := range []string{"attempt:t-active:1", "attempt:t-old:1", "attempt:t-old:2", "host:admin"} {
		if err := fake.GrantWrite(p, "C:/repo/a.go"); err != nil {
			t.Fatal(err)
		}
	}
	if err := attempts.Activate(NewAttemptIdentity("t-active", "t-active", 1)); err != nil {
		t.Fatal(err)
	}
	if err := attempts.Activate(NewAttemptIdentity("t-old", "t-old", 1)); err != nil {
		t.Fatal(err)
	}
	for _, g := range []LeaseGrant{
		m24Grant("l-active", "t-active", 1, "C:/repo/active.go", OperationWrite),
		m24Grant("l-old1", "t-old", 1, "C:/repo/old1.go", OperationWrite),
	} {
		if _, err := lm.Grant(g); err != nil {
			t.Fatal(err)
		}
	}
	if err := attempts.Activate(NewAttemptIdentity("t-old", "t-old", 2)); err != nil {
		t.Fatal(err)
	}
	if _, err := lm.Grant(m24Grant("l-old2", "t-old", 2, "C:/repo/old2.go", OperationWrite)); err != nil {
		t.Fatal(err)
	}
	rrep, err := h.Reconcile(ctx, []drill.AttemptRef{{TaskID: "t-active", Attempt: 1}})
	if err != nil {
		t.Fatalf("drill Reconcile: %v", err)
	}
	if rrep.Count != 2 {
		t.Fatalf("reconcile count=%d want 2 (%+v)", rrep.Count, rrep)
	}
	if !fake.HasPrincipal("attempt:t-active:1") || !fake.HasPrincipal("host:admin") {
		t.Fatal("real reaper removed active/non-attempt principal")
	}
	if fake.HasPrincipal("attempt:t-old:1") || fake.HasPrincipal("attempt:t-old:2") {
		t.Fatal("real reaper left orphan ACL principals")
	}
	if plan := lm.Plan(); len(plan.Grants) != 1 || plan.Grants[0].LeaseID != "l-active" {
		t.Fatalf("real reaper left orphan leases: %+v", plan.Grants)
	}
	if attempts.IsActive(NewAttemptIdentity("t-old", "t-old", 1)) || attempts.IsActive(NewAttemptIdentity("t-old", "t-old", 2)) {
		t.Fatal("real reaper did not retire orphan attempts")
	}
	if !attempts.IsActive(NewAttemptIdentity("t-active", "t-active", 1)) {
		t.Fatal("real reaper retired active attempt")
	}

	// running 崩溃后重启对账为 stopped（保留同意），之后可重新启动并卸载。
	if err := h.Manager().Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	crashPID := h.State().PID
	h.Process().SetAlive(crashPID, false)
	if err := h.Reopen(); err != nil {
		t.Fatalf("Reopen: %v", err)
	}
	st := h.State()
	if st.State != lifecycle.StateStopped || st.PID != 0 || st.Consent == nil || st.LastError != "stale_pid_recovered" {
		t.Fatalf("after crash state=%+v", st)
	}
	if err := h.Manager().Uninstall(ctx, time.Second); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	if h.State().State != lifecycle.StateNotInstalled || h.PayloadExists() {
		t.Fatalf("after uninstall state=%+v payload=%v", h.State(), h.PayloadExists())
	}
}
