package lifecycle

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chenys101/pieqi/sandboxd/version"
)

func TestUpgradeDrainTimeoutAbortAndRollback(t *testing.T) {
	ctx := context.Background()
	e := newTestEnv(t)
	e.mustInstallConsent(t)
	if err := e.m.EnableAutostart(ctx, e.spec()); err != nil {
		t.Fatalf("EnableAutostart: %v", err)
	}
	if err := e.m.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	oldPID := e.m.State().PID
	target := VersionInfo{Version: "0.2.0", ContractVersion: version.ContractVersion()}

	// drain 超时：升级 abort，回到 running，版本不变，旧进程继续运行。
	e.proc.DrainFunc = blockingDrain
	err := e.m.Upgrade(ctx, target, 20*time.Millisecond)
	if !errors.Is(err, ErrDrainTimeout) {
		t.Fatalf("Upgrade timeout err=%v, want ErrDrainTimeout", err)
	}
	st := e.m.State()
	if st.State != StateRunning || st.PID != oldPID || st.InstalledVersion != version.Version || st.PreviousVersion != "" {
		t.Fatalf("after upgrade abort state = %+v", st)
	}
	if !e.proc.Alive(oldPID) || e.proc.StartCount() != 1 {
		t.Fatalf("old process should keep running; alive=%v starts=%d", e.proc.Alive(oldPID), e.proc.StartCount())
	}
	if _, ok, _ := e.autostart.Status(ctx, "tester"); !ok {
		t.Fatal("autostart lost after upgrade abort")
	}

	// 正常升级：drain -> stop -> 版本更新 -> installed，记录 previous，自启保持。
	e.proc.DrainFunc = nil
	if err := e.m.Upgrade(ctx, target, 100*time.Millisecond); err != nil {
		t.Fatalf("Upgrade: %v", err)
	}
	st = e.m.State()
	if st.State != StateInstalled || st.PID != 0 || st.InstalledVersion != "0.2.0" || st.PreviousVersion != version.Version || st.ContractVersion != version.ContractVersion() {
		t.Fatalf("after Upgrade state = %+v", st)
	}
	if e.proc.Alive(oldPID) {
		t.Fatal("old process should be stopped after upgrade")
	}
	manifest, err := os.ReadFile(filepath.Join(e.root, "payload", "manifest.json"))
	if err != nil || !strings.Contains(string(manifest), `"0.2.0"`) {
		t.Fatalf("payload manifest after upgrade = %q err=%v", manifest, err)
	}
	if _, ok, _ := e.autostart.Status(ctx, "tester"); !ok {
		t.Fatal("autostart should stay registered after upgrade")
	}

	// 同版本升级幂等。
	if err := e.m.Upgrade(ctx, target, 100*time.Millisecond); err != nil {
		t.Fatalf("same-version upgrade: %v", err)
	}
	if e.m.State().PreviousVersion != version.Version {
		t.Fatalf("idempotent upgrade altered previous: %+v", e.m.State())
	}

	// 显式回滚：恢复旧版本并清空 previous；重复回滚报 ErrNoRollbackTarget。
	if err := e.m.Rollback(ctx, 100*time.Millisecond); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	st = e.m.State()
	if st.State != StateInstalled || st.InstalledVersion != version.Version || st.PreviousVersion != "" {
		t.Fatalf("after Rollback state = %+v", st)
	}
	if err := e.m.Rollback(ctx, 100*time.Millisecond); !errors.Is(err, ErrNoRollbackTarget) {
		t.Fatalf("second Rollback err=%v, want ErrNoRollbackTarget", err)
	}

	// 版本兼容检查在 drain 之前拒绝。
	if err := e.m.Upgrade(ctx, VersionInfo{Version: "0.2.0", ContractVersion: version.ContractVersion() + 1}, time.Second); !errors.Is(err, ErrContractIncompatible) {
		t.Fatalf("contract mismatch err=%v", err)
	}
	if err := e.m.Upgrade(ctx, VersionInfo{Version: "1.0.0", ContractVersion: version.ContractVersion()}, time.Second); !errors.Is(err, ErrVersionIncompatible) {
		t.Fatalf("major bump err=%v", err)
	}
	if err := e.m.Upgrade(ctx, VersionInfo{Version: "0.0.1", ContractVersion: version.ContractVersion()}, time.Second); !errors.Is(err, ErrDowngradeNotAllowed) {
		t.Fatalf("downgrade err=%v", err)
	}
	if e.m.State().InstalledVersion != version.Version {
		t.Fatalf("rejected upgrades changed version: %+v", e.m.State())
	}
}

func TestRollbackDrainTimeoutAbort(t *testing.T) {
	ctx := context.Background()
	e := newTestEnv(t)
	e.mustInstallConsent(t)
	target := VersionInfo{Version: "0.2.0", ContractVersion: version.ContractVersion()}
	if err := e.m.Upgrade(ctx, target, 100*time.Millisecond); err != nil {
		t.Fatalf("Upgrade: %v", err)
	}
	if err := e.m.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	pid := e.m.State().PID
	e.proc.DrainFunc = blockingDrain
	if err := e.m.Rollback(ctx, 20*time.Millisecond); !errors.Is(err, ErrDrainTimeout) {
		t.Fatalf("Rollback timeout err=%v, want ErrDrainTimeout", err)
	}
	st := e.m.State()
	if st.State != StateRunning || st.PID != pid || st.InstalledVersion != "0.2.0" || st.PreviousVersion != version.Version {
		t.Fatalf("after rollback abort state = %+v", st)
	}
	e.proc.DrainFunc = nil
	if err := e.m.Rollback(ctx, 100*time.Millisecond); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	st = e.m.State()
	if st.State != StateInstalled || st.InstalledVersion != version.Version || st.PreviousVersion != "" || e.proc.Alive(pid) {
		t.Fatalf("after Rollback state = %+v alive=%v", st, e.proc.Alive(pid))
	}
}
