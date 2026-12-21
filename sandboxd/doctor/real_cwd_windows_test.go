//go:build windows

package doctor

import (
	"context"
	"strings"
	"testing"
)

// 回归：pieqi 服务常驻在 <dataRoot>\bin（沙箱主体不可遍历），探针命令不能
// 继承该 cwd，否则 srt-win exec 的子进程在启动阶段就失败（token_probe_failed）。
func TestExecCommandRunnerUsesNeutralWorkingDir(t *testing.T) {
	dir := probeWorkingDir()
	if dir == "" {
		t.Fatal("probeWorkingDir is empty on windows")
	}
	res, err := (ExecCommandRunner{}).Run(context.Background(), cmdExePath(), []string{"/c", "cd"}, "", nil)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("exit=%d stderr=%s", res.ExitCode, res.Stderr)
	}
	got := strings.TrimSpace(res.Stdout)
	if !strings.EqualFold(got, dir) {
		t.Fatalf("probe command cwd = %q, want neutral dir %q", got, dir)
	}
}
