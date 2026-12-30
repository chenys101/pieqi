package core

import (
	"testing"
	"time"

	"pieqi/internal/model"

	"github.com/chenys101/pieqi/sandboxd/doctor"
)

func TestSandboxAccountLockedGate(t *testing.T) {
	store := newTestTaskStore(t)
	tr := NewTaskRunner(nil, store, nil, NewEventBus(), nil, "", "bypassPermissions", false, "", 0, nil, 0, 0)
	sb := &model.Task{ID: "sb", SandboxMode: model.SandboxModeSandbox}
	plain := &model.Task{ID: "plain"}

	if err := tr.sandboxAccountLockedGate(sb); err != nil {
		t.Fatalf("no lockout recorded: %v", err)
	}
	tr.noteAccountLocked()
	if err := tr.sandboxAccountLockedGate(sb); err == nil {
		t.Fatal("sandbox candidate must be skipped during backoff window")
	}
	if err := tr.sandboxAccountLockedGate(plain); err != nil {
		t.Fatalf("non-sandbox candidate must pass: %v", err)
	}
	tr.accountLockedMu.Lock()
	tr.accountLockedUntil = time.Now().Add(-time.Minute)
	tr.accountLockedMu.Unlock()
	if err := tr.sandboxAccountLockedGate(sb); err != nil {
		t.Fatalf("must pass after window: %v", err)
	}
}

func TestHandleSandboxAccountLocked_RevertsRequirementTicket(t *testing.T) {
	store := newTestTaskStore(t)
	tr := NewTaskRunner(nil, store, nil, NewEventBus(), nil, "", "bypassPermissions", false, "", 0, nil, 0, 0)
	task, err := store.Create(&model.Task{
		ProjectID: "p", Prompt: "x", RequirementID: "req-1",
		SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Update(task.ID, func(tk *model.Task) bool { tk.Status = model.TaskRunning; return true }); err != nil {
		t.Fatal(err)
	}

	lockErr := &SandboxWiringError{Code: SandboxWiringCodeAccountLocked, Detail: "required probe backend.available reason=token_probe_account_locked"}
	if !tr.handleSandboxAccountLocked(task, lockErr) {
		t.Fatal("account_locked error must be handled")
	}
	got, ok := store.Get(task.ID)
	if !ok {
		t.Fatal("task missing after revert")
	}
	if got.Status != model.TaskPlanned {
		t.Fatalf("requirement ticket must revert to planned, got %s", got.Status)
	}
	other := &model.Task{ID: "other", SandboxMode: model.SandboxModeSandbox}
	if tr.sandboxAccountLockedGate(other) == nil {
		t.Fatal("backoff window must be recorded for scheduler")
	}
	if tr.handleSandboxAccountLocked(task, &SandboxWiringError{Code: SandboxWiringCodeDoctorUnhealthy}) {
		t.Fatal("non-lockout codes must not be handled here")
	}
}

func TestDoctorFailureCode_AccountLocked(t *testing.T) {
	rep := doctor.Report{Checks: []doctor.CheckResult{{
		Name: "backend.available", Required: true, Status: doctor.StatusFail,
		ReasonCode: "token_probe_account_locked",
	}}}
	code, detail := doctorFailureCode(rep)
	if code != SandboxWiringCodeAccountLocked {
		t.Fatalf("code=%q want %s (detail=%s)", code, SandboxWiringCodeAccountLocked, detail)
	}
	rep2 := doctor.Report{Checks: []doctor.CheckResult{{
		Name: "backend.available", Required: true, Status: doctor.StatusFail,
		ReasonCode: "token_probe_failed",
	}}}
	if code2, _ := doctorFailureCode(rep2); code2 != SandboxWiringCodeDoctorUnhealthy {
		t.Fatalf("ordinary failure code=%q want %s", code2, SandboxWiringCodeDoctorUnhealthy)
	}
}