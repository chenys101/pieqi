package core

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TK-01 单测面：只验适配层（进程边界 → 三态），不起服务、不碰调度。
//
// 完成判定侧（TK-04 的 NodeDone / 事件 warn）尚未落地，故 AC-4.1 / AC-4.3 里
// 「节点是否完成 / 是否留 warn」用下面两个本地函数模拟调用方口径：
//   - pass / fault 放行完成，fail 不放行；
//   - fault 额外留一条 warn。
//
// 这两条口径由 TK-04 正式实现，本票只保证「三态在类型与取值上可分」。
func testNodeDone(v DocVerdict) bool {
	return v.Kind == DocVerdictPass || v.Kind == DocVerdictFault
}

func testWarned(v DocVerdict) bool {
	return v.Kind == DocVerdictFault && v.Fault != ""
}

// fakeDocValidatorRun 是 docValidatorRun 的可替换实现，捕获命令拼装结果。
type fakeDocValidatorRun struct {
	out      []byte
	code     int
	startErr error
	block    bool // 阻塞到 ctx 超时，用来造 timeout

	name string
	args []string
	dir  string
}

func (f *fakeDocValidatorRun) run(ctx context.Context, name string, args []string, dir string) ([]byte, int, error) {
	f.name, f.args, f.dir = name, args, dir
	if f.block {
		<-ctx.Done()
		return nil, 0, ctx.Err()
	}
	return f.out, f.code, f.startErr
}

// TestDocValidatorHelperProcess 是「真 exec」用例的子进程入口（go test 二进制自exec）。
// 只在 PIEQI_DOC_VALIDATOR_TEST_CHILD=1 时按环境给的输出/退出码直接 os.Exit，
// 绕过 testing 框架末尾的 "PASS" 输出，保证 stdout 就是校验器 JSON。
func TestDocValidatorHelperProcess(t *testing.T) {
	if os.Getenv("PIEQI_DOC_VALIDATOR_TEST_CHILD") != "1" {
		return
	}
	os.Stdout.WriteString(os.Getenv("PIEQI_DOC_VALIDATOR_TEST_OUT"))
	code, _ := strconv.Atoi(os.Getenv("PIEQI_DOC_VALIDATOR_TEST_CODE"))
	os.Exit(code)
}

// AC-4.1：三态取值不同，且导致不同结果 —— fault 放行完成 + warn，fail 不完成。
func TestDocValidator_ThreeStatesDiffer(t *testing.T) {
	pass := (&fakeDocValidatorRun{out: []byte(`{"ok":true}`), code: 0})
	fail := (&fakeDocValidatorRun{out: []byte(`{"ok":false,"violations":["规则1 结构不完整"]}`), code: 1})
	fault := (&fakeDocValidatorRun{out: []byte(`{"error":"usage"}`), code: 2})

	vPass := (docValidator{run: pass.run}).Validate(context.Background(), []string{"docs/a.md"})
	vFail := (docValidator{run: fail.run}).Validate(context.Background(), []string{"docs/a.md"})
	vFault := (docValidator{run: fault.run}).Validate(context.Background(), []string{"docs/a.md"})

	if vPass.Kind != DocVerdictPass || vFail.Kind != DocVerdictFail || vFault.Kind != DocVerdictFault {
		t.Fatalf("三态取值不对：pass=%q fail=%q fault=%q", vPass.Kind, vFail.Kind, vFault.Kind)
	}
	if vFail.Kind == vFault.Kind || vPass.Kind == vFail.Kind || vPass.Kind == vFault.Kind {
		t.Fatal("三态必须互不相同")
	}
	if !vPass.Decided() || !vFail.Decided() || vFault.Decided() {
		t.Fatal("Decided：pass/fail 为 true，fault 为 false（不参与完成判定）")
	}
	if !testNodeDone(vFault) || !testWarned(vFault) {
		t.Fatal("fault 必须 fail-open：节点完成且留 warn")
	}
	if testNodeDone(vFail) {
		t.Fatal("fail 必须阻止节点完成")
	}
	if strings.Contains(strings.Join(vFault.Violations, ""), "校验不通过") {
		t.Fatal("fault 不得被写成「校验不通过」")
	}
	if len(vFail.Violations) < 1 {
		t.Fatal("fail 至少要 1 条逐条原因")
	}
}

