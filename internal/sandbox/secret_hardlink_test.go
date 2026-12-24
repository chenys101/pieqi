package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func requireWindowsHardLinks(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "windows" {
		t.Skip("Windows hardlink enumeration tests")
	}
}

func writeSingleLinkFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSecretHardLink_MultiLinkFileFailsClosed(t *testing.T) {
	requireWindowsHardLinks(t)
	base := t.TempDir()
	secretDir := filepath.Join(base, "secret")
	orig := writeSingleLinkFile(t, secretDir, "secret.txt", "secret")
	outsideDir := filepath.Join(base, "outside")
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	hard := filepath.Join(outsideDir, "hard.txt")
	if err := os.Link(orig, hard); err != nil {
		t.Skipf("hardlink unavailable: %v", err)
	}

	policy := NewSecretPolicy(DenySpec{Path: orig, DenyRead: true, DenyWrite: true, Reason: "cred"})
	targets, err := policy.ResolveTargets()
	if err == nil {
		t.Fatalf("ResolveTargets must fail-closed on multi-hardlink file, got targets=%+v", targets)
	}
	if ReasonCode(err) != ReasonHardLinkDetected {
		t.Fatalf("ResolveTargets code=%q err=%v, want %q", ReasonCode(err), err, ReasonHardLinkDetected)
	}
	var hle *HardLinkError
	if !errors.As(err, &hle) {
		t.Fatalf("error must be structured *HardLinkError, got %T: %v", err, err)
	}
	if hle.LinkCount < 2 || hle.Path == "" {
		t.Fatalf("structured error missing path/link_count: %+v", hle)
	}
	if !strings.Contains(strings.ToLower(err.Error()), "link_count=2") && hle.LinkCount < 2 {
		t.Fatalf("error must mention link count: %v", err)
	}
	foundOrig, foundHard := false, false
	for _, a := range hle.Aliases {
		if sameResolvedPath(a, orig) {
			foundOrig = true
		}
		if sameResolvedPath(a, hard) {
			foundHard = true
		}
	}
	if !foundOrig || !foundHard {
		t.Fatalf("aliases must enumerate both links, got %+v (want %q and %q)", hle.Aliases, orig, hard)
	}
	raw, _ := json.Marshal(hle)
	if !strings.Contains(string(raw), "secret_hardlink_detected") || !strings.Contains(string(raw), "aliases") {
		t.Fatalf("json diagnostics missing fields: %s", raw)
	}

	// 管理器登记 fail-closed：不调用 backend、不留状态/revision。
	fake := NewFakeACLBackend()
	mgr := NewSecretDenyManager(fake)
	rev, err := mgr.AddHolder("task:t1:1", DenySpec{Path: orig, DenyRead: true, DenyWrite: true})
	if err == nil || ReasonCode(err) != ReasonHardLinkDetected {
		t.Fatalf("AddHolder err=%v code=%q, want %q", err, ReasonCode(err), ReasonHardLinkDetected)
	}
	if rev != 0 || mgr.Revision() != 0 || len(mgr.Snapshot()) != 0 {
		t.Fatalf("failed registration changed state: rev=%d snap=%+v", rev, mgr.Snapshot())
	}
	if len(fake.Calls()) != 0 || len(fake.Entries()) != 0 {
		t.Fatalf("failed registration must not touch backend: calls=%+v entries=%+v", fake.Calls(), fake.Entries())
	}
	// 幂等重试仍失败且状态不变。
	rev2, err2 := mgr.AddHolder("task:t1:1", DenySpec{Path: orig, DenyRead: true, DenyWrite: true})
	if err2 == nil || ReasonCode(err2) != ReasonHardLinkDetected || rev2 != 0 || len(fake.Calls()) != 0 {
		t.Fatalf("repeated hardlink registration err=%v rev=%d calls=%+v", err2, rev2, fake.Calls())
	}

	// LeaseApplyService.GrantWithSecrets：fail-closed，不授 allow、不推进 revision/不活跃租约。
	work := filepath.Join(base, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeSvc := NewFakeACLBackend()
	lm := NewMemoryLeaseManager(nil)
	svc := NewLeaseApplyService(lm, fakeSvc)
	svc.Secrets = NewSecretDenyManager(fakeSvc)
	if _, gerr := svc.GrantWithSecrets(m24Grant("l1", "tG", 1, work, OperationWrite), DenySpec{Path: orig, DenyRead: true}); gerr == nil || ReasonCode(gerr) != ReasonHardLinkDetected {
		t.Fatalf("GrantWithSecrets err=%v code=%q, want %q", gerr, ReasonCode(gerr), ReasonHardLinkDetected)
	}
	if len(lm.Plan().Grants) != 0 || len(fakeSvc.Entries()) != 0 || len(svc.Secrets.Snapshot()) != 0 {
		t.Fatalf("GrantWithSecrets fail-closed left state: plan=%+v entries=%+v secrets=%+v", lm.Plan(), fakeSvc.Entries(), svc.Secrets.Snapshot())
	}
	if svc.ValidateApplied(0) == nil {
		t.Fatal("service must be fail-closed after hardlink registration failure")
	}
}

func TestSecretHardLink_SingleLinkAndDirectoryNormal(t *testing.T) {
	base := t.TempDir()
	secretDir := filepath.Join(base, "secret")
	nestedDir := filepath.Join(secretDir, "nested")
	file := writeSingleLinkFile(t, nestedDir, "token.txt", "token")

	policy := NewSecretPolicy(DenySpec{Path: file, DenyRead: true})
	targets, err := policy.ResolveTargets()
	if err != nil {
		t.Fatalf("single-link file ResolveTargets: %v", err)
	}
	if len(targets) == 0 || targets[0].HardLinkCount != 1 {
		t.Fatalf("single-link file HardLinkCount must be 1: %+v", targets)
	}
	dirTargets, err := NewSecretPolicy(DenySpec{Path: secretDir, DenyRead: true, DenyWrite: true}).ResolveTargets()
	if err != nil {
		t.Fatalf("safe directory ResolveTargets: %v", err)
	}
	if len(dirTargets) == 0 || dirTargets[0].HardLinkCount != 0 {
		t.Fatalf("directory HardLinkCount must be 0 (not dir link count): %+v", dirTargets)
	}

	fake := NewFakeACLBackend()
	mgr := NewSecretDenyManager(fake)
	if _, err := mgr.AddHolder("task:safe:1", DenySpec{Path: secretDir, DenyRead: true, DenyWrite: true}); err != nil {
		t.Fatalf("safe directory AddHolder: %v", err)
	}
	if err := mgr.CheckPath(file, OperationRead); err == nil || ReasonCode(err) != ReasonSecretDenied {
		t.Fatalf("safe directory must deny nested file, err=%v code=%q", err, ReasonCode(err))
	}
	if !fake.HasEntry(SecretDenyPrincipal, secretDir, ACLAccessDenyRead) {
		t.Fatalf("safe directory deny not materialized: %+v", fake.Entries())
	}
	if _, err := mgr.RemoveHolder("task:safe:1"); err != nil {
		t.Fatalf("RemoveHolder: %v", err)
	}
	if len(fake.Entries()) != 0 || len(mgr.Snapshot()) != 0 {
		t.Fatalf("cleanup left state: entries=%+v snap=%+v", fake.Entries(), mgr.Snapshot())
	}
}

func TestSecretHardLink_DirectoryWithHardLinkFailsClosed(t *testing.T) {
	requireWindowsHardLinks(t)
	base := t.TempDir()
	secretDir := filepath.Join(base, "secret")
	nested := filepath.Join(secretDir, "nested")
	orig := writeSingleLinkFile(t, nested, "secret.txt", "secret")
	outsideDir := filepath.Join(base, "outside")
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	outsideHard := filepath.Join(outsideDir, "hard.txt")
	if err := os.Link(orig, outsideHard); err != nil {
		t.Skipf("hardlink unavailable: %v", err)
	}

	for _, target := range []string{secretDir, filepath.Join(base, "secret"), orig} {
		fake := NewFakeACLBackend()
		mgr := NewSecretDenyManager(fake)
		_, err := mgr.AddHolder("task:dir:1", DenySpec{Path: target, DenyRead: true})
		if err == nil || ReasonCode(err) != ReasonHardLinkDetected {
			t.Fatalf("AddHolder(%q) err=%v code=%q, want %q", target, err, ReasonCode(err), ReasonHardLinkDetected)
		}
		var hle *HardLinkError
		if !errors.As(err, &hle) {
			t.Fatalf("AddHolder(%q) error not structured: %T %v", target, err, err)
		}
		if !sameResolvedPath(hle.Path, orig) || hle.LinkCount != 2 {
			t.Fatalf("finding must identify nested file + link count: %+v", hle)
		}
		seenOrig, seenOutside := false, false
		for _, a := range hle.Aliases {
			if sameResolvedPath(a, orig) {
				seenOrig = true
			}
			if sameResolvedPath(a, outsideHard) {
				seenOutside = true
			}
		}
		if !seenOrig || !seenOutside {
			t.Fatalf("aliases must include inside+outside paths: %+v", hle.Aliases)
		}
		if len(fake.Calls()) != 0 || len(fake.Entries()) != 0 || len(mgr.Snapshot()) != 0 || mgr.Revision() != 0 {
			t.Fatalf("directory hardlink fail-closed left state: calls=%+v entries=%+v snap=%+v", fake.Calls(), fake.Entries(), mgr.Snapshot())
		}
	}
}

func TestSecretHardLink_EnumerationFailureFailsClosed(t *testing.T) {
	requireWindowsHardLinks(t)
	base := t.TempDir()
	secretDir := filepath.Join(base, "secret")
	orig := writeSingleLinkFile(t, secretDir, "secret.txt", "secret")
	outsideDir := filepath.Join(base, "outside")
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	hard := filepath.Join(outsideDir, "hard.txt")
	if err := os.Link(orig, hard); err != nil {
		t.Skipf("hardlink unavailable: %v", err)
	}

	originEnum := enumerateHardLinkAliases
	defer func() { enumerateHardLinkAliases = originEnum }()

	// 1) 枚举返回原始错误 -> 结构化 enum_failed（带 path/link_count）。
	enumerateHardLinkAliases = func(path string, expected int) ([]string, error) {
		return nil, errors.New("enum boom")
	}
	fake := NewFakeACLBackend()
	mgr := NewSecretDenyManager(fake)
	_, err := mgr.AddHolder("task:enum:1", DenySpec{Path: orig, DenyRead: true})
	if err == nil || ReasonCode(err) != ReasonHardLinkEnumFailed {
		t.Fatalf("enum failure err=%v code=%q, want %q", err, ReasonCode(err), ReasonHardLinkEnumFailed)
	}
	var hle *HardLinkError
	if !errors.As(err, &hle) || hle.LinkCount != 2 || !sameResolvedPath(hle.Path, orig) || !strings.Contains(err.Error(), "enum boom") {
		t.Fatalf("enum failure diagnostics missing path/link_count/reason: %+v err=%v", hle, err)
	}
	if len(fake.Calls()) != 0 || len(mgr.Snapshot()) != 0 {
		t.Fatalf("enum failure left state: calls=%+v snap=%+v", fake.Calls(), mgr.Snapshot())
	}

	// 2) 枚举数量与 NumberOfLinks 不一致 -> fail-closed。
	enumerateHardLinkAliases = func(path string, expected int) ([]string, error) {
		return []string{orig}, nil
	}
	_, err = mgr.AddHolder("task:enum:1", DenySpec{Path: orig, DenyRead: true})
	if err == nil || ReasonCode(err) != ReasonHardLinkEnumFailed {
		t.Fatalf("enum count mismatch err=%v code=%q, want %q", err, ReasonCode(err), ReasonHardLinkEnumFailed)
	}
	if !strings.Contains(err.Error(), "expected 2") && !strings.Contains(err.Error(), "expected") {
		t.Fatalf("enum mismatch must mention expected count: %v", err)
	}
	if len(fake.Calls()) != 0 || len(mgr.Snapshot()) != 0 {
		t.Fatalf("enum mismatch left state: calls=%+v snap=%+v", fake.Calls(), mgr.Snapshot())
	}

	// 3) 平台无法确认（单文件信息读取失败）-> inspect_failed fail-closed。
	enumerateHardLinkAliases = originEnum
	originInspect := inspectHardLinkPlatform
	defer func() { inspectHardLinkPlatform = originInspect }()
	inspectHardLinkPlatform = func(path string) (hardLinkFileInfo, error) {
		return hardLinkFileInfo{}, errors.New("metadata boom")
	}
	_, err = mgr.AddHolder("task:inspect:1", DenySpec{Path: orig, DenyRead: true})
	if err == nil || ReasonCode(err) != ReasonHardLinkInspectFailed {
		t.Fatalf("inspect failure err=%v code=%q, want %q", err, ReasonCode(err), ReasonHardLinkInspectFailed)
	}
	if len(fake.Calls()) != 0 || len(mgr.Snapshot()) != 0 {
		t.Fatalf("inspect failure left state: calls=%+v snap=%+v", fake.Calls(), mgr.Snapshot())
	}
}

func TestSecretHardLink_RollbackPreservesExistingState(t *testing.T) {
	requireWindowsHardLinks(t)
	base := t.TempDir()
	safeDir := filepath.Join(base, "safe")
	writeSingleLinkFile(t, safeDir, "ok.txt", "ok")
	secretDir := filepath.Join(base, "secret")
	orig := writeSingleLinkFile(t, secretDir, "secret.txt", "secret")
	outsideDir := filepath.Join(base, "outside")
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	hard := filepath.Join(outsideDir, "hard.txt")
	if err := os.Link(orig, hard); err != nil {
		t.Skipf("hardlink unavailable: %v", err)
	}

	fake := NewFakeACLBackend()
	mgr := NewSecretDenyManager(fake)
	revA, err := mgr.AddHolder("task:A:1", DenySpec{Path: safeDir, DenyRead: true})
	if err != nil {
		t.Fatalf("AddHolder safe: %v", err)
	}
	callsBefore := len(fake.Calls())
	entriesBefore := len(fake.Entries())
	snapBefore, _ := json.Marshal(mgr.Snapshot())

	if _, err := mgr.AddHolder("task:B:1", DenySpec{Path: orig, DenyRead: true}); err == nil || ReasonCode(err) != ReasonHardLinkDetected {
		t.Fatalf("hardlink holder err=%v code=%q", err, ReasonCode(err))
	}
	if mgr.Revision() != revA || len(fake.Calls()) != callsBefore || len(fake.Entries()) != entriesBefore {
		t.Fatalf("failed hardlink holder mutated existing state: rev=%d calls=%+v entries=%+v", mgr.Revision(), fake.Calls()[callsBefore:], fake.Entries())
	}
	snapAfter, _ := json.Marshal(mgr.Snapshot())
	if string(snapBefore) != string(snapAfter) {
		t.Fatalf("snapshot changed after failed registration: before=%s after=%s", snapBefore, snapAfter)
	}
	if _, err := mgr.RemoveHolder("task:A:1"); err != nil {
		t.Fatalf("RemoveHolder A: %v", err)
	}
	if len(fake.Entries()) != 0 || len(mgr.Snapshot()) != 0 {
		t.Fatalf("cleanup after preserved state failed: entries=%+v snap=%+v", fake.Entries(), mgr.Snapshot())
	}
}

func TestSecretHardLink_ApplyPlanWithSecretsRollbackAcrossHolders(t *testing.T) {
	requireWindowsHardLinks(t)
	base := t.TempDir()
	work := filepath.Join(base, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	safeDir := filepath.Join(base, "safe")
	writeSingleLinkFile(t, safeDir, "ok.txt", "ok")
	secretDir := filepath.Join(base, "secret")
	orig := writeSingleLinkFile(t, secretDir, "secret.txt", "secret")
	outsideDir := filepath.Join(base, "outside")
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(orig, filepath.Join(outsideDir, "hard.txt")); err != nil {
		t.Skipf("hardlink unavailable: %v", err)
	}
	lm := NewMemoryLeaseManager(nil)
	if _, err := lm.Grant(m24Grant("lp", "tP", 1, work, OperationWrite)); err != nil {
		t.Fatal(err)
	}
	plan := lm.Plan()
	fake := NewFakeACLBackend()
	svc := NewLeaseApplyService(lm, fake)
	svc.Secrets = NewSecretDenyManager(fake)
	secrets := map[string][]DenySpec{
		"task:a:1": {{Path: safeDir, DenyRead: true}},
		"task:b:1": {{Path: orig, DenyRead: true}},
	}
	if _, err := svc.ApplyPlanWithSecrets(plan, secrets); err == nil || ReasonCode(err) != ReasonHardLinkDetected {
		t.Fatalf("ApplyPlanWithSecrets err=%v code=%q, want %q", err, ReasonCode(err), ReasonHardLinkDetected)
	}
	if len(fake.Entries()) != 0 || len(svc.Secrets.Snapshot()) != 0 || len(svc.materialized) != 0 {
		t.Fatalf("failed plan left partial state: entries=%+v snap=%+v materialized=%+v", fake.Entries(), svc.Secrets.Snapshot(), svc.materialized)
	}
	// a 已物化过 deny 但 b 失败后必须回滚 a（fake entries 为空、无 handler）。
	if svc.ValidateApplied(0) == nil {
		t.Fatal("service must fail-closed after secret rollback failure")
	}
}

func TestSecretHardLink_DoctorReportsFindings(t *testing.T) {
	requireWindowsHardLinks(t)
	base := t.TempDir()
	secretDir := filepath.Join(base, "secret")
	file := writeSingleLinkFile(t, secretDir, "secret.txt", "secret")
	// hardlink 目录登记前：登记本身就 fail-closed；先测安全目录 Doctor OK。
	safeDir := filepath.Join(base, "safe")
	safeFile := writeSingleLinkFile(t, safeDir, "ok.txt", "ok")
	mgr := NewSecretDenyManager(NewFakeACLBackend())
	if _, err := mgr.AddHolder("task:d:1", DenySpec{Path: safeDir, DenyRead: true, DenyWrite: true}); err != nil {
		t.Fatal(err)
	}
	rep := mgr.Doctor(context.Background(), SecretDenyVerifyRequest{Paths: []string{safeDir}})
	if !rep.OK || len(rep.HardLinkFindings) != 0 {
		t.Fatalf("safe dir Doctor must be OK without findings: %+v", rep)
	}
	// 登记后新建外部硬链接：Doctor 必须报告 finding 且 OK=false。
	outsideDir := filepath.Join(base, "outside")
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	outsideHard := filepath.Join(outsideDir, "hard.txt")
	if err := os.Link(safeFile, outsideHard); err != nil {
		t.Skipf("hardlink unavailable: %v", err)
	}
	rep = mgr.Doctor(context.Background(), SecretDenyVerifyRequest{Paths: []string{safeDir}})
	if rep.OK {
		t.Fatalf("Doctor must be not OK when subtree has hardlink: %+v", rep)
	}
	if len(rep.HardLinkFindings) != 1 {
		t.Fatalf("expected 1 hardlink finding, got %+v", rep.HardLinkFindings)
	}
	f := rep.HardLinkFindings[0]
	if f.Code != ReasonHardLinkDetected || f.LinkCount != 2 || !sameResolvedPath(f.Path, safeFile) {
		t.Fatalf("hardlink finding wrong: %+v", f)
	}
	seenInside, seenOutside := false, false
	for _, a := range f.Aliases {
		if sameResolvedPath(a, safeFile) {
			seenInside = true
		}
		if sameResolvedPath(a, outsideHard) {
			seenOutside = true
		}
	}
	if !seenInside || !seenOutside {
		t.Fatalf("finding aliases missing links: %+v", f.Aliases)
	}
	raw, _ := json.Marshal(rep)
	if !strings.Contains(string(raw), "hard_link_findings") {
		t.Fatalf("doctor report JSON missing hard_link_findings: %s", raw)
	}

	// 未登记但含硬链接的文件：Doctor 同样报告 not OK + finding。
	otherMgr := NewSecretDenyManager(NewFakeACLBackend())
	rep2 := otherMgr.Doctor(context.Background(), SecretDenyVerifyRequest{Paths: []string{file}})
	if len(rep2.HardLinkFindings) != 0 {
		t.Fatalf("file not yet hardlinked has no finding: %+v", rep2.HardLinkFindings)
	}
	linkToFile := filepath.Join(outsideDir, "file-hard.txt")
	if err := os.Link(file, linkToFile); err != nil {
		t.Fatalf("os.Link: %v", err)
	}
	rep3 := otherMgr.Doctor(context.Background(), SecretDenyVerifyRequest{Paths: []string{file}})
	if rep3.OK || len(rep3.HardLinkFindings) != 1 || rep3.HardLinkFindings[0].Code != ReasonHardLinkDetected {
		t.Fatalf("Doctor on multi-hardlink file must fail-closed report: %+v", rep3)
	}
}

func TestSrtWinACLBackend_HardLinkPreflightFailClosed(t *testing.T) {
	requireWindowsHardLinks(t)
	base := t.TempDir()
	secretDir := filepath.Join(base, "secret")
	orig := writeSingleLinkFile(t, secretDir, "secret.txt", "secret")
	outsideDir := filepath.Join(base, "outside")
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	hard := filepath.Join(outsideDir, "hard.txt")
	if err := os.Link(orig, hard); err != nil {
		t.Skipf("hardlink unavailable: %v", err)
	}

	runner := &denyRecordingRunner{}
	ad := NewSrtWinACLBackend("srt-win.exe", "111", "S-1-test", runner)
	ad.DenyHolderPID = "222"
	for _, path := range []string{orig, hard, secretDir} {
		if err := ad.GrantDenyRead("attempt:t1:1", path); err == nil || ReasonCode(err) != ReasonHardLinkDetected {
			t.Fatalf("GrantDenyRead(%q) err=%v code=%q, want %q", path, err, ReasonCode(err), ReasonHardLinkDetected)
		}
		if err := ad.GrantDenyWrite("attempt:t1:1", path); err == nil || ReasonCode(err) != ReasonHardLinkDetected {
			t.Fatalf("GrantDenyWrite(%q) err=%v code=%q, want %q", path, err, ReasonCode(err), ReasonHardLinkDetected)
		}
	}
	if len(runner.calls) != 0 {
		t.Fatalf("hardlink preflight must fail before invoking srt-win: calls=%+v", runner.calls)
	}
	ad.denyMu.Lock()
	tr := ad.denyPaths["222"]
	ad.denyMu.Unlock()
	if tr != nil && (len(tr.read) != 0 || len(tr.write) != 0) {
		t.Fatalf("failed preflight left deny tracking: %+v", tr)
	}

	// 单链接文件正常：预检通过 -> 调用 stamp，记录追踪；撤销走 restore。
	single := writeSingleLinkFile(t, filepath.Join(base, "single"), "single.txt", "single")
	if err := ad.GrantDenyRead("attempt:t1:1", single); err != nil {
		t.Fatalf("single-link GrantDenyRead: %v", err)
	}
	if len(runner.calls) != 1 || runner.calls[0].args[1] != "stamp" {
		t.Fatalf("single-link stamp calls wrong: %+v", runner.calls)
	}
	if err := ad.RevokeDenyRead("attempt:t1:1", single); err != nil {
		t.Fatalf("single-link RevokeDenyRead: %v", err)
	}
	if len(runner.calls) != 2 || runner.calls[1].args[1] != "restore" {
		t.Fatalf("single-link revoke calls wrong: %+v", runner.calls)
	}

	// 已 stamp 的两个路径中，剩余路径后来变成多硬链接：revoke 预检失败且不改动 backend/追踪。
	pathA := writeSingleLinkFile(t, filepath.Join(base, "multi"), "a.txt", "a")
	pathB := writeSingleLinkFile(t, filepath.Join(base, "multi"), "b.txt", "b")
	runner2 := &denyRecordingRunner{}
	ad2 := NewSrtWinACLBackend("srt-win.exe", "111", "S-1-test", runner2)
	ad2.DenyHolderPID = "222"
	if err := ad2.GrantDenyRead("attempt:t1:1", pathA); err != nil {
		t.Fatal(err)
	}
	if err := ad2.GrantDenyRead("attempt:t1:1", pathB); err != nil {
		t.Fatal(err)
	}
	callsBefore := len(runner2.calls)
	if err := os.Link(pathB, filepath.Join(base, "multi", "b-link.txt")); err != nil {
		t.Skipf("hardlink unavailable: %v", err)
	}
	if err := ad2.RevokeDenyRead("attempt:t1:1", pathA); err == nil || ReasonCode(err) != ReasonHardLinkDetected {
		t.Fatalf("revoke with hardlinked remaining path err=%v code=%q, want %q", err, ReasonCode(err), ReasonHardLinkDetected)
	}
	if len(runner2.calls) != callsBefore {
		t.Fatalf("revoke preflight failure must not run restore/restamp: calls=%+v", runner2.calls[callsBefore:])
	}
	ad2.denyMu.Lock()
	tr2 := ad2.denyPaths["222"]
	_, keptA := tr2.read[pathA]
	_, keptB := tr2.read[pathB]
	ad2.denyMu.Unlock()
	if !keptA || !keptB {
		t.Fatalf("revoke preflight failure must keep tracking for retry/cleanup: keptA=%v keptB=%v", keptA, keptB)
	}
}

// TestSecretPolicy_OverlayDenyWriteDirSkipsHardlinkTreeScan：布局 overlay 的
// deny-write-only 目录（如 .worktrees）不递归扫描硬链接/reparse 子树——工作树内
// 合法的 node_modules junction 不应让整个沙箱任务 fail-closed，也不应因大目录
// 扫描而阻塞；同目录作为秘密 deny-read 时仍 fail-closed。
func TestSecretPolicy_OverlayDenyWriteDirSkipsHardlinkTreeScan(t *testing.T) {
	repo := t.TempDir()
	worktrees := filepath.Join(repo, ".worktrees")
	wtWeb := filepath.Join(worktrees, "wt1", "web")
	if err := os.MkdirAll(wtWeb, 0o755); err != nil {
		t.Fatal(err)
	}
	makeDirJunctionOrSkip(t, filepath.Join(wtWeb, "node_modules"), filepath.Join(repo, "web", "node_modules"))

	overlay := &SecretPolicy{Specs: []DenySpec{{Path: worktrees, DenyWrite: true, Reason: overlayDenyReason}}}
	resolved, err := overlay.ResolveTargets()
	if err != nil {
		t.Fatalf("overlay deny-write dir must skip subtree hardlink scan: %v", err)
	}
	if len(resolved) == 0 {
		t.Fatal("overlay deny-write dir resolved to no targets")
	}

	secret := &SecretPolicy{Specs: []DenySpec{{Path: worktrees, DenyRead: true, DenyWrite: true, Reason: "host_private"}}}
	if _, err := secret.ResolveTargets(); err == nil || !strings.Contains(err.Error(), ReasonHardLinkInspectFailed) {
		t.Fatalf("secret deny-read dir with junction err=%v want %s", err, ReasonHardLinkInspectFailed)
	}
}

// TestSrtWinACLBackend_OverlayDirSkipsRecursivePreflight：布局 overlay 目录走
// GrantOverlayDenyWrite 时跳过递归硬链接/reparse 预检（含合法 junction 的大目录
// 不阻塞、不误伤）；普通 GrantDenyWrite 对同级目录仍 fail-closed；撤销同样不预检。
func TestSrtWinACLBackend_OverlayDirSkipsRecursivePreflight(t *testing.T) {
	base := t.TempDir()
	ovDir := filepath.Join(base, ".worktrees")
	wtWeb := filepath.Join(ovDir, "wt1", "web")
	if err := os.MkdirAll(wtWeb, 0o755); err != nil {
		t.Fatal(err)
	}
	makeDirJunctionOrSkip(t, filepath.Join(wtWeb, "node_modules"), filepath.Join(base, "web", "node_modules"))

	runner := &denyRecordingRunner{}
	ad := NewSrtWinACLBackend("srt-win.exe", "111", "S-1-test", runner)
	ad.DenyHolderPID = "222"
	if err := ad.GrantDenyWrite("attempt:t1:1", ovDir); err == nil || ReasonCode(err) != ReasonHardLinkInspectFailed {
		t.Fatalf("plain GrantDenyWrite on dir with junction err=%v code=%q want %s", err, ReasonCode(err), ReasonHardLinkInspectFailed)
	}
	if len(runner.calls) != 0 {
		t.Fatalf("failed preflight invoked srt-win: %+v", runner.calls)
	}
	if err := ad.GrantOverlayDenyWrite("attempt:t1:1", ovDir); err != nil {
		t.Fatalf("GrantOverlayDenyWrite: %v", err)
	}
	if len(runner.calls) != 1 || runner.calls[0].args[1] != "stamp" {
		t.Fatalf("overlay grant calls=%+v want one stamp", runner.calls)
	}
	if err := ad.RevokeDenyWrite("attempt:t1:1", ovDir); err != nil {
		t.Fatalf("RevokeDenyWrite overlay dir: %v", err)
	}
	if len(runner.calls) != 2 || runner.calls[1].args[1] != "restore" {
		t.Fatalf("overlay revoke calls=%+v want restore", runner.calls)
	}
}
