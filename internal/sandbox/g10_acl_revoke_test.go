package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

type g10Call struct {
	args  []string
	stdin string
}

func (c g10Call) joined() string { return strings.Join(c.args, " ") }

type g10Runner struct {
	calls     []g10Call
	failOn    func(args []string, stdin string) error
	revokeOut string
	forgetOut func(path string) string
}

func g10JSONStatus(path, status string) string {
	b, _ := json.Marshal([]map[string]string{{"path": path, "status": status}})
	return string(b)
}

func (r *g10Runner) Run(ctx context.Context, name string, args []string, stdin string, env []string) (string, string, error) {
	r.calls = append(r.calls, g10Call{args: append([]string(nil), args...), stdin: stdin})
	if r.failOn != nil {
		if err := r.failOn(args, stdin); err != nil {
			return "", err.Error(), err
		}
	}
	if len(args) >= 2 && args[0] == "acl" {
		switch args[1] {
		case "revoke":
			if r.revokeOut != "" {
				return r.revokeOut, "", nil
			}
			return "[]", "", nil
		case "forget":
			path := ""
			for i, a := range args {
				if a == "--json" && i+1 < len(args) {
					path = args[i+1]
				}
			}
			if path == "" && len(args) > 0 {
				path = args[len(args)-1]
			}
			if r.forgetOut != nil {
				return r.forgetOut(path), "", nil
			}
			return g10JSONStatus(path, "removed"), "", nil
		}
	}
	return "", "", nil
}

func g10CallsByOp(calls []g10Call, sub string) []g10Call {
	out := make([]g10Call, 0)
	for _, c := range calls {
		if len(c.args) >= 2 && c.args[0] == "acl" && c.args[1] == sub {
			out = append(out, c)
		}
	}
	return out
}

func TestSrtWinACLBackend_G10WriteUsesPersistentForgetNotPath(t *testing.T) {
	runner := &g10Runner{}
	ad := NewSrtWinACLBackend("srt-win.exe", "1234", "S-1-test", runner)
	work := `C:\repo\work`

	if err := ad.GrantWrite("attempt:t1:1", work); err != nil {
		t.Fatalf("GrantWrite: %v", err)
	}
	if len(runner.calls) != 1 {
		t.Fatalf("calls=%+v", runner.calls)
	}
	first := runner.calls[0]
	if !strings.Contains(first.joined(), "acl grant --persistent --holder-pid 1234 --sandbox-user-sid S-1-test") {
		t.Fatalf("grant args wrong: %+v", first.args)
	}
	var grantPayload map[string][]string
	if err := json.Unmarshal([]byte(first.stdin), &grantPayload); err != nil {
		t.Fatalf("grant stdin invalid json: %v (%s)", err, first.stdin)
	}
	if got := grantPayload["write"]; len(got) != 1 || got[0] != work {
		t.Fatalf("grant stdin write=%v want %s", got, work)
	}

	if err := ad.RevokeWrite("attempt:t1:1", work); err != nil {
		t.Fatalf("RevokeWrite: %v", err)
	}
	if len(runner.calls) != 2 {
		t.Fatalf("calls=%+v", runner.calls)
	}
	forget := runner.calls[1]
	if len(forget.args) != 4 || forget.args[0] != "acl" || forget.args[1] != "forget" ||
		forget.args[2] != "--json" || forget.args[3] != work {
		t.Fatalf("revoke write must call acl forget --json <path>, got %+v", forget.args)
	}
	for _, c := range runner.calls {
		if strings.Contains(c.joined(), "--path") {
			t.Fatalf("CLI must never receive unsupported --path: %+v", c.args)
		}
	}
	// 重复释放幂等（不再触发 CLI）。
	if err := ad.RevokeWrite("attempt:t1:1", work); err != nil {
		t.Fatalf("repeat RevokeWrite: %v", err)
	}
	if len(runner.calls) != 2 {
		t.Fatalf("repeat revoke triggered extra calls: %+v", runner.calls)
	}

	// read 单路径撤销：先 holder 级 revoke，再重授其余 read 路径。
	readA := `C:\repo\a`
	readB := `C:\repo\b`
	if err := ad.GrantRead("attempt:t1:1", readA); err != nil {
		t.Fatal(err)
	}
	if err := ad.GrantRead("attempt:t1:1", readB); err != nil {
		t.Fatal(err)
	}
	before := len(runner.calls)
	if err := ad.RevokeRead("attempt:t1:1", readA); err != nil {
		t.Fatalf("RevokeRead: %v", err)
	}
	if len(runner.calls) != before+2 {
		t.Fatalf("RevokeRead expected revoke+restamp, got %+v", runner.calls[before:])
	}
	rev := runner.calls[before]
	if rev.args[1] != "revoke" || !strings.Contains(rev.joined(), "--holder-pid 1234") ||
		!strings.Contains(rev.joined(), "--sandbox-user-sid S-1-test") ||
		!strings.Contains(rev.joined(), "--json") {
		t.Fatalf("revoke args wrong: %+v", rev.args)
	}
	if strings.Contains(rev.joined(), "--path") {
		t.Fatalf("revoke must not pass --path: %+v", rev.args)
	}
	restamp := runner.calls[before+1]
	if restamp.args[1] != "grant" {
		t.Fatalf("expected restamp grant: %+v", restamp.args)
	}
	var payload map[string][]string
	if err := json.Unmarshal([]byte(restamp.stdin), &payload); err != nil {
		t.Fatalf("restamp stdin invalid json: %v (%s)", err, restamp.stdin)
	}
	if got := payload["read"]; len(got) != 1 || got[0] != readB {
		t.Fatalf("restamp read paths=%v, want [%s]", got, readB)
	}
	if _, hasWrite := payload["write"]; hasWrite {
		t.Fatalf("restamp must not grant write: %s", restamp.stdin)
	}
	if err := ad.RevokeRead("attempt:t1:1", readA); err != nil {
		t.Fatalf("repeat RevokeRead: %v", err)
	}
	if len(runner.calls) != before+2 {
		t.Fatalf("repeat read revoke triggered extra calls: %+v", runner.calls[before+2:])
	}
	// 最后一个 read 撤销：只 revoke，无剩余重授。
	if err := ad.RevokeRead("attempt:t1:1", readB); err != nil {
		t.Fatalf("RevokeRead final: %v", err)
	}
	if len(runner.calls) != before+3 || runner.calls[before+2].args[1] != "revoke" {
		t.Fatalf("final read revoke calls=%+v", runner.calls[before:])
	}
}

