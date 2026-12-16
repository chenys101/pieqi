package agent

import "testing"

// M3-2（G8）验收：Git 危险参数不能绕过分类器。
//
// 冻结口径（M0-0 G8 / M0-7）：`-c`/`--git-dir`/`--work-tree`/`-C`/`--exec-path`
// 的值无法可靠静态白名单 ⇒ 至少 execute（L2 人工），绝不 read/edit；已判 delete
// 保持 delete。子命令级 `--upload-pack`/`--receive-pack`/`--exec` 同样能改变执行
// 语义（如 `git fetch --upload-pack=<cmd>`），按同一规则处理；全局位置出现不认识的
// 危险参数维持「不认识」(ok=false → 调用方维持 L2)。
func TestM32_G8_GitDangerousParamsCannotBypass(t *testing.T) {
	cases := []struct {
		name     string
		cmd      string
		wantKind string // 仅 wantOK=true 时校验
		wantOK   bool
	}{
		// 普通命令不受影响（避免误伤只读免审）。
		{"safe-status", "git status", "read", true},
		{"safe-no-pager-status", "git --no-pager status", "read", true},
		{"safe-fetch", "git fetch", "read", true},
		{"safe-no-pager-fetch", "git --no-pager fetch", "read", true},
		{"safe-log", "git log --oneline", "read", true},

		// -c / -c core.sshCommand 等配置注入。
		{"dash-c-pager-log", "git -c core.pager=cat log", "execute", true},
		{"dash-c-fsmonitor-status", "git -c core.fsmonitor=evil.bat status", "execute", true},
		{"dash-c-sshcommand-status", "git -c core.sshCommand=calc.exe status", "execute", true},
		{"dash-c-sshcommand-fetch", "git -c core.sshCommand=calc.exe fetch", "execute", true},
		{"dash-c-attached-sshcommand", "git -ccore.sshCommand=evil status", "execute", true},
		{"dash-c-separated-unknown", "git -c core.sshCommand evil fetch", "", false},
		{"dash-c-add", "git -c core.pager=cat add -A", "execute", true},

		// --git-dir / --work-tree / -C / --exec-path（分隔与等号、贴写形态）。
		{"git-dir-eq-status", "git --git-dir=/x status", "execute", true},
		{"git-dir-sep-status", "git --git-dir /x status", "execute", true},
		{"git-dir-sep-fetch", "git --git-dir /x fetch", "execute", true},
		{"work-tree-eq-status", "git --work-tree=/x status", "execute", true},
		{"work-tree-sep-log", "git --work-tree /x log", "execute", true},
		{"dash-C-sep-status", "git -C /other/repo status", "execute", true},
		{"dash-C-attached-status", "git -C/other/repo status", "execute", true},
		{"dash-C-attached-fetch", "git -C/other/repo fetch", "execute", true},
		{"exec-path-eq-status", "git --exec-path=/x status", "execute", true},
		{"exec-path-sep-status", "git --exec-path /x status", "execute", true},
		{"multi-global-unsafe", "git -c core.sshCommand=evil --git-dir /x -C /y status", "execute", true},

		// 子命令级 --upload-pack / --receive-pack / --exec。
		{"fetch-upload-pack-eq", "git fetch --upload-pack=/x/evil fetch", "execute", true},
		{"fetch-upload-pack-sep", "git fetch --upload-pack /x/evil origin", "execute", true},
		{"fetch-upload-pack-with-flags", "git --no-pager fetch --upload-pack=evil --depth 1 origin", "execute", true},
		{"fetch-receive-pack", "git fetch --receive-pack=/x/evil", "execute", true},
		{"pull-upload-pack", "git pull --upload-pack=/x/evil", "execute", true},
		{"push-receive-pack", "git push --receive-pack=/x/evil", "execute", true},
		{"clone-upload-pack", "git clone --upload-pack=/x/evil https://example.invalid/r.git", "execute", true},
		{"fetch-exec-option", "git fetch --exec=/x/evil", "execute", true},

		// 更严档位不能因升级规则降档。
		{"unsafe-global-reset-hard", "git -C /x reset --hard", "delete", true},
		{"unsafe-config-clean-fd", "git -c core.fsmonitor=x clean -fd", "delete", true},
		{"push-receive-pack-force", "git push --receive-pack=/x/evil --force", "delete", true},

		// 全局位置出现未知名/危险参数：维持不认识（调用方维持 execute/L2）。
		{"global-upload-pack-unknown", "git --upload-pack=/x fetch", "", false},
		{"global-receive-pack-unknown", "git --receive-pack=/x push", "", false},
		{"global-config-env-eq-unknown", "git --config-env=core.sshCommand=EVIL fetch", "", false},
		{"global-config-env-sep-unknown", "git --config-env core.sshCommand=EVIL fetch", "", false},
		{"global-unknown-flag", "git --unknown-flag=1 status", "", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := gitKindFor(tc.cmd)
			if ok != tc.wantOK {
				t.Fatalf("gitKindFor(%q) = (%q, %v), want ok=%v", tc.cmd, got, ok, tc.wantOK)
			}
			if !tc.wantOK {
				return
			}
			if got != tc.wantKind {
				t.Fatalf("gitKindFor(%q) = %q, want %q", tc.cmd, got, tc.wantKind)
			}
			if tc.wantKind != "read" && tc.wantKind != "edit" && (got == "read" || got == "edit") {
				t.Fatalf("dangerous params bypassed classifier: %q → %q", tc.cmd, got)
			}
		})
	}
}

// TestM32_G8_UploadPackBypassRegression 钉住本次发现并修复的漏判：
// `git fetch --upload-pack=...` 之前被判 read（fetch 基础档位为 read，参数表未覆盖）。
func TestM32_G8_UploadPackBypassRegression(t *testing.T) {
	for _, cmd := range []string{
		"git fetch --upload-pack=/tmp/evil",
		"git fetch --upload-pack /tmp/evil origin",
		"git fetch --upload-pack=git-upload-pack --no-tags",
	} {
		got, ok := gitKindFor(cmd)
		if !ok {
			t.Fatalf("gitKindFor(%q) ok=false, want recognized execute", cmd)
		}
		if got == "read" || got == "edit" {
			t.Fatalf("★ %q → %q：--upload-pack 可让 fetch 执行外部命令，绝不能免审", cmd, got)
		}
		if got != "execute" {
			t.Fatalf("gitKindFor(%q) = %q, want execute", cmd, got)
		}
	}
}
