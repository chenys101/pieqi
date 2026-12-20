package sandbox

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func envMap(t *testing.T, env []string) map[string]string {
	t.Helper()
	m := map[string]string{}
	for _, kv := range env {
		i := strings.IndexByte(kv, '=')
		if i <= 0 {
			t.Fatalf("malformed env entry %q", kv)
		}
		k := kv[:i]
		if _, dup := m[k]; dup {
			t.Fatalf("duplicate env key %q", k)
		}
		m[k] = kv[i+1:]
	}
	return m
}

func TestBuildTaskEnv_WhitelistAndPrivateHome(t *testing.T) {
	base := t.TempDir()
	workDir := filepath.Join(base, "worktree")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	privateRoot := TaskPrivateRoot(filepath.Join(base, "data"), "task-123", 2)
	hostHome := filepath.Join(base, "host-home")
	hostEnv := []string{
		"HOME=" + hostHome,
		"USERPROFILE=" + hostHome,
		"PATH=C:\tools;C:\bin",
		"SystemRoot=C:/Windows",
		"HTTPS_PROXY=http://127.0.0.1:60080",
		"NO_PROXY=127.0.0.1,localhost",
		"http_proxy=http://127.0.0.1:60080",
		"CURSOR_API_KEY=cursor-secret",
		"CODEBUDDY_API_KEY=cb-secret",
		"ANTHROPIC_API_KEY=ant-secret",
		// 绝不能进沙箱 env 的宿主秘密/凭据/管理凭据：
		"PIEQI_HOOK_TOKEN=hook-secret",
		"PIEQI_TUNNEL_CREDENTIAL=host:tunnel:secret",
		"PIEQI_HOST_CREDENTIAL=host:admin:secret",
		"HOST_CREDENTIAL=host:admin:other",
		"AWS_SECRET_ACCESS_KEY=aws-secret",
		"GITHUB_TOKEN=gh-secret",
		"PIEQI_CONFIG=/secret/config.yaml",
		"UNRELATED_HOST_VAR=should-not-leak",
	}
	te, err := BuildTaskEnv(TaskEnvOptions{
		TaskID: "task-123", Attempt: 2, WorkDir: workDir, PrivateRoot: privateRoot, HostEnv: hostEnv,
	})
	if err != nil {
		t.Fatalf("BuildTaskEnv: %v", err)
	}
	m := envMap(t, te.Env)

	// HOME 非空且为任务私有（不是宿主 HOME/USERPROFILE）。
	if m["HOME"] == "" || m["HOME"] != te.HomeDir || m["USERPROFILE"] != te.HomeDir {
		t.Fatalf("HOME/USERPROFILE not private: HOME=%q USERPROFILE=%q want %q", m["HOME"], m["USERPROFILE"], te.HomeDir)
	}
	if strings.EqualFold(m["HOME"], hostHome) {
		t.Fatalf("HOME leaked host home %q", hostHome)
	}
	if !strings.HasPrefix(filepath.Clean(te.HomeDir), filepath.Clean(privateRoot)) {
		t.Fatalf("home %q not under private root %q", te.HomeDir, privateRoot)
	}
	for _, k := range []string{"CLAUDE_CONFIG_DIR", "CODEBUDDY_CONFIG_DIR", "TMP", "TEMP", "TMPDIR"} {
		if m[k] == "" || !strings.HasPrefix(filepath.Clean(m[k]), filepath.Clean(privateRoot)) {
			t.Fatalf("%s=%q must be private under %q", k, m[k], privateRoot)
		}
	}
	for _, dir := range []string{te.HomeDir, te.ClaudeConfigDir, te.CodebuddyConfigDir, te.TmpDir} {
		if st, err := os.Stat(dir); err != nil || !st.IsDir() {
			t.Fatalf("private dir %q not created: %v", dir, err)
		}
	}

	// 四类透传：代理 / 凭据白名单 / PATH / HOME。
	if m["HTTPS_PROXY"] != "http://127.0.0.1:60080" || m["NO_PROXY"] != "127.0.0.1,localhost" || m["http_proxy"] == "" {
		t.Fatalf("proxy pass-through missing: %v", m)
	}
	if m["CURSOR_API_KEY"] != "cursor-secret" || m["CODEBUDDY_API_KEY"] != "cb-secret" || m["ANTHROPIC_API_KEY"] != "ant-secret" {
		t.Fatalf("credential whitelist pass-through missing: %v", m)
	}
	if m["PATH"] != "C:\tools;C:\bin" {
		t.Fatalf("PATH not passed through: %q", m["PATH"])
	}

	// 宿主秘密/管理凭据/未列出的宿主 env 绝不出现。
	for _, k := range []string{
		"PIEQI_HOOK_TOKEN", "PIEQI_TUNNEL_CREDENTIAL", "PIEQI_HOST_CREDENTIAL",
		"HOST_CREDENTIAL", "AWS_SECRET_ACCESS_KEY", "GITHUB_TOKEN",
		"PIEQI_CONFIG", "UNRELATED_HOST_VAR",
	} {
		if _, ok := m[k]; ok {
			t.Fatalf("host secret/var %s leaked into sandbox env: %q", k, m[k])
		}
	}
	for k, v := range m {
		if strings.Contains(v, "host:admin") || strings.Contains(v, "hook-secret") {
			t.Fatalf("secret value leaked via %s=%q", k, v)
		}
	}

	// 固定 GIT_CONFIG_GLOBAL/SYSTEM/COUNT + 精确 safe.directory。
	if m["GIT_CONFIG_GLOBAL"] != te.GitConfigGlobal || m["GIT_CONFIG_SYSTEM"] != te.GitConfigSystem {
		t.Fatalf("git config env wrong: %v", m)
	}
	if !strings.HasPrefix(filepath.Clean(te.GitConfigGlobal), filepath.Clean(privateRoot)) ||
		!strings.HasPrefix(filepath.Clean(te.GitConfigSystem), filepath.Clean(privateRoot)) {
		t.Fatalf("git config files must be private: %q %q", te.GitConfigGlobal, te.GitConfigSystem)
	}
	if m["GIT_CONFIG_COUNT"] != "1" || m["GIT_CONFIG_KEY_0"] != "safe.directory" ||
		!sameCleanPath(m["GIT_CONFIG_VALUE_0"], workDir) {
		t.Fatalf("safe.directory env must be exact worktree: count=%q key=%q value=%q want %q",
			m["GIT_CONFIG_COUNT"], m["GIT_CONFIG_KEY_0"], m["GIT_CONFIG_VALUE_0"], workDir)
	}
	globalCfg, err := os.ReadFile(te.GitConfigGlobal)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(globalCfg), "directory = "+quoteGitConfigValue(workDir)) {
		t.Fatalf("global gitconfig missing quoted exact safe.directory %q: %s", workDir, globalCfg)
	}
	if strings.Contains(string(globalCfg), "directory = *") || strings.Contains(string(globalCfg), "directory = *\n") {
		t.Fatalf("global gitconfig must not contain wildcard safe.directory: %s", globalCfg)
	}
	sysCfg, err := os.ReadFile(te.GitConfigSystem)
	if err != nil || len(sysCfg) != 0 {
		t.Fatalf("system gitconfig must be empty file: len=%d err=%v", len(sysCfg), err)
	}
}

