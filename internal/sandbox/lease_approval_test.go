package sandbox

import (
	"os"
	"path/filepath"
	"testing"

	"pieqi/internal/agent"
	"pieqi/internal/model"
)

func sandboxTaskWithRoot(t *testing.T, root string) *model.Task {
	t.Helper()
	return &model.Task{
		ID: "t-approval", LogicalTaskID: "lt-approval", Attempt: 1,
		SandboxMode:  model.SandboxModeSandbox,
		WorktreePath: root,
		ProjectPath:  root,
	}
}

func grantWriteRoot(t *testing.T, m *MemoryLeaseManager, task *model.Task, root string) {
	t.Helper()
	if _, err := m.Grant(LeaseGrant{
		TaskID: task.ID, LogicalTaskID: task.LogicalTaskID, Attempt: 1,
		Principal: "attempt:" + task.ID + ":1",
		Resource:  Resource{Kind: "path", Value: root},
		Operation: OperationWrite, PolicyVersion: PolicyVersion,
	}); err != nil {
		t.Fatalf("grant write root %q: %v", root, err)
	}
}

func TestLeaseSandbox_NonSandboxTaskAlwaysInLease(t *testing.T) {
	m := NewMemoryLeaseManager(nil)
	sb := NewLeaseSandbox(m)
	plain := &model.Task{ID: "t-plain", Attempt: 1}
	req := agent.PermissionRequest{
		ToolTitle: "Write", ToolKind: "edit", CanonicalOp: OpFSWrite,
		Resources: []string{filepath.Join(t.TempDir(), "outside.txt")},
	}
	if got := sb.Check(plain, req); got != InLease {
		t.Fatalf("non-sandbox task verdict=%v, want InLease", got)
	}
}

func TestLeaseSandbox_ReadAlwaysInLease(t *testing.T) {
	m := NewMemoryLeaseManager(nil)
	sb := NewLeaseSandbox(m)
	root := t.TempDir()
	task := sandboxTaskWithRoot(t, root)
	outside := filepath.Join(t.TempDir(), "secret.txt")

	// fs.read 租约外路径 → 仍 InLease（沙箱不限制读）。
	if got := sb.Check(task, agent.PermissionRequest{
		ToolTitle: "Read", ToolKind: "read", CanonicalOp: OpFSRead,
		Resources: []string{outside},
	}); got != InLease {
		t.Fatalf("fs.read outside=%v, want InLease", got)
	}
	// ToolKind=read 的非文件读类 → InLease。
	if got := sb.Check(task, agent.PermissionRequest{
		ToolTitle: "Glob", ToolKind: "read", CanonicalOp: OpFSSearch,
		Resources: []string{"**/*.go"},
	}); got != InLease {
		t.Fatalf("search=%v, want InLease", got)
	}
}

func TestLeaseSandbox_UnclassifiedBashInLease(t *testing.T) {
	m := NewMemoryLeaseManager(nil)
	sb := NewLeaseSandbox(m)
	root := t.TempDir()
	task := sandboxTaskWithRoot(t, root)
	// codebuddy 形态：未分类 + 反引号包裹的相对路径只读命令 → InLease。
	req := agent.PermissionRequest{
		ToolTitle:    "`git log --oneline -20 && echo \"---STATUS---\" && git status --short`",
		ToolKind:     "",
		Unclassified: true,
	}
	if got := sb.Check(task, req); got != InLease {
		t.Fatalf("unclassified read-only bash=%v, want InLease", got)
	}
}

func TestLeaseSandbox_ShellWriteOutsideIsOutOfLease(t *testing.T) {
	m := NewMemoryLeaseManager(nil)
	sb := NewLeaseSandbox(m)
	root := t.TempDir()
	outsideDir := t.TempDir()
	task := sandboxTaskWithRoot(t, root)
	grantWriteRoot(t, m, task, root)

	outsideFile := filepath.Join(outsideDir, "out.txt")
	cases := []struct {
		name string
		cmd  string
		want Verdict
	}{
		{"redirect outside", `echo hi > "` + outsideFile + `"`, OutOfLease},
		{"append outside", `echo hi >> ` + outsideFile, OutOfLease},
		{"rm outside", `rm -rf "` + outsideDir + `"`, OutOfLease},
		{"cp outside", `cp a.txt "` + outsideFile + `"`, OutOfLease},
		{"redirect inside", `echo hi > ` + filepath.Join(root, "inside.txt"), InLease},
		{"rm inside", `rm -f ` + filepath.Join(root, "inside.txt"), InLease},
		{"read outside (cat)", `cat "` + outsideFile + `"`, InLease},
		{"relative dotdot outside", `echo hi > ../escape-outside.txt`, OutOfLease},
	}
	for _, tc := range cases {
		req := agent.PermissionRequest{
			ToolTitle: "`" + tc.cmd + "`", ToolKind: "", Unclassified: true,
		}
		if got := sb.Check(task, req); got != tc.want {
			t.Fatalf("%s: Check=%v want %v (cmd=%s)", tc.name, got, tc.want, tc.cmd)
		}
	}
}

