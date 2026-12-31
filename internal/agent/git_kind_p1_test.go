package agent

import "testing"

// S2b：只读 git 子命令覆盖 + 写子命令不降级 + 复合命令逐段全只读才降级。
// 复用 ClassifyShellCommand / DowngradeReadonlyToolKind，不另造解析器。

func TestGitKindFor_P1ReadonlySubcommands(t *testing.T) {
	for _, c := range []string{
		"git status",
		"git log --oneline -5",
		"git diff HEAD",
		"git show HEAD:README.md",
		"git branch -a",
		"git branch -v",
		"git branch -r",
		"git branch --list",
		"git rev-parse --show-toplevel",
		"git describe --tags --always",
	} {
		got, ok := gitKindFor(c)
		if !ok || got != "read" {
			t.Errorf("gitKindFor(%q) = (%q,%v), want (read,true)", c, got, ok)
		}
	}
}

func TestGitKindFor_P1WriteSubcommandsStayManual(t *testing.T) {
	cases := map[string]string{
		"git commit -m msg": "edit",
		"git add a.go":      "edit",
		"git reset --hard":  "delete",
		"git reset":         "delete",
		"git clean -fd":     "delete",
		"git push":          "execute",
		"git branch -D old": "delete",
	}
	for cmd, want := range cases {
		got, ok := gitKindFor(cmd)
		if !ok {
			t.Errorf("gitKindFor(%q) ok=false, want %q", cmd, want)
			continue
		}
		if got != want {
			t.Errorf("gitKindFor(%q) = %q, want %q", cmd, got, want)
		}
		if got == "read" {
			t.Errorf("write subcommand %q downgraded to read", cmd)
		}
		// 二值降级（DowngradeReadonlyToolKind）绝不把写子命令降成 read。
		if out := DowngradeReadonlyToolKind("execute", cmd); out != "execute" {
			t.Errorf("DowngradeReadonlyToolKind(%q) = %q, want execute", cmd, out)
		}
	}
}

func TestClassifyShellCommand_P1CompositeReadonly(t *testing.T) {
	readonly := []string{
		"cd /repo && git status",
		"cd /repo && git log -1 --oneline",
		"ls | head",
		"grep -n foo a.go | head -20",
		"git status && git diff --stat",
	}
	for _, cmd := range readonly {
		kind, ok := ClassifyShellCommand(cmd)
		if !ok || kind != "read" {
			t.Errorf("ClassifyShellCommand(%q) = (%q,%v), want (read,true)", cmd, kind, ok)
		}
	}
	// 非 git 复合只读：二值降级同样逐段全只读才降级。
	for _, cmd := range []string{"ls | head", "grep -n foo a.go | head -20"} {
		if out := DowngradeReadonlyToolKind("execute", cmd); out != "read" {
			t.Errorf("DowngradeReadonlyToolKind(%q) = %q, want read", cmd, out)
		}
	}

	// 含写命令 / 重定向 / 命令替换：不得整体降成 read。
	conservative := []string{
		"cd /repo && git commit -m msg",
		"ls | head; rm -rf tmp",
		"echo hi > a.txt",
		"ls >> out.txt",
		"echo $(pwd)",
		"cat a.go | tee b.go",
		"sed -i 's/a/b/' a.go",
	}
	for _, cmd := range conservative {
		if kind, ok := ClassifyShellCommand(cmd); ok && kind == "read" {
			t.Errorf("ClassifyShellCommand(%q) downgraded to read", cmd)
		}
		if out := DowngradeReadonlyToolKind("execute", cmd); out == "read" {
			t.Errorf("DowngradeReadonlyToolKind(%q) downgraded to read", cmd)
		}
	}

	// 复合只读 + 写段：最严档不是 read（commit 段 edit）。
	if kind, ok := ClassifyShellCommand("cd /repo && git commit -m msg"); !ok || kind != "edit" {
		t.Errorf("composite commit = (%q,%v), want (edit,true)", kind, ok)
	}
}
