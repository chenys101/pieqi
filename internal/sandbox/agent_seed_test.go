package sandbox

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSeedAgentPrivateConfigCopiesMinimalFilesOnce(t *testing.T) {
	base := t.TempDir()
	hostHome := filepath.Join(base, "host")
	dataRoot := filepath.Join(base, "data")
	work := filepath.Join(base, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	hostEnv := []string{"USERPROFILE=" + hostHome, "LOCALAPPDATA=" + filepath.Join(hostHome, "AppData", "Local")}

	cases := []struct {
		agent  string
		host   string // relative to hostHome
		dest   string // relative to private home
		body   string
		absent []string
	}{
		{"qoder", ".qoder/.auth/user", ".qoder/.auth/user", `{"token":"host-token"}`, []string{"home/.qoder/cache"}},
		{"dsh", ".dsh/.credentials.yaml", ".dsh/.credentials.yaml", "MAGPIE_GATEWAY_KEY: x\n", nil},
		{"cursor", ".cursor/cli-config.json", ".cursor/cli-config.json", `{"authInfo":{}}`, nil},
		{"claude", ".claude/settings.json", ".claude/settings.json", `{"env":{}}`, nil},
		{"claude", ".claude.json", ".claude.json", `{"hasCompletedOnboarding":true}`, nil},
	}
	for _, c := range cases {
		src := filepath.Join(hostHome, filepath.FromSlash(c.host))
		if err := os.MkdirAll(filepath.Dir(src), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(src, []byte(c.body), 0o600); err != nil {
			t.Fatal(err)
		}
		taskID := "seed-" + c.agent + "-" + strings.ReplaceAll(c.host, "/", "-")
		te, err := BuildTaskEnv(TaskEnvOptions{
			TaskID: taskID, Attempt: 1, WorkDir: work, DataRoot: dataRoot,
			HostEnv: hostEnv, Agent: c.agent,
		})
		if err != nil {
			t.Fatalf("%s BuildTaskEnv: %v", c.agent, err)
		}
		dst := filepath.Join(te.HomeDir, filepath.FromSlash(c.dest))
		got, err := os.ReadFile(dst)
		if err != nil || string(got) != c.body {
			t.Fatalf("%s seeded %s = %q err=%v, want %q", c.agent, dst, string(got), err, c.body)
		}
		// 第二次构建（续问）不覆盖沙箱内已刷新的副本。
		if err := os.WriteFile(dst, []byte("refreshed-in-sandbox"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := BuildTaskEnv(TaskEnvOptions{
			TaskID: taskID, Attempt: 1, WorkDir: work, DataRoot: dataRoot,
			HostEnv: hostEnv, Agent: c.agent,
		}); err != nil {
			t.Fatalf("%s BuildTaskEnv (resume): %v", c.agent, err)
		}
		if got, _ := os.ReadFile(dst); string(got) != "refreshed-in-sandbox" {
			t.Fatalf("%s resume overwrote private copy: %q", c.agent, string(got))
		}
	}
}