func TestBuildTaskEnv_RequiredFieldsAndNoHostEnv(t *testing.T) {
	base := t.TempDir()
	if _, err := BuildTaskEnv(TaskEnvOptions{WorkDir: base, PrivateRoot: filepath.Join(base, "p")}); err == nil {
		t.Fatal("missing task id must fail")
	}
	if _, err := BuildTaskEnv(TaskEnvOptions{TaskID: "t", PrivateRoot: filepath.Join(base, "p")}); err == nil {
		t.Fatal("missing workdir must fail")
	}
	if _, err := BuildTaskEnv(TaskEnvOptions{TaskID: "t", WorkDir: base}); err == nil {
		t.Fatal("missing private root must fail")
	}
	te, err := BuildTaskEnv(TaskEnvOptions{
		TaskID: "t1", WorkDir: base, PrivateRoot: filepath.Join(base, "private"),
		HostEnv: []string{"CURSOR_API_KEY=agent-key", "PIEQI_HOOK_TOKEN=hook"},
	})
	if err != nil {
		t.Fatal(err)
	}
	m := envMap(t, te.Env)
	if m["CURSOR_API_KEY"] != "agent-key" {
		t.Fatal("credential whitelist missing")
	}
	if _, ok := m["PIEQI_HOOK_TOKEN"]; ok {
		t.Fatal("hook token must never enter sandbox env")
	}
	if m["HOME"] == "" {
		t.Fatal("HOME must be non-empty even without host HOME")
	}
}