func TestSrtWinACLBackend_G10MultiHolderRefcount(t *testing.T) {
	runner := &g10Runner{}
	ad := NewSrtWinACLBackend("srt-win.exe", "1234", "S-1-test", runner)
	work := `C:\repo\work`

	if err := ad.GrantWrite("attempt:t1:1", work); err != nil {
		t.Fatal(err)
	}
	if err := ad.GrantWrite("attempt:t2:1", work); err != nil {
		t.Fatal(err)
	}
	if got := len(g10CallsByOp(runner.calls, "forget")); got != 0 {
		t.Fatalf("forget before last claim: %d", got)
	}
	if err := ad.RevokeWrite("attempt:t1:1", work); err != nil {
		t.Fatalf("revoke first holder: %v", err)
	}
	if got := len(g10CallsByOp(runner.calls, "forget")); got != 0 {
		t.Fatalf("forget while another principal still holds root: %d", got)
	}
	if err := ad.RevokeWrite("attempt:t1:1", work); err != nil {
		t.Fatalf("repeat first revoke: %v", err)
	}
	if err := ad.RevokeWrite("attempt:t2:1", work); err != nil {
		t.Fatalf("revoke last holder: %v", err)
	}
	forgets := g10CallsByOp(runner.calls, "forget")
	if len(forgets) != 1 || forgets[0].args[len(forgets[0].args)-1] != work {
		t.Fatalf("expected exactly one forget for root, got %+v", forgets)
	}
	if err := ad.RevokeWrite("attempt:t2:1", work); err != nil {
		t.Fatalf("repeat last revoke: %v", err)
	}
	if got := len(g10CallsByOp(runner.calls, "forget")); got != 1 {
		t.Fatalf("repeat last revoke triggered extra forget: %d", got)
	}

	readDir := `C:\repo\read`
	if err := ad.GrantRead("attempt:t1:1", readDir); err != nil {
		t.Fatal(err)
	}
	if err := ad.GrantRead("attempt:t2:1", readDir); err != nil {
		t.Fatal(err)
	}
	before := len(g10CallsByOp(runner.calls, "revoke"))
	if err := ad.RevokeRead("attempt:t1:1", readDir); err != nil {
		t.Fatalf("revoke read first holder: %v", err)
	}
	if got := len(g10CallsByOp(runner.calls, "revoke")); got != before {
		t.Fatalf("read revoke called CLI while another principal holds path: %d != %d", got, before)
	}
	if err := ad.RevokeRead("attempt:t2:1", readDir); err != nil {
		t.Fatalf("revoke read last holder: %v", err)
	}
	if got := len(g10CallsByOp(runner.calls, "revoke")); got != before+1 {
		t.Fatalf("read revoke last holder calls=%d want=%d", got, before+1)
	}
	if err := ad.RevokeRead("attempt:t2:1", readDir); err != nil {
		t.Fatalf("repeat read revoke: %v", err)
	}
	if got := len(g10CallsByOp(runner.calls, "revoke")); got != before+1 {
		t.Fatalf("repeat read revoke extra CLI call: %d", got)
	}
}

