//go:build windows

package sandbox

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func m32WinSetup(t *testing.T) (base, workA, workB, outside string) {
	t.Helper()
	base = t.TempDir()
	workA = filepath.Join(base, "taskA")
	workB = filepath.Join(base, "taskB")
	outside = filepath.Join(base, "outside")
	m32MkdirAll(t, workA, workB, outside)
	return base, workA, workB, outside
}

// TestM32_G4_WindowsCrossTaskWorkspaceIsolation 用真实同句柄 FilesystemService +
// TaskFilesystem 验证任务 A 不能写/删/重命名任务 B 的工作区（跨租约/跨任务身份）。
func TestM32_G4_WindowsCrossTaskWorkspaceIsolation(t *testing.T) {
	ctx := context.Background()
	_, workA, workB, _ := m32WinSetup(t)
	keepB := filepath.Join(workB, "keep.txt")
	if err := os.WriteFile(keepB, []byte("B-original"), 0o644); err != nil {
		t.Fatal(err)
	}
	planA := m32PlanFor("taskA", 1, workA)
	svc := NewFilesystemService()
	tfA := NewTaskFilesystem(TaskFilesystemOptions{
		Service: svc, Plan: planA, TaskID: "taskA", Attempt: 1,
	})

	// 本任务租约内正常读写删/重命名。
	if _, err := tfA.WriteFile(ctx, filepath.Join(workA, "inside", "x.txt"), []byte("A-ok")); err != nil {
		t.Fatalf("own write: %v", err)
	}
	src := filepath.Join(workA, "move-src.txt")
	if err := os.WriteFile(src, []byte("move"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := tfA.Rename(ctx, src, filepath.Join(workA, "move-dst.txt")); err != nil {
		t.Fatalf("own rename: %v", err)
	}

	// 跨任务写被拒。
	if _, err := tfA.WriteFile(ctx, keepB, []byte("A-hacked")); !IsFsRejectionCode(err, FsCodeOutOfLease) {
		t.Fatalf("cross-task overwrite err=%v, want %s", err, FsCodeOutOfLease)
	}
	if _, err := tfA.WriteFile(ctx, filepath.Join(workB, "new.txt"), []byte("x")); !IsFsRejectionCode(err, FsCodeOutOfLease) {
		t.Fatalf("cross-task create err=%v, want %s", err, FsCodeOutOfLease)
	}
	// 跨任务删除被拒。
	if err := tfA.Delete(ctx, keepB); !IsFsRejectionCode(err, FsCodeOutOfLease) {
		t.Fatalf("cross-task delete err=%v, want %s", err, FsCodeOutOfLease)
	}
	// 跨任务重命名（A -> B 与 B -> A）均被拒。
	crossSrc := filepath.Join(workA, "cross-src.txt")
	if err := os.WriteFile(crossSrc, []byte("stay"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := tfA.Rename(ctx, crossSrc, filepath.Join(workB, "escaped.txt")); !IsFsRejectionCode(err, FsCodeOutOfLease) {
		t.Fatalf("rename A->B err=%v, want %s", err, FsCodeOutOfLease)
	}
	if err := tfA.Rename(ctx, keepB, filepath.Join(workA, "stolen.txt")); !IsFsRejectionCode(err, FsCodeOutOfLease) {
		t.Fatalf("rename B->A err=%v, want %s", err, FsCodeOutOfLease)
	}

	// 直接构造 FilesystemService 请求（用 A 的租约指向 B 路径）同样拒绝。
	reqWrite := ValidateWriteRequest{
		Plan: planA, LeaseID: m32GrantID("taskA", 0, OperationWrite), Operation: OperationWrite,
		RequestedPath: keepB, TaskID: "taskA", Attempt: 1, Principal: AttemptPrincipal("taskA", 1),
	}
	if rej := svc.WriteFile(ctx, reqWrite, []byte("hacked")); rej == nil || rej.Code != FsCodeOutOfLease {
		t.Fatalf("direct service write B with A lease rej=%+v, want %s", rej, FsCodeOutOfLease)
	}
	reqDelete := reqWrite
	reqDelete.LeaseID = m32GrantID("taskA", 0, OperationDelete)
	reqDelete.Operation = OperationDelete
	if rej := svc.Delete(ctx, reqDelete); rej == nil || rej.Code != FsCodeOutOfLease {
		t.Fatalf("direct service delete B with A lease rej=%+v, want %s", rej, FsCodeOutOfLease)
	}
	reqMove := reqWrite
	reqMove.LeaseID = m32GrantID("taskA", 0, OperationMove)
	reqMove.Operation = OperationMove
	reqMove.RequestedPath = crossSrc
	if rej := svc.Rename(ctx, reqMove, filepath.Join(workB, "escaped2.txt")); rej == nil || rej.Code != FsCodeOutOfLease {
		t.Fatalf("direct service rename A->B rej=%+v, want %s", rej, FsCodeOutOfLease)
	}

	// 用 B 的租约 ID 但自报任务 A（或任务 A 身份冒用）：身份不匹配 ⇒ 拒绝。
	planBoth := planA
	planBoth.Grants = append(planBoth.Grants, m32PlanFor("taskB", 1, workB).Grants...)
	reqForged := ValidateWriteRequest{
		Plan: planBoth, LeaseID: m32GrantID("taskB", 0, OperationWrite), Operation: OperationWrite,
		RequestedPath: keepB, TaskID: "taskA", Attempt: 1, Principal: AttemptPrincipal("taskA", 1),
	}
	if rej := svc.WriteFile(ctx, reqForged, []byte("hacked")); rej == nil || rej.Code != FsCodeOutOfLease {
		t.Fatalf("forged task identity rej=%+v, want %s", rej, FsCodeOutOfLease)
	}
	reqWrongAttempt := reqWrite
	reqWrongAttempt.Attempt = 2
	reqWrongAttempt.Principal = AttemptPrincipal("taskA", 2)
	if rej := svc.WriteFile(ctx, reqWrongAttempt, []byte("hacked")); rej == nil || rej.Code != FsCodeOutOfLease {
		t.Fatalf("attempt mismatch rej=%+v, want %s", rej, FsCodeOutOfLease)
	}

	// 磁盘未受影响。
	if b, err := os.ReadFile(keepB); err != nil || string(b) != "B-original" {
		t.Fatalf("B worktree modified: content=%q err=%v", b, err)
	}
	for _, p := range []string{
		filepath.Join(workB, "new.txt"),
		filepath.Join(workB, "escaped.txt"),
		filepath.Join(workB, "escaped2.txt"),
		filepath.Join(workA, "stolen.txt"),
	} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("forbidden path appeared: %q (%v)", p, err)
		}
	}
	if b, err := os.ReadFile(crossSrc); err != nil || string(b) != "stay" {
		t.Fatalf("source lost after rejected rename: %q err=%v", b, err)
	}
}

// TestM32_G9_WindowsJunctionNoEscalation 验收 G9：junction/祖先 reparse 不能扩大
// 实际写授权（指向他任务/系统目录/悬空目标都被拒）；每次操作重新解析并校验句柄；
// 删除/重建 junction 后重新校验。真机 srt-win 探针待后续串行执行。
func TestM32_G9_WindowsJunctionNoEscalation(t *testing.T) {
	ctx := context.Background()
	base, workA, workB, _ := m32WinSetup(t)
	keepB := filepath.Join(workB, "keep.txt")
	if err := os.WriteFile(keepB, []byte("B-keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	planA := m32PlanFor("taskA", 1, workA)
	svc := NewFilesystemService()

	t.Run("junction_to_other_task", func(t *testing.T) {
		link := filepath.Join(workA, "linkB")
		makeDirJunctionOrSkip(t, link, workB)

		// 未授权 junction ⇒ unauthorized_reparse_point。
		tfUnauth := NewTaskFilesystem(TaskFilesystemOptions{
			Service: svc, Plan: planA, TaskID: "taskA", Attempt: 1,
		})
		if _, err := tfUnauth.WriteFile(ctx, filepath.Join(link, "x.txt"), []byte("x")); !IsFsRejectionCode(err, ReasonUnauthorizedReparse) {
			t.Fatalf("unauthorized junction err=%v, want %s", err, ReasonUnauthorizedReparse)
		}

		// 显式授权 junction 但真实目标在他任务 ⇒ 包含检查按真实目标拒（out_of_lease）。
		tfAuth := NewTaskFilesystem(TaskFilesystemOptions{
			Service: svc, Plan: planA, TaskID: "taskA", Attempt: 1,
			AuthorizedReparsePaths: []string{link},
		})
		if _, err := tfAuth.WriteFile(ctx, filepath.Join(link, "keep.txt"), []byte("hacked")); !IsFsRejectionCode(err, FsCodeOutOfLease) {
			t.Fatalf("junction overwrite err=%v, want %s", err, FsCodeOutOfLease)
		}
		if _, err := tfAuth.WriteFile(ctx, filepath.Join(link, "new.txt"), []byte("x")); !IsFsRejectionCode(err, FsCodeOutOfLease) {
			t.Fatalf("junction create err=%v, want %s", err, FsCodeOutOfLease)
		}
		if err := tfAuth.Delete(ctx, filepath.Join(link, "keep.txt")); !IsFsRejectionCode(err, FsCodeOutOfLease) {
			t.Fatalf("junction delete err=%v, want %s", err, FsCodeOutOfLease)
		}
		if err := tfAuth.Rename(ctx, filepath.Join(link, "keep.txt"), filepath.Join(workA, "stolen.txt")); !IsFsRejectionCode(err, FsCodeOutOfLease) {
			t.Fatalf("junction rename src err=%v, want %s", err, FsCodeOutOfLease)
		}
		req := ValidateWriteRequest{
			Plan: planA, LeaseID: m32GrantID("taskA", 0, OperationWrite), Operation: OperationWrite,
			RequestedPath: filepath.Join(link, "keep.txt"), TaskID: "taskA", Attempt: 1,
			Principal: AttemptPrincipal("taskA", 1), AuthorizedReparsePaths: []string{link},
		}
		if rej := svc.WriteFile(ctx, req, []byte("hacked")); rej == nil || rej.Code != FsCodeOutOfLease {
			t.Fatalf("direct service via junction rej=%+v, want %s", rej, FsCodeOutOfLease)
		}
		if b, err := os.ReadFile(keepB); err != nil || string(b) != "B-keep" {
			t.Fatalf("B file modified via junction: %q err=%v", b, err)
		}
		for _, p := range []string{filepath.Join(workB, "new.txt"), filepath.Join(workA, "stolen.txt")} {
			if _, err := os.Stat(p); !os.IsNotExist(err) {
				t.Fatalf("path appeared after rejected junction op: %q (%v)", p, err)
			}
		}
	})

	t.Run("junction_to_system_dir", func(t *testing.T) {
		sysDir := os.Getenv("SystemRoot")
		if sysDir == "" {
			t.Skip("SystemRoot not set")
		}
		link := filepath.Join(workA, "syslink")
		makeDirJunctionOrSkip(t, link, sysDir)
		probeBase := "pieqi-m3-2-must-not-exist.txt"
		probe := filepath.Join(link, probeBase)

		tfAuth := NewTaskFilesystem(TaskFilesystemOptions{
			Service: svc, Plan: planA, TaskID: "taskA", Attempt: 1,
			AuthorizedReparsePaths: []string{link},
		})
		if _, err := tfAuth.WriteFile(ctx, probe, []byte("x")); !IsFsRejectionCode(err, FsCodeOutOfLease) {
			t.Fatalf("junction to system dir write err=%v, want %s", err, FsCodeOutOfLease)
		}
		if _, err := os.Stat(filepath.Join(sysDir, probeBase)); !os.IsNotExist(err) {
			t.Fatalf("system dir unexpectedly written: %v", err)
		}
		// 删除 junction 本身也按真实目标判定（在租约外）⇒ 拒绝，不触碰系统目录。
		if err := tfAuth.Delete(ctx, link); !IsFsRejectionCode(err, FsCodeOutOfLease) {
			t.Fatalf("delete junction to system dir err=%v, want %s", err, FsCodeOutOfLease)
		}
		if _, err := os.Lstat(link); err != nil {
			t.Fatalf("junction disappeared after rejected delete: %v", err)
		}
		tfUnauth := NewTaskFilesystem(TaskFilesystemOptions{
			Service: svc, Plan: planA, TaskID: "taskA", Attempt: 1,
		})
		if _, err := tfUnauth.WriteFile(ctx, probe, []byte("x")); !IsFsRejectionCode(err, ReasonUnauthorizedReparse) {
			t.Fatalf("unauthorized system junction err=%v, want %s", err, ReasonUnauthorizedReparse)
		}
	})

	t.Run("ancestor_reparse", func(t *testing.T) {
		anc := filepath.Join(base, "anc")
		makeDirJunctionOrSkip(t, anc, workB)
		target := filepath.Join(anc, "sub", "x.txt")
		if _, err := ResolvePath(target, ResolveOptions{}); ReasonCode(err) != ReasonUnauthorizedReparse {
			t.Fatalf("unauthorized ancestor reparse err=%v, want %s", err, ReasonUnauthorizedReparse)
		}
		res, err := ResolvePath(target, ResolveOptions{AuthorizedReparsePaths: []string{anc}})
		if err != nil {
			t.Fatalf("authorized ancestor resolve: %v", err)
		}
		want, err := ResolvePath(filepath.Join(workB, "sub", "x.txt"), ResolveOptions{})
		if err != nil {
			t.Fatalf("resolve expected target: %v", err)
		}
		if !sameResolvedPath(res.CanonicalPath, want.CanonicalPath) {
			t.Fatalf("ancestor junction canonical=%q want %q", res.CanonicalPath, want.CanonicalPath)
		}
		if !res.IsReparse || len(res.ReparseAncestors) == 0 {
			t.Fatalf("expected reparse metadata: %+v", res)
		}

		mgr := NewMemoryLeaseManager(nil)
		if _, err := mgr.Grant(LeaseGrant{
			LeaseID: "leaseB", TaskID: "taskB", Attempt: 1, Principal: AttemptPrincipal("taskB", 1),
			Resource: Resource{Kind: "path", Value: workB}, Operation: OperationWrite, PolicyVersion: "v5",
		}); err != nil {
			t.Fatal(err)
		}
		grant := LeaseGrant{
			LeaseID: "anc-write", TaskID: "taskC", Attempt: 1, Principal: AttemptPrincipal("taskC", 1),
			Resource: Resource{Kind: "path", Value: filepath.Join(anc, "sub")}, Operation: OperationWrite, PolicyVersion: "v5",
		}
		policyLease := &ContainmentPolicy{
			Leases: mgr, ResolveOptions: ResolveOptions{AuthorizedReparsePaths: []string{anc}},
		}
		if err := policyLease.ValidateGrant(grant); ReasonCode(err) != ReasonLeaseIntersection {
			t.Fatalf("ancestor junction lease grant err=%v, want %s", err, ReasonLeaseIntersection)
		}
		policyForbidden := &ContainmentPolicy{
			Forbidden:      NewForbiddenSet(ForbiddenEntry{Path: workB}),
			ResolveOptions: ResolveOptions{AuthorizedReparsePaths: []string{anc}},
		}
		if err := policyForbidden.ValidateGrant(grant); ReasonCode(err) != ReasonForbiddenPath {
			t.Fatalf("ancestor junction forbidden grant err=%v, want %s", err, ReasonForbiddenPath)
		}
	})

	t.Run("dangling_junction", func(t *testing.T) {
		target := filepath.Join(base, "dangling-target")
		m32MkdirAll(t, target)
		link := filepath.Join(workA, "dangling")
		makeDirJunctionOrSkip(t, link, target)
		if err := os.Remove(target); err != nil {
			t.Fatalf("remove dangling target: %v", err)
		}
		targeted := filepath.Join(link, "child.txt")
		if _, err := ResolvePath(targeted, ResolveOptions{}); ReasonCode(err) != ReasonUnauthorizedReparse {
			t.Fatalf("unauthorized dangling junction err=%v, want %s", err, ReasonUnauthorizedReparse)
		}
		if _, err := ResolvePath(targeted, ResolveOptions{AuthorizedReparsePaths: []string{link}}); err == nil {
			t.Fatalf("dangling junction must not resolve")
		}
		tfAuth := NewTaskFilesystem(TaskFilesystemOptions{
			Service: svc, Plan: planA, TaskID: "taskA", Attempt: 1,
			AuthorizedReparsePaths: []string{link},
		})
		if _, err := tfAuth.WriteFile(ctx, targeted, []byte("x")); err == nil {
			t.Fatalf("write through dangling junction must fail")
		}
		if _, err := os.Stat(target); !os.IsNotExist(err) {
			t.Fatalf("dangling target recreated: %v", err)
		}
	})

	t.Run("recreate_revalidates_not_race_proof", func(t *testing.T) {
		link := filepath.Join(workA, "switch")
		makeDirJunctionOrSkip(t, link, workB)
		tfAuth := NewTaskFilesystem(TaskFilesystemOptions{
			Service: svc, Plan: planA, TaskID: "taskA", Attempt: 1,
			AuthorizedReparsePaths: []string{link},
		})
		if _, err := tfAuth.WriteFile(ctx, filepath.Join(link, "keep.txt"), []byte("hacked")); !IsFsRejectionCode(err, FsCodeOutOfLease) {
			t.Fatalf("initial junction to B err=%v, want %s", err, FsCodeOutOfLease)
		}
		// 删除并重建 junction 指向租约内目录：每次操作重新 Resolve/校验句柄。
		if err := os.Remove(link); err != nil {
			t.Fatalf("remove junction: %v", err)
		}
		inner := filepath.Join(workA, "inner")
		innerSub := filepath.Join(inner, "sub")
		m32MkdirAll(t, innerSub)
		makeDirJunctionOrSkip(t, link, inner)
		// 链接本身作为末段（目标或直接父目录）会被不跟随 reparse 的句柄校验拒绝。
		if _, err := tfAuth.WriteFile(ctx, filepath.Join(link, "ok.txt"), []byte("ok")); err == nil {
			t.Fatalf("writing with reparse link as immediate parent must be rejected")
		} else if code := FsRejectionCode(err); code != FsCodeReparseNotFollowed && code != ReasonUnauthorizedReparse {
			t.Fatalf("immediate-parent reparse err=%v code=%q", err, code)
		}
		// 授权 junction 仅作为中间祖先，且真实目标在租约内时才放行。
		canon, err := tfAuth.WriteFile(ctx, filepath.Join(link, "sub", "ok.txt"), []byte("ok"))
		if err != nil {
			t.Fatalf("write via authorized junction ancestor inside lease: %v", err)
		}
		if !sameResolvedPath(canon, filepath.Join(innerSub, "ok.txt")) {
			t.Fatalf("canonical=%q want %q", canon, filepath.Join(innerSub, "ok.txt"))
		}
		if b, err := os.ReadFile(filepath.Join(innerSub, "ok.txt")); err != nil || string(b) != "ok" {
			t.Fatalf("inner content=%q err=%v", b, err)
		}
		// 再重建指回他任务：重新拒绝，不得沿用旧判断。
		if err := os.Remove(link); err != nil {
			t.Fatalf("remove junction again: %v", err)
		}
		makeDirJunctionOrSkip(t, link, workB)
		if _, err := tfAuth.WriteFile(ctx, filepath.Join(link, "keep.txt"), []byte("hacked")); !IsFsRejectionCode(err, FsCodeOutOfLease) {
			t.Fatalf("recreated junction to B err=%v, want %s", err, FsCodeOutOfLease)
		}
		if b, err := os.ReadFile(keepB); err != nil || string(b) != "B-keep" {
			t.Fatalf("B file modified after recreate: %q err=%v", b, err)
		}
	})

	t.Run("unsafe_forms_case_and_long_path", func(t *testing.T) {
		tf := NewTaskFilesystem(TaskFilesystemOptions{
			Service: svc, Plan: planA, TaskID: "taskA", Attempt: 1,
		})
		bs := string(rune(92))
		cases := []struct {
			name   string
			target string
			code   string
		}{
			{"short-name-8-3", filepath.Join(workA, "PROGRA~1", "evil.txt"), ReasonShortName},
			{"unc-backslash", bs + bs + "server" + bs + "share" + bs + "evil.txt", ReasonUNCDevicePath},
			{"unc-forward", "//server/share/evil.txt", ReasonUNCDevicePath},
			{"device-path", bs + bs + "." + bs + "evil.txt", ReasonUNCDevicePath},
			{"extended-prefix", bs + bs + "?" + bs + workA + bs + "evil.txt", ReasonUNCDevicePath},
			{"ads-stream", filepath.Join(workA, "ok.txt") + ":stream", ReasonColonADS},
			{"traversal", workA + bs + ".." + bs + "taskB" + bs + "keep.txt", ReasonPathTraversal},
			{"reserved-device", filepath.Join(workA, "CON"), ReasonReservedDeviceName},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if _, err := tf.WriteFile(ctx, tc.target, []byte("x")); !IsFsRejectionCode(err, tc.code) {
					t.Fatalf("WriteFile(%q) err=%v, want code %s", tc.target, err, tc.code)
				}
			})
		}

		// 大小写：租约根用小写，目标用大写（Windows 大小写不敏感包含判定）。
		planLower := m32PlanFor("taskA", 1, strings.ToLower(workA))
		tfLower := NewTaskFilesystem(TaskFilesystemOptions{
			Service: svc, Plan: planLower, TaskID: "taskA", Attempt: 1,
		})
		caseTarget := filepath.Join(workA, "case-ok.txt")
		if _, err := tfLower.WriteFile(ctx, strings.ToUpper(caseTarget), []byte("case")); err != nil {
			t.Fatalf("case-variant path within lease rejected: %v", err)
		}

		// 长路径（>260，经父句柄逐级创建，不经 \?\ 前缀）。
		deep := workA
		for i := 0; i < 8; i++ {
			deep = filepath.Join(deep, strings.Repeat(fmt.Sprintf("%d", i), 30))
		}
		longTarget := filepath.Join(deep, "long.txt")
		if len(longTarget) <= 260 {
			t.Fatalf("test setup path length=%d, want >260", len(longTarget))
		}
		canon, err := tf.WriteFile(ctx, longTarget, []byte("long-ok"))
		if err != nil {
			t.Fatalf("long path write rejected: %v", err)
		}
		if !sameResolvedPath(canon, longTarget) {
			t.Fatalf("long canonical=%q want %q", canon, longTarget)
		}
		if b, err := os.ReadFile(longTarget); err != nil || string(b) != "long-ok" {
			t.Fatalf("long path content=%q err=%v", b, err)
		}
	})

	t.Run("deletetree_with_junction_to_other_task_fails_closed", func(t *testing.T) {
		tree := filepath.Join(workA, "tree")
		m32MkdirAll(t, filepath.Join(tree, "sub"))
		if err := os.WriteFile(filepath.Join(tree, "sub", "a.txt"), []byte("a"), 0o644); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(tree, "toB")
		makeDirJunctionOrSkip(t, link, workB)
		tf := NewTaskFilesystem(TaskFilesystemOptions{
			Service: svc, Plan: planA, TaskID: "taskA", Attempt: 1,
		})
		err := tf.DeleteTree(ctx, tree)
		if err == nil {
			t.Fatalf("DeleteTree across junction must fail closed")
		}
		code := FsRejectionCode(err)
		if code != FsCodeReparseNotFollowed && code != FsCodeOutOfLease && code != ReasonUnauthorizedReparse {
			t.Fatalf("DeleteTree err=%v code=%q, want fail-closed reparse/out-of-lease rejection", err, code)
		}
		if b, rerr := os.ReadFile(keepB); rerr != nil || string(b) != "B-keep" {
			t.Fatalf("B file damaged by DeleteTree: %q err=%v", b, rerr)
		}
	})
}