// 退出码 / 输出 → 三态 映射全表（design §3.1 唯一判据表）。
func TestDocValidator_ExitCodeMapping(t *testing.T) {
	cases := []struct {
		name        string
		out         string
		code        int
		startErr    error
		wantKind    DocVerdictKind
		wantFault   string
		wantMinViol int
		wantExit    int
	}{
		{"exit0_ok_true", `{"ok":true}`, 0, nil, DocVerdictPass, "", 0, 0},
		{"exit0_non_json", `not json`, 0, nil, DocVerdictFault, DocFaultBadOutput, 0, 0},
		{"exit0_missing_ok", `{"source":"x"}`, 0, nil, DocVerdictFault, DocFaultBadOutput, 0, 0},
		{"exit0_ok_false自相矛盾", `{"ok":false}`, 0, nil, DocVerdictFault, DocFaultBadOutput, 0, 0},
		{"exit1_json_fail", `{"ok":false,"violations":["规则1","规则2"]}`, 1, nil, DocVerdictFail, "", 2, 1},
		{"exit1_object_violations", `{"ok":false,"violations":[{"rule":"min_size","message":"章节最小行数不足"}]}`, 1, nil, DocVerdictFail, "", 1, 1},
		{"exit1_non_json", `校验器崩了`, 1, nil, DocVerdictFail, "", 1, 1},
		{"exit1_empty_violations", `{"ok":false}`, 1, nil, DocVerdictFail, "", 1, 1},
		{"exit2_usage", `{"error":"usage"}`, 2, nil, DocVerdictFault, DocFaultUsage, 0, 2},
		{"exit7_other_nonzero", `whatever`, 7, nil, DocVerdictFault, DocFaultUsage, 0, 7},
		{"start_error", ``, 0, errors.New("executable file not found"), DocVerdictFault, DocFaultMissingCommand, 0, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeDocValidatorRun{out: []byte(tc.out), code: tc.code, startErr: tc.startErr}
			got := (docValidator{run: f.run}).Validate(context.Background(), []string{"docs/a.md"})
			if got.Kind != tc.wantKind {
				t.Fatalf("kind=%q want %q", got.Kind, tc.wantKind)
			}
			if got.Fault != tc.wantFault {
				t.Fatalf("fault=%q want %q", got.Fault, tc.wantFault)
			}
			if len(got.Violations) < tc.wantMinViol {
				t.Fatalf("violations=%d want >=%d", len(got.Violations), tc.wantMinViol)
			}
			if got.ExitCode != tc.wantExit {
				t.Fatalf("exit_code=%d want %d", got.ExitCode, tc.wantExit)
			}
			if !got.CheckedAt.After(time.Time{}) {
				t.Fatal("CheckedAt 应被填充")
			}
		})
	}
}

// AC-4.3：未配置命令 / 命令不可执行 → fault（不是 fail），节点完成 + warn，且不写「校验不通过」。
func TestDocValidator_MissingCommandIsFaultNotFail(t *testing.T) {
	// ① 显式把命令前缀设为空 = 未配置校验器命令。
	t.Run("env_empty_prefix", func(t *testing.T) {
		t.Setenv(docValidatorCmdEnv, "   ")
		f := &fakeDocValidatorRun{out: []byte(`{"ok":false}`), code: 1}
		got := (docValidator{run: f.run}).Validate(context.Background(), []string{"docs/a.md"})
		assertFaultNotFail(t, got, DocFaultMissingCommand)
		if f.name != "" {
			t.Fatal("未配置命令时不得启动进程")
		}
	})

	// ② 进程起不来（ENOENT / 权限），fake 直接给 startErr。
	t.Run("start_error", func(t *testing.T) {
		f := &fakeDocValidatorRun{startErr: errors.New("permission denied")}
		got := (docValidator{run: f.run}).Validate(context.Background(), []string{"docs/a.md"})
		assertFaultNotFail(t, got, DocFaultMissingCommand)
	})

	// ③ 真 exec：前缀指向不存在的可执行文件，走 realDocValidatorRun。
	t.Run("real_nonexistent_binary", func(t *testing.T) {
		t.Setenv(docValidatorCmdEnv, "pieqi-doc-validator-definitely-not-installed")
		got := newDocValidator("").Validate(context.Background(), []string{"docs/a.md"})
		assertFaultNotFail(t, got, DocFaultMissingCommand)
	})
}

func assertFaultNotFail(t *testing.T, got DocVerdict, wantFault string) {
	t.Helper()
	if got.Kind != DocVerdictFault {
		t.Fatalf("kind=%q want fault（绝不能是 fail）", got.Kind)
	}
	if got.Fault != wantFault {
		t.Fatalf("fault=%q want %q", got.Fault, wantFault)
	}
	if got.Decided() {
		t.Fatal("fault 不参与完成判定")
	}
	if !testNodeDone(got) || !testWarned(got) {
		t.Fatal("fault 必须 fail-open：节点完成且留 warn")
	}
	if len(got.Violations) > 0 {
		t.Fatal("fault 不得带逐条违规（那是 fail 的形态）")
	}
}

