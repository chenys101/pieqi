package sandbox

import (
	"context"
	"errors"
	"testing"
)

// fileIDSelfHealRunner 模拟 srt-win：首次 grant 以 file_id changed 拒绝，
// revoke 返回 revoked，其余 grant 成功。
type fileIDSelfHealRunner struct {
	calls         [][]string
	failGrantOnce bool
}

func (f *fileIDSelfHealRunner) Run(ctx context.Context, name string, args []string, stdin string, env []string) (string, string, error) {
	f.calls = append(f.calls, args)
	if len(args) >= 2 && args[0] == "acl" && args[1] == "grant" {
		if f.failGrantOnce {
			f.failGrantOnce = false
			return "", `srt-win: grant '\\?\C:\auth\info': '\\?\C:\auth\info': file_id changed since prior grant — path was substituted (refusing)`, errors.New("exit status 1")
		}
		return "srt-win: acl grant — 1 path(s) (1 fresh, 0 already held)", "", nil
	}
	if len(args) >= 2 && args[0] == "acl" && args[1] == "revoke" {
		return `[{"path":"\\\\?\\C:\\auth\\info","status":"revoked"}]`, "", nil
	}
	return "", "", nil
}

func (f *fileIDSelfHealRunner) count(op string) int {
	n := 0
	for _, c := range f.calls {
		if len(c) >= 2 && c[0] == "acl" && c[1] == op {
			n++
		}
	}
	return n
}

// 宿主文件被合法刷新（file_id changed）→ GrantRead 自愈：revoke 清旧记录 +
// 全量重授追踪中的 read + 重试，最终成功。
func TestGrantRead_FileIDChangedSelfHeal(t *testing.T) {
	r := &fileIDSelfHealRunner{}
	b := NewSrtWinACLBackend("srt-win.exe", "4242", "S-1-5-21-1-2-3-1006", r)
	// 先成功授一次，建立追踪记录。
	if err := b.GrantRead("principal-a", `C:\auth\info`); err != nil {
		t.Fatalf("seed grant: %v", err)
	}
	r.failGrantOnce = true
	if err := b.GrantRead("principal-a", `C:\auth\info`); err != nil {
		t.Fatalf("self-heal grant must succeed: %v", err)
	}
	if n := r.count("revoke"); n != 1 {
		t.Fatalf("expected exactly 1 holder revoke, got %d", n)
	}
	// seed(1) + 失败(1) + restamp 重授(1) + 重试(1) = 4
	if n := r.count("grant"); n < 4 {
		t.Fatalf("expected >=4 grant calls (seed/fail/restamp/retry), got %d", n)
	}
}

// 非 file_id 错误不触发自愈（fail-closed 原样返回）。
func TestGrantRead_OtherErrorNoSelfHeal(t *testing.T) {
	r := &fileIDSelfHealRunner{}
	b := NewSrtWinACLBackend("srt-win.exe", "4242", "S-1-5-21-1-2-3-1006", r)
	r.failGrantOnce = true
	// 把拒绝文案换成普通 access denied：runner 的 failGrantOnce 文案是 file_id，
	// 这里用一个自定义 runner 覆盖。
	r2 := &otherErrRunner{}
	b.Runner = r2
	if err := b.GrantRead("p", `C:\auth\info`); err == nil {
		t.Fatal("ordinary backend failure must surface")
	}
	if r2.revokes != 0 {
		t.Fatalf("must not revoke on ordinary errors, got %d", r2.revokes)
	}
}

type otherErrRunner struct{ revokes int }

func (o *otherErrRunner) Run(ctx context.Context, name string, args []string, stdin string, env []string) (string, string, error) {
	if len(args) >= 2 && args[0] == "acl" && args[1] == "revoke" {
		o.revokes++
	}
	return "", "WIN32_ERROR(5)", errors.New("exit status 1")
}

func TestIsFileIDChangedError(t *testing.T) {
	if !isFileIDChangedError(errors.New("srt-win: grant 'x': file_id changed since prior grant — path was substituted (refusing)")) {
		t.Fatal("must detect file_id changed")
	}
	if isFileIDChangedError(errors.New("WIN32_ERROR(5)")) || isFileIDChangedError(nil) {
		t.Fatal("must not detect ordinary errors")
	}
}