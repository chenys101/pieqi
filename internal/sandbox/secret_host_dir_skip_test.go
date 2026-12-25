package sandbox

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// skipScanACLRunner 记录 stamp 调用并成功返回（不执行真实 srt-win）。
type skipScanACLRunner struct{ calls int }

func (r *skipScanACLRunner) Run(_ context.Context, _ string, _ []string, _ string, _ []string) (string, string, error) {
	r.calls++
	return "[]", "", nil
}

// TestSecretDeny_HostConfigDirSkipsRecursiveScan 回归：CodeBuddy 宿主配置目录
// （reason=hostCodeBuddyConfigDenyReason，整目录 deny + 精确子路径 carve-out）在
// 目录内含用户合法 reparse point（rules/skills 等 junction）时，必须与
// SecretPolicy.ResolveTargets 的 skipDirScan 例外同口径跳过 ACL 后端 stamp 前的
// 递归硬链接预检；否则 GrantDenyRead 会扫描整棵宿主目录（数秒）并误判 fail-closed。
// 同时验证未豁免 reason 的普通秘密目录仍 fail-closed。
func TestSecretDeny_HostConfigDirSkipsRecursiveScan(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows junction test")
	}
	root := t.TempDir()
	host := filepath.Join(root, "hostcodebuddy")
	if err := os.MkdirAll(filepath.Join(host, "skills"), 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "ext-skill-target")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(host, "skills", "linked-skill")
	if out, err := exec.Command("cmd.exe", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Skipf("cannot create junction on this host: %v (%s)", err, strings.TrimSpace(string(out)))
	}

	// 1) CodeBuddy 宿主配置目录：跳过递归预检，AddHolder 成功。
	runner := &skipScanACLRunner{}
	backend := NewSrtWinACLBackend("srt-win.exe", "1234", "S-1-5-21-1-2-3-1000", runner)
	m := NewSecretDenyManager(backend)
	spec := DenySpec{Path: host, DenyRead: true, DenyWrite: true, Reason: hostCodeBuddyConfigDenyReason}
	if _, err := m.AddHolder(SecretHolder("task-skip-scan", 1), spec); err != nil {
		t.Fatalf("host codebuddy config dir should skip recursive hardlink preflight, got %v", err)
	}
	if runner.calls == 0 {
		t.Fatal("expected backend stamp call for host codebuddy config dir")
	}

	// 2) 普通秘密目录（未豁免）：仍 fail-closed（不得静默放过 reparse point）。
	m2 := NewSecretDenyManager(NewSrtWinACLBackend("srt-win.exe", "1234", "S-1-5-21-1-2-3-1000", &skipScanACLRunner{}))
	spec2 := DenySpec{Path: host, DenyRead: true, DenyWrite: true, Reason: "host_private"}
	_, err := m2.AddHolder(SecretHolder("task-plain-secret", 1), spec2)
	if err == nil {
		t.Fatal("plain host_private dir with reparse point must fail-closed")
	}
	var hle *HardLinkError
	if !errors.As(err, &hle) || hle.Code != ReasonHardLinkInspectFailed {
		t.Fatalf("want HardLinkError(%s), got %v", ReasonHardLinkInspectFailed, err)
	}
}