func TestLeaseSandbox_FSWriteContainment(t *testing.T) {
	m := NewMemoryLeaseManager(nil)
	sb := NewLeaseSandbox(m)
	root := t.TempDir()
	outsideDir := t.TempDir()
	task := sandboxTaskWithRoot(t, root)
	grantWriteRoot(t, m, task, root)

	inside := filepath.Join(root, "sub", "a.txt")
	if got := sb.Check(task, agent.PermissionRequest{
		ToolTitle: "Write", ToolKind: "edit", CanonicalOp: OpFSWrite, Resources: []string{inside},
	}); got != InLease {
		t.Fatalf("fs.write inside=%v, want InLease", got)
	}
	// 大小写/正斜杠差异仍应命中包含匹配（Windows）。
	alt := filepath.ToSlash(inside)
	if got := sb.Check(task, agent.PermissionRequest{
		ToolTitle: "Write", ToolKind: "edit", CanonicalOp: OpFSWrite, Resources: []string{alt},
	}); got != InLease {
		t.Fatalf("fs.write inside (slash form)=%v, want InLease", got)
	}
	outside := filepath.Join(outsideDir, "b.txt")
	if got := sb.Check(task, agent.PermissionRequest{
		ToolTitle: "Write", ToolKind: "edit", CanonicalOp: OpFSWrite, Resources: []string{outside},
	}); got != OutOfLease {
		t.Fatalf("fs.write outside=%v, want OutOfLease", got)
	}
	// 相对路径按 worktree 解析 → 落在根内。
	if got := sb.Check(task, agent.PermissionRequest{
		ToolTitle: "Write", ToolKind: "edit", CanonicalOp: OpFSWrite, Resources: []string{"relative.txt"},
	}); got != InLease {
		t.Fatalf("fs.write relative=%v, want InLease", got)
	}
}

func TestLeaseSandbox_GrantExpandsOutOfLeaseShellWrite(t *testing.T) {
	m := NewMemoryLeaseManager(nil)
	sb := NewLeaseSandbox(m)
	root := t.TempDir()
	outsideDir := t.TempDir()
	task := sandboxTaskWithRoot(t, root)
	grantWriteRoot(t, m, task, root)

	outsideFile := filepath.Join(outsideDir, "out.txt")
	req := agent.PermissionRequest{
		ToolTitle: "`echo hi > " + outsideFile + "`", ToolKind: "", Unclassified: true,
	}
	if got := sb.Check(task, req); got != OutOfLease {
		t.Fatalf("before grant=%v, want OutOfLease", got)
	}
	if err := sb.Grant(task, req, Scope{}); err != nil {
		t.Fatalf("Grant: %v", err)
	}
	// 扩租约后同一请求应判 InLease（写根 = 目标文件所在既有目录）。
	if got := sb.Check(task, req); got != InLease {
		t.Fatalf("after grant=%v, want InLease", got)
	}
	roots := taskLeaseRoots(m, task)
	found := false
	for _, r := range roots {
		if pathCompareKey(r) == pathCompareKey(outsideDir) {
			found = true
		}
	}
	if !found {
		t.Fatalf("grant roots %v missing %q", roots, outsideDir)
	}
}

func TestExistingGrantRoot(t *testing.T) {
	dir := t.TempDir()
	// 不存在文件 → 最近既有祖先目录。
	if got := existingGrantRoot(filepath.Join(dir, "a", "b", "c.txt")); pathCompareKey(got) != pathCompareKey(dir) {
		t.Fatalf("missing file grant root=%q want %q", got, dir)
	}
	// 已存在目录 → 自身。
	if got := existingGrantRoot(dir); pathCompareKey(got) != pathCompareKey(dir) {
		t.Fatalf("existing dir grant root=%q want %q", got, dir)
	}
	// 已存在文件 → 父目录。
	f := filepath.Join(dir, "x.txt")
	if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := existingGrantRoot(f); pathCompareKey(got) != pathCompareKey(dir) {
		t.Fatalf("existing file grant root=%q want %q", got, dir)
	}
	// 卷根拒绝。
	if got := existingGrantRoot(`D:\`); got != "" {
		t.Fatalf("volume root grant root=%q want empty", got)
	}
}

func TestLeaseSandbox_ExplainOutOfLease(t *testing.T) {
	m := NewMemoryLeaseManager(nil)
	sb := NewLeaseSandbox(m)
	root := t.TempDir()
	outsideDir := t.TempDir()
	task := sandboxTaskWithRoot(t, root)
	grantWriteRoot(t, m, task, root)

	// shell 越界写：paths = 越界目标；grantRoots = 实际扩权目录（目标文件所在既有目录）。
	outsideFile := filepath.Join(outsideDir, "out.txt")
	d := sb.ExplainOutOfLease(task, agent.PermissionRequest{
		ToolTitle: "`echo hi > " + outsideFile + "`", ToolKind: "", Unclassified: true,
	})
	if len(d.Paths) != 1 || pathCompareKey(d.Paths[0]) != pathCompareKey(outsideFile) {
		t.Fatalf("shell paths=%v want [%s]", d.Paths, outsideFile)
	}
	if len(d.GrantRoots) != 1 || pathCompareKey(d.GrantRoots[0]) != pathCompareKey(outsideDir) {
		t.Fatalf("shell grantRoots=%v want [%s]", d.GrantRoots, outsideDir)
	}

	// fs.write 越界：同样给出路径与扩权目录。
	d = sb.ExplainOutOfLease(task, agent.PermissionRequest{
		ToolTitle: "Write", ToolKind: "edit", CanonicalOp: OpFSWrite, Resources: []string{outsideFile},
	})
	if len(d.Paths) != 1 || len(d.GrantRoots) != 1 {
		t.Fatalf("fs.write detail=%+v", d)
	}

	// 租约内：空明细。
	d = sb.ExplainOutOfLease(task, agent.PermissionRequest{
		ToolTitle: "Write", ToolKind: "edit", CanonicalOp: OpFSWrite, Resources: []string{filepath.Join(root, "a.txt")},
	})
	if len(d.Paths) != 0 || len(d.GrantRoots) != 0 {
		t.Fatalf("in-lease detail should be empty, got %+v", d)
	}
}