// 10s 超时 / 被杀 → fault/timeout，不是 fail。
func TestDocValidator_TimeoutIsFault(t *testing.T) {
	if docValidatorTimeout != 10*time.Second {
		t.Fatalf("缺省超时应为 10s，实际 %v", docValidatorTimeout)
	}
	f := &fakeDocValidatorRun{block: true}
	got := (docValidator{run: f.run, timeout: 20 * time.Millisecond}).Validate(context.Background(), []string{"docs/a.md"})
	if got.Kind != DocVerdictFault || got.Fault != DocFaultTimeout {
		t.Fatalf("超时应为 fault/timeout，实际 kind=%q fault=%q", got.Kind, got.Fault)
	}
	if !testNodeDone(got) {
		t.Fatal("timeout 必须 fail-open")
	}
}

// PIEQI_DOC_VALIDATOR_CMD 整段替换命令前缀，追加 --doc <paths> --json；workDir 透传。
func TestDocValidator_EnvCmdPrefixReplacement(t *testing.T) {
	t.Setenv(docValidatorCmdEnv, "mytool --flag value")
	f := &fakeDocValidatorRun{out: []byte(`{"ok":true}`), code: 0}
	got := (docValidator{run: f.run, workDir: "/repo"}).Validate(
		context.Background(), []string{"docs/a.md", "docs/b.md"})

	if got.Kind != DocVerdictPass {
		t.Fatalf("kind=%q want pass", got.Kind)
	}
	if f.name != "mytool" {
		t.Fatalf("name=%q want mytool", f.name)
	}
	wantArgs := []string{"--flag", "value", "--doc", "docs/a.md", "docs/b.md", "--json"}
	if strings.Join(f.args, "|") != strings.Join(wantArgs, "|") {
		t.Fatalf("args=%v want %v", f.args, wantArgs)
	}
	if f.dir != "/repo" {
		t.Fatalf("dir=%q want /repo", f.dir)
	}
}

// 未设环境变量、未注入配置 → 用缺省命令常量（只在本文件定义），不落到别处。
func TestDocValidator_DefaultCmdPrefix(t *testing.T) {
	f := &fakeDocValidatorRun{out: []byte(`{"ok":true}`), code: 0}
	got := (docValidator{run: f.run}).Validate(context.Background(), []string{"docs/a.md"})
	if got.Kind != DocVerdictPass {
		t.Fatalf("kind=%q want pass", got.Kind)
	}
	fields := strings.Fields(defaultDocValidatorCmd)
	if len(fields) != 2 || fields[0] != "node" || fields[1] != acGateScriptPath {
		t.Fatalf("缺省命令形态异常：%q", defaultDocValidatorCmd)
	}
	if f.name != fields[0] {
		t.Fatalf("name=%q want %q", f.name, fields[0])
	}
	wantArgs := []string{acGateScriptPath, "--doc", "docs/a.md", "--json"}
	if strings.Join(f.args, "|") != strings.Join(wantArgs, "|") {
		t.Fatalf("args=%v want %v", f.args, wantArgs)
	}
}

// 真 exec 端到端：环境变量前缀替换 → 子进程退出码 / stdout → 三态。
// 用 go test 二进制自 exec（helper process），不依赖 node / 外部夹具。
func TestDocValidator_EnvCmdRealExec(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(exe, " \t") {
		t.Skip("测试二进制路径含空格，strings.Fields 会拆断前缀，跳过真 exec 用例")
	}
	prefix := exe + " -test.run=^TestDocValidatorHelperProcess$ --"

	cases := []struct {
		name     string
		out      string
		code     int
		wantKind DocVerdictKind
	}{
		{"pass", `{"ok":true}`, 0, DocVerdictPass},
		{"fail", `{"ok":false,"violations":["bad"]}`, 1, DocVerdictFail},
		{"usage", `{"error":"usage"}`, 2, DocVerdictFault},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PIEQI_DOC_VALIDATOR_TEST_CHILD", "1")
			t.Setenv("PIEQI_DOC_VALIDATOR_TEST_OUT", tc.out)
			t.Setenv("PIEQI_DOC_VALIDATOR_TEST_CODE", strconv.Itoa(tc.code))
			t.Setenv(docValidatorCmdEnv, prefix)
			got := newDocValidator("").Validate(context.Background(), []string{"docs/a.md"})
			if got.Kind != tc.wantKind {
				t.Fatalf("kind=%q want %q (fault=%q exit=%d)", got.Kind, tc.wantKind, got.Fault, got.ExitCode)
			}
		})
	}
}