func TestBuildTaskEnv_HostDerivedPrivateRootRejectsInjection(t *testing.T) {
	base := t.TempDir()
	taskID := `..\..\evil/..:name` + "\twith space"
	te, err := BuildTaskEnv(TaskEnvOptions{
		TaskID: taskID, Attempt: 2, WorkDir: base, DataRoot: base,
		HostEnv: []string{"PATH=C:\tools"},
	})
	if err != nil {
		t.Fatalf("BuildTaskEnv with DataRoot: %v", err)
	}
	wantRoot := TaskPrivateRoot(base, taskID, 2)
	if !sameCleanPath(te.PrivateRoot, wantRoot) {
		t.Fatalf("PrivateRoot=%q want host-derived %q", te.PrivateRoot, wantRoot)
	}
	tasksRoot := filepath.Join(base, "sandbox", "tasks")
	rel, err := filepath.Rel(tasksRoot, te.PrivateRoot)
	if err != nil || rel == ".." || filepath.IsAbs(rel) || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		t.Fatalf("PrivateRoot escaped host tasks root: root=%q rel=%q err=%v", te.PrivateRoot, rel, err)
	}
	for _, seg := range strings.FieldsFunc(rel, func(r rune) bool { return r == os.PathSeparator || r == '/' }) {
		if seg == "" || seg == "." || seg == ".." {
			t.Fatalf("unsafe task path segment %q in %q", seg, rel)
		}
	}
	for _, p := range []string{te.PrivateRoot, te.HomeDir, te.ClaudeConfigDir, te.CodebuddyConfigDir,
		te.TmpDir, te.GitConfigGlobal, te.GitConfigSystem} {
		rr, rerr := filepath.Rel(tasksRoot, p)
		if rerr != nil || rr == ".." || filepath.IsAbs(rr) || strings.HasPrefix(rr, ".."+string(os.PathSeparator)) {
			t.Fatalf("private path %q escaped %q: rel=%q err=%v", p, tasksRoot, rr, rerr)
		}
	}
	if _, err := os.Stat(filepath.Join(base, "evil")); !os.IsNotExist(err) {
		t.Fatalf("injected task id created path outside host derivation: %v", err)
	}

	// 同时传 DataRoot + PrivateRoot（尝试覆盖宿主派生路径）必须拒绝。
	if _, err := BuildTaskEnv(TaskEnvOptions{
		TaskID: "t", WorkDir: base, DataRoot: base, PrivateRoot: filepath.Join(base, "override"),
	}); err == nil {
		t.Fatal("DataRoot with PrivateRoot override must be rejected")
	}

	// WorkDir 控制字符会破坏 gitconfig 键值（注入 core.sshCommand 等），必须拒绝。
	if _, err := BuildTaskEnv(TaskEnvOptions{
		TaskID: "t", WorkDir: base + "\n[core]\n\tsshCommand = calc",
		PrivateRoot: filepath.Join(base, "p"),
	}); err == nil {
		t.Fatal("workdir control characters must be rejected")
	}

	// 空 DataRoot 且无 PrivateRoot 拒绝。
	if _, err := BuildTaskEnv(TaskEnvOptions{TaskID: "t", WorkDir: base}); err == nil {
		t.Fatal("missing private root must fail")
	}
	// 纯点/分隔符 TaskID 清洗后落回安全单段，不产生空/越界路径。
	root := TaskPrivateRoot(base, `..\..\`, 1)
	if rr, rerr := filepath.Rel(filepath.Join(base, "sandbox", "tasks"), root); rerr != nil ||
		rr == ".." || strings.HasPrefix(rr, ".."+string(os.PathSeparator)) {
		t.Fatalf("sanitized task id escaped: root=%q rel=%q err=%v", root, rr, rerr)
	}
}

func TestBuildTaskEnv_CopiesCodeBuddyAuthAndConfigPrivately(t *testing.T) {
	base := t.TempDir()
	hostLocal := filepath.Join(base, "host-local")
	hostProfile := filepath.Join(base, "host-profile")
	work := filepath.Join(base, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	authRel := filepath.Join("CodeBuddyExtension", "Data", "Public", "auth", "Tencent-Cloud.coding-copilot.info")
	hostAuth := filepath.Join(hostLocal, authRel)
	if err := os.MkdirAll(filepath.Dir(hostAuth), 0o755); err != nil {
		t.Fatal(err)
	}
	const authSecret = "AUTH_COPY_SECRET_VALUE_123"
	if err := os.WriteFile(hostAuth, []byte(authSecret), 0o600); err != nil {
		t.Fatal(err)
	}
	hostCB := filepath.Join(hostProfile, ".codebuddy")
	if err := os.MkdirAll(hostCB, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hostCB, "models.json"), []byte(`{"models":["m1"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hostCB, "settings.json"), []byte(`{"theme":"dark"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	hostEnv := []string{
		"LOCALAPPDATA=" + hostLocal,
		"USERPROFILE=" + hostProfile,
		"PATH=C:/tools;C:/bin",
		"SystemRoot=C:/Windows",
		"COMSPEC=C:/Windows/System32/cmd.exe",
		"PIEQI_HOOK_TOKEN=must-not-leak",
	}
	te, err := BuildTaskEnv(TaskEnvOptions{
		TaskID: "task-auth-1", Attempt: 1, WorkDir: work,
		DataRoot: filepath.Join(base, "data"), HostEnv: hostEnv,
		CopyHostCodeBuddyConfig: true,
	})
	if err != nil {
		t.Fatalf("BuildTaskEnv: %v", err)
	}
	if !te.AuthCopied || !te.ModelsCopied || !te.SettingsCopied {
		t.Fatalf("copied flags auth=%v models=%v settings=%v, want all true", te.AuthCopied, te.ModelsCopied, te.SettingsCopied)
	}
	if !sameCleanPath(te.AuthFile, filepath.Join(te.LocalAppData, authRel)) {
		t.Fatalf("AuthFile=%q not under private LOCALAPPDATA %q", te.AuthFile, te.LocalAppData)
	}
	if !strings.HasPrefix(filepath.Clean(te.AuthFile), filepath.Clean(te.PrivateRoot)) {
		t.Fatalf("AuthFile %q outside private root %q", te.AuthFile, te.PrivateRoot)
	}
	gotAuth, err := os.ReadFile(te.AuthFile)
	if err != nil || string(gotAuth) != authSecret {
		t.Fatalf("private auth copy=%q err=%v", string(gotAuth), err)
	}
	// 宿主原件只读拷贝，内容不变。
	orig, _ := os.ReadFile(hostAuth)
	if string(orig) != authSecret {
		t.Fatalf("host auth source mutated: %q", string(orig))
	}
	for _, name := range []string{"models.json", "settings.json"} {
		p := filepath.Join(te.CodebuddyConfigDir, name)
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("private %s missing: %v", name, err)
		}
	}
	m := envMap(t, te.Env)
	for _, k := range []string{"HOME", "USERPROFILE", "TEMP", "TMP", "APPDATA", "LOCALAPPDATA", "CODEBUDDY_CONFIG_DIR", "PATH", "SystemRoot", "COMSPEC", "PIEQI_TASK_ID"} {
		if m[k] == "" {
			t.Fatalf("required whitelist env %s missing", k)
		}
	}
	if m["PIEQI_TASK_ID"] != "task-auth-1" {
		t.Fatalf("PIEQI_TASK_ID=%q", m["PIEQI_TASK_ID"])
	}
	for _, k := range []string{"TEMP", "TMP", "APPDATA", "LOCALAPPDATA"} {
		if !strings.HasPrefix(filepath.Clean(m[k]), filepath.Clean(te.PrivateRoot)) {
			t.Fatalf("%s=%q not under private root %q", k, m[k], te.PrivateRoot)
		}
	}
	for _, kv := range te.Env {
		if strings.Contains(kv, authSecret) || strings.Contains(kv, "must-not-leak") {
			t.Fatalf("secret leaked into env: %q", kv)
		}
	}
	// 销毁后 auth 副本与私有根消失；重复调用幂等。
	if err := RemoveTaskPrivateRoot(filepath.Join(base, "data"), "task-auth-1", 1); err != nil {
		t.Fatalf("RemoveTaskPrivateRoot: %v", err)
	}
	if _, err := os.Stat(te.AuthFile); !os.IsNotExist(err) {
		t.Fatalf("auth copy still exists after destroy: %v", err)
	}
	if _, err := os.Stat(te.PrivateRoot); !os.IsNotExist(err) {
		t.Fatalf("private root still exists after destroy: %v", err)
	}
	if err := RemoveTaskPrivateRoot(filepath.Join(base, "data"), "task-auth-1", 1); err != nil {
		t.Fatalf("RemoveTaskPrivateRoot idempotent: %v", err)
	}
}

func TestBuildTaskEnv_MissingAuthLeavesCopyAbsent(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	te, err := BuildTaskEnv(TaskEnvOptions{
		TaskID: "task-noauth", WorkDir: work, DataRoot: filepath.Join(base, "data"),
		HostEnv:                 []string{"LOCALAPPDATA=" + filepath.Join(base, "empty-local"), "PATH=C:/bin"},
		CopyHostCodeBuddyConfig: true,
	})
	if err != nil {
		t.Fatalf("BuildTaskEnv: %v", err)
	}
	if te.AuthCopied {
		t.Fatal("AuthCopied=true without host auth source")
	}
	if _, err := os.Stat(te.AuthFile); !os.IsNotExist(err) {
		t.Fatalf("auth file created without host source: %v", err)
	}
}

func TestRemoveAuthCopyOnlyRemovesAuth(t *testing.T) {
	root := t.TempDir()
	auth := filepath.Join(root, "home", "AppData", "Local", "CodeBuddyExtension", "Data", "Public", "auth", "Tencent-Cloud.coding-copilot.info")
	if err := os.MkdirAll(filepath.Dir(auth), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(auth, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(root, "keep.txt")
	if err := os.WriteFile(keep, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RemoveAuthCopy(root); err != nil {
		t.Fatalf("RemoveAuthCopy: %v", err)
	}
	if _, err := os.Stat(auth); !os.IsNotExist(err) {
		t.Fatalf("auth not removed: %v", err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("unrelated file removed: %v", err)
	}
}

func TestBuildTaskEnv_GitConfigQuotesWindowsPath(t *testing.T) {
	base := t.TempDir()
	workDir := filepath.Join(base, "repo", "wt")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	te, err := BuildTaskEnv(TaskEnvOptions{
		TaskID: "task-gitcfg", Attempt: 1, WorkDir: workDir,
		PrivateRoot: filepath.Join(base, "private"),
		HostEnv:     []string{"PATH=C:/tools"},
	})
	if err != nil {
		t.Fatalf("BuildTaskEnv: %v", err)
	}
	globalCfg, err := os.ReadFile(te.GitConfigGlobal)
	if err != nil {
		t.Fatal(err)
	}
	body := string(globalCfg)
	if !strings.Contains(body, "directory = "+quoteGitConfigValue(workDir)) {
		t.Fatalf("global gitconfig missing quoted safe.directory %q: %s", workDir, body)
	}
	winWorkDir := `D:\pieqi-mvp\data\workspace\wt`
	wantQuoted := `"D:\\pieqi-mvp\\data\\workspace\\wt"`
	if got := quoteGitConfigValue(winWorkDir); got != wantQuoted {
		t.Fatalf("quoteGitConfigValue(%q)=%q want %q", winWorkDir, got, wantQuoted)
	}
	if strings.ContainsAny(workDir, `\`) && !strings.Contains(body, `\\`) {
		t.Fatalf("Windows workDir not backslash-escaped in gitconfig: %s", body)
	}
	gitExe, lookErr := exec.LookPath("git")
	if lookErr != nil {
		t.Skip("git not available; skipping git config round-trip check")
	}
	cmd := exec.Command(gitExe, "config", "--file", te.GitConfigGlobal, "--get", "safe.directory")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git config parse failed: %v (config=%s)", err, body)
	}
	if got := strings.TrimSpace(string(out)); !sameCleanPath(got, workDir) {
		t.Fatalf("git config safe.directory=%q want %q", got, workDir)
	}
}