func TestSrtWinACLBackend_G10RevokeFailureFailClosedAndRetry(t *testing.T) {
	t.Run("forget exit error retains claim", func(t *testing.T) {
		runner := &g10Runner{}
		failForget := true
		runner.failOn = func(args []string, stdin string) error {
			if len(args) >= 2 && args[1] == "forget" && failForget {
				return errors.New("forget boom")
			}
			return nil
		}
		ad := NewSrtWinACLBackend("srt-win.exe", "1234", "S-1-test", runner)
		work := `C:\repo\work`
		if err := ad.GrantWrite("attempt:t1:1", work); err != nil {
			t.Fatal(err)
		}
		if err := ad.RevokeWrite("attempt:t1:1", work); err == nil {
			t.Fatal("forget failure must return error")
		}
		ps, err := ad.ListPrincipals("attempt:")
		if err != nil || len(ps) != 1 || ps[0] != "attempt:t1:1" {
			t.Fatalf("failed revoke must retain claim: principals=%v err=%v", ps, err)
		}
		failForget = false
		if err := ad.RevokeWrite("attempt:t1:1", work); err != nil {
			t.Fatalf("retry RevokeWrite: %v", err)
		}
		ps, _ = ad.ListPrincipals("attempt:")
		if len(ps) != 0 {
			t.Fatalf("claim not removed after retry: %v", ps)
		}
		if got := len(g10CallsByOp(runner.calls, "forget")); got != 2 {
			t.Fatalf("forget calls=%d want=2", got)
		}
	})

	t.Run("forget failed status fail-closed", func(t *testing.T) {
		runner := &g10Runner{forgetOut: func(path string) string { return g10JSONStatus(path, "failed") }}
		ad := NewSrtWinACLBackend("srt-win.exe", "1234", "S-1-test", runner)
		work := `C:\repo\work`
		if err := ad.GrantWrite("attempt:t1:1", work); err != nil {
			t.Fatal(err)
		}
		if err := ad.RevokeWrite("attempt:t1:1", work); err == nil {
			t.Fatal("failed forget status must return error")
		}
		ps, _ := ad.ListPrincipals("")
		if len(ps) != 1 {
			t.Fatalf("failed status revoke must retain claim: %v", ps)
		}
	})

	t.Run("revoke failure and malformed json fail-closed", func(t *testing.T) {
		runner := &g10Runner{}
		failRevoke := true
		runner.failOn = func(args []string, stdin string) error {
			if len(args) >= 2 && args[1] == "revoke" && failRevoke {
				return errors.New("revoke boom")
			}
			return nil
		}
		ad := NewSrtWinACLBackend("srt-win.exe", "1234", "S-1-test", runner)
		readDir := `C:\repo\read`
		if err := ad.GrantRead("attempt:t1:1", readDir); err != nil {
			t.Fatal(err)
		}
		if err := ad.RevokeRead("attempt:t1:1", readDir); err == nil {
			t.Fatal("revoke failure must return error")
		}
		if ps, _ := ad.ListPrincipals("attempt:"); len(ps) != 1 {
			t.Fatalf("revoke failure must retain claim: %v", ps)
		}
		failRevoke = false
		runner.revokeOut = "not-json"
		if err := ad.RevokeRead("attempt:t1:1", readDir); err == nil {
			t.Fatal("malformed revoke output must fail-closed")
		}
		if ps, _ := ad.ListPrincipals("attempt:"); len(ps) != 1 {
			t.Fatalf("malformed output must retain claim: %v", ps)
		}
		runner.revokeOut = ""
		if err := ad.RevokeRead("attempt:t1:1", readDir); err != nil {
			t.Fatalf("retry RevokeRead: %v", err)
		}
	})

	t.Run("restamp failure sets dirty and retry resyncs", func(t *testing.T) {
		runner := &g10Runner{}
		failNextGrant := false
		runner.failOn = func(args []string, stdin string) error {
			if len(args) >= 2 && args[1] == "grant" && failNextGrant {
				failNextGrant = false
				return errors.New("restamp boom")
			}
			return nil
		}
		ad := NewSrtWinACLBackend("srt-win.exe", "1234", "S-1-test", runner)
		a, b := `C:\repo\a`, `C:\repo\b`
		if err := ad.GrantRead("attempt:t1:1", a); err != nil {
			t.Fatal(err)
		}
		if err := ad.GrantRead("attempt:t1:1", b); err != nil {
			t.Fatal(err)
		}
		failNextGrant = true
		if err := ad.RevokeRead("attempt:t1:1", a); err == nil {
			t.Fatal("restamp failure must return error")
		}
		revokes := len(g10CallsByOp(runner.calls, "revoke"))
		if err := ad.RevokeRead("attempt:t1:1", a); err != nil {
			t.Fatalf("retry after restamp failure: %v", err)
		}
		if got := len(g10CallsByOp(runner.calls, "revoke")); got != revokes+1 {
			t.Fatalf("dirty retry did not re-run revoke: %d -> %d", revokes, got)
		}
		if err := ad.RevokeRead("attempt:t1:1", b); err != nil {
			t.Fatalf("revoke remaining read: %v", err)
		}
		if ps, _ := ad.ListPrincipals(""); len(ps) != 0 {
			t.Fatalf("principals left: %v", ps)
		}
	})
}

func TestSrtWinACLBackend_G10ListAndRevokePrincipalReaper(t *testing.T) {
	runner := &g10Runner{}
	ad := NewSrtWinACLBackend("srt-win.exe", "1234", "S-1-test", runner)
	work1, work2, read1 := `C:\repo\w1`, `C:\repo\w2`, `C:\repo\r1`
	if err := ad.GrantWrite("attempt:t1:1", work1); err != nil {
		t.Fatal(err)
	}
	if err := ad.GrantRead("attempt:t1:1", read1); err != nil {
		t.Fatal(err)
	}
	if err := ad.GrantWrite("attempt:t2:1", work2); err != nil {
		t.Fatal(err)
	}
	ps, err := ad.ListPrincipals("attempt:t")
	if err != nil || len(ps) != 2 || ps[0] != "attempt:t1:1" || ps[1] != "attempt:t2:1" {
		t.Fatalf("ListPrincipals=%v err=%v", ps, err)
	}
	if err := ad.RevokePrincipal("attempt:t1:1"); err != nil {
		t.Fatalf("RevokePrincipal: %v", err)
	}
	forgets := g10CallsByOp(runner.calls, "forget")
	if len(forgets) != 1 || forgets[0].args[len(forgets[0].args)-1] != work1 {
		t.Fatalf("RevokePrincipal forget wrong: %+v", forgets)
	}
	if len(g10CallsByOp(runner.calls, "revoke")) != 1 {
		t.Fatalf("RevokePrincipal must revoke session read once: %+v", runner.calls)
	}
	ps, _ = ad.ListPrincipals("attempt:")
	if len(ps) != 1 || ps[0] != "attempt:t2:1" {
		t.Fatalf("after RevokePrincipal principals=%v", ps)
	}

	r := NewReaper(ad)
	res, err := r.ReapAttempt(context.Background(), "t2", 1)
	if err != nil {
		t.Fatalf("ReapAttempt: %v", err)
	}
	if res.Count != 1 || len(res.Principals) != 1 || res.Principals[0] != "attempt:t2:1" {
		t.Fatalf("reap result=%+v", res)
	}
	forgets = g10CallsByOp(runner.calls, "forget")
	if len(forgets) != 2 || forgets[1].args[len(forgets[1].args)-1] != work2 {
		t.Fatalf("Reaper forget wrong: %+v", forgets)
	}
	if ps, _ := ad.ListPrincipals("attempt:"); len(ps) != 0 {
		t.Fatalf("principals left after reap: %v", ps)
	}
	res, err = r.ReapAttempt(context.Background(), "t2", 1)
	if err != nil || res.Count != 0 {
		t.Fatalf("repeat reap result=%+v err=%v", res, err)
	}
}

func TestLeaseApply_G10AdapterWriteRevokeForgetSharedRoot(t *testing.T) {
	runner := &g10Runner{}
	ad := NewSrtWinACLBackend("srt-win.exe", "1234", "S-1-test", runner)
	m := NewMemoryLeaseManager(nil)
	svc := NewLeaseApplyService(m, ad)
	work := `C:\repo\shared-work`
	l1 := m24Grant("l1", "t1", 1, work, OperationWrite)
	l2 := m24Grant("l2", "t2", 1, work, OperationWrite)
	if _, err := svc.Grant(l1); err != nil {
		t.Fatalf("grant l1: %v", err)
	}
	if _, err := svc.Grant(l2); err != nil {
		t.Fatalf("grant l2: %v", err)
	}
	if _, err := svc.Revoke("l1"); err != nil {
		t.Fatalf("revoke l1: %v", err)
	}
	if got := len(g10CallsByOp(runner.calls, "forget")); got != 0 {
		t.Fatalf("revoke l1 forgot shared root while l2 active: %d", got)
	}
	if _, err := svc.Revoke("l2"); err != nil {
		t.Fatalf("revoke l2: %v", err)
	}
	forgets := g10CallsByOp(runner.calls, "forget")
	if len(forgets) != 1 || forgets[0].args[len(forgets[0].args)-1] != work {
		t.Fatalf("revoke last lease must forget root: %+v", forgets)
	}
	for _, c := range runner.calls {
		if strings.Contains(c.joined(), "--path") {
			t.Fatalf("adapter leaked --path: %+v", c.args)
		}
	}
	before := len(runner.calls)
	if _, err := svc.Revoke("l2"); err != nil {
		t.Fatalf("repeat revoke l2: %v", err)
	}
	if len(runner.calls) != before {
		t.Fatalf("repeat revoke triggered CLI calls: %+v", runner.calls[before:])
	}
}

// 回归（N22 真实隔离补验 2026-12-31）：任务租约与预热池租约共享宿主 auth/models/
// settings 读面但 holder 不同；任务清理触发 holder 级 `acl revoke` 时，srt-win 对
// 仍被其他 holder 持有的路径报 stillHeld（按 holder 引用计数，本 holder 已释放）。
// 此前 revokeSession 只认 revoked/absent，把 stillHeld 当失败 → 清理中断、读租约
// 残留 → 后续池认领 doctor 门 restamp 命中已删除私有根而 fail-closed。
func TestSrtWinACLBackend_RevokeSessionAcceptsStillHeld(t *testing.T) {
	entries := []map[string]string{
		{"path": `C:\host\auth`, "status": "stillHeld"},
		{"path": `C:\repo\read`, "status": "revoked"},
	}
	out, _ := json.Marshal(entries)
	runner := &g10Runner{revokeOut: string(out)}
	ad := NewSrtWinACLBackend("srt-win.exe", "1234", "S-1-test", runner)
	readDir := `C:\repo\read`
	if err := ad.GrantRead("attempt:t1:1", readDir); err != nil {
		t.Fatal(err)
	}
	if err := ad.RevokeRead("attempt:t1:1", readDir); err != nil {
		t.Fatalf("holder-scoped revoke must accept stillHeld (another holder holds shared path): %v", err)
	}
	if got := len(g10CallsByOp(runner.calls, "revoke")); got != 1 {
		t.Fatalf("expected one holder revoke, got %d", got)
	}
}

// 未知状态仍须 fail-closed（不能把 stillHeld 的放行扩成任意状态放行）。
func TestSrtWinACLBackend_RevokeSessionUnknownStatusStillFails(t *testing.T) {
	entries := []map[string]string{{"path": `C:\repo\read`, "status": "bogus"}}
	out, _ := json.Marshal(entries)
	runner := &g10Runner{revokeOut: string(out)}
	ad := NewSrtWinACLBackend("srt-win.exe", "1234", "S-1-test", runner)
	readDir := `C:\repo\read`
	if err := ad.GrantRead("attempt:t1:1", readDir); err != nil {
		t.Fatal(err)
	}
	if err := ad.RevokeRead("attempt:t1:1", readDir); err == nil {
		t.Fatal("unknown revoke status must fail closed")
	}
}

// 回归（N22 补验 08:29）：宿主原子刷新 auth token 后旧文件消失，srt-win 报 gone；
// holder 级 revoke 必须视为成功释放，否则残留 deny 记录卡死下一次 deny-write apply。
func TestSrtWinACLBackend_RevokeSessionAcceptsGone(t *testing.T) {
	entries := []map[string]string{{"path": `C:\host\auth\old-file`, "status": "gone"}}
	out, _ := json.Marshal(entries)
	runner := &g10Runner{revokeOut: string(out)}
	ad := NewSrtWinACLBackend("srt-win.exe", "1234", "S-1-test", runner)
	readDir := `C:\repo\read`
	if err := ad.GrantRead("attempt:t1:1", readDir); err != nil {
		t.Fatal(err)
	}
	if err := ad.RevokeRead("attempt:t1:1", readDir); err != nil {
		t.Fatalf("holder-scoped revoke must accept gone (granted file legitimately vanished): %v", err)
	}
}
