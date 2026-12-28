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

func TestBuildTaskEnv_GoCaches(t *testing.T) {
	base := t.TempDir()
	workDir := filepath.Join(base, "worktree")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	hostModCache := filepath.Join(base, "host-modcache")
	if err := os.MkdirAll(hostModCache, 0o755); err != nil {
		t.Fatal(err)
	}
	hostEnv := []string{
		"PATH=C:\\tools",
		"GOMODCACHE=" + hostModCache,
	}
	te, err := BuildTaskEnv(TaskEnvOptions{
		TaskID: "task-gocache", Attempt: 1, WorkDir: workDir,
		PrivateRoot: TaskPrivateRoot(filepath.Join(base, "data"), "task-gocache", 1),
		HostEnv:     hostEnv,
	})
	if err != nil {
		t.Fatalf("BuildTaskEnv: %v", err)
	}
	m := envMap(t, te.Env)
	if got := m["GOCACHE"]; got == "" || !strings.HasPrefix(filepath.Clean(got), filepath.Clean(te.TmpDir)) {
		t.Fatalf("GOCACHE=%q must be under writable private tmp %q", got, te.TmpDir)
	}
	if st, err := os.Stat(m["GOCACHE"]); err != nil || !st.IsDir() {
		t.Fatalf("GOCACHE dir not created: %q err=%v", m["GOCACHE"], err)
	}
	if got := m["GOMODCACHE"]; !sameCleanPath(got, hostModCache) {
		t.Fatalf("GOMODCACHE=%q want host module cache %q", got, hostModCache)
	}

	// 服务进程没显式设 GOMODCACHE/GOPATH：按 Go 默认规则从宿主 USERPROFILE 推 go/pkg/mod。
	hostUser := filepath.Join(base, "host-user")
	defaultMod := filepath.Join(hostUser, "go", "pkg", "mod")
	if err := os.MkdirAll(defaultMod, 0o755); err != nil {
		t.Fatal(err)
	}
	te3, err := BuildTaskEnv(TaskEnvOptions{
		TaskID: "task-gocache3", Attempt: 1, WorkDir: workDir,
		PrivateRoot: TaskPrivateRoot(filepath.Join(base, "data"), "task-gocache3", 1),
		HostEnv:     []string{"PATH=C:\\tools", "USERPROFILE=" + hostUser},
	})
	if err != nil {
		t.Fatalf("BuildTaskEnv default gomodcache: %v", err)
	}
	if got := envMap(t, te3.Env)["GOMODCACHE"]; !sameCleanPath(got, defaultMod) {
		t.Fatalf("GOMODCACHE default=%q want %q", got, defaultMod)
	}

	// 宿主无可用模块缓存时退回私有 tmp（仍可写）。
	te2, err := BuildTaskEnv(TaskEnvOptions{
		TaskID: "task-gocache2", Attempt: 1, WorkDir: workDir,
		PrivateRoot: TaskPrivateRoot(filepath.Join(base, "data"), "task-gocache2", 1),
		HostEnv:     []string{"PATH=C:\\tools"},
	})
	if err != nil {
		t.Fatalf("BuildTaskEnv fallback: %v", err)
	}
	m2 := envMap(t, te2.Env)
	if got := m2["GOMODCACHE"]; got == "" || !strings.HasPrefix(filepath.Clean(got), filepath.Clean(te2.TmpDir)) {
		t.Fatalf("GOMODCACHE fallback=%q must be under private tmp %q", got, te2.TmpDir)
	}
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

func TestBuildTaskEnv_UsesHostCodeBuddyConfigWithoutCopy(t *testing.T) {
	base := t.TempDir()
	hostLocal := filepath.Join(base, "host-local")
	hostProfile := filepath.Join(base, "host-profile")
	work := filepath.Join(base, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	authRel := filepath.Join("CodeBuddyExtension", "Data", "Public", "auth", codeBuddyAuthFileName)
	hostAuth := filepath.Join(hostLocal, authRel)
	if err := os.MkdirAll(filepath.Dir(hostAuth), 0o755); err != nil {
		t.Fatal(err)
	}
	const authSecret = "AUTH_HOST_SECRET_VALUE_123"
	if err := os.WriteFile(hostAuth, []byte(authSecret), 0o600); err != nil {
		t.Fatal(err)
	}
	hostCB := filepath.Join(hostProfile, ".codebuddy")
	if err := os.MkdirAll(hostCB, 0o755); err != nil {
		t.Fatal(err)
	}
	const modelsBody = `{"models":["m1"]}`
	const settingsBody = `{"theme":"dark"}`
	if err := os.WriteFile(filepath.Join(hostCB, "models.json"), []byte(modelsBody), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hostCB, "settings.json"), []byte(settingsBody), 0o600); err != nil {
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
	dataRoot := filepath.Join(base, "data")
	te, err := BuildTaskEnv(TaskEnvOptions{
		TaskID: "task-auth-1", Attempt: 1, WorkDir: work,
		DataRoot: dataRoot, HostEnv: hostEnv,
		UseHostCodeBuddyConfig: true,
	})
	if err != nil {
		t.Fatalf("BuildTaskEnv: %v", err)
	}
	if !te.HostCodeBuddy {
		t.Fatal("HostCodeBuddy=false, want true")
	}
	if te.AuthCopied || te.ModelsCopied || te.SettingsCopied {
		t.Fatalf("copy flags must be false (no copy): auth=%v models=%v settings=%v", te.AuthCopied, te.ModelsCopied, te.SettingsCopied)
	}
	if !sameCleanPath(te.CodebuddyConfigDir, hostCB) || !sameCleanPath(te.HostConfigDir, hostCB) {
		t.Fatalf("CodebuddyConfigDir=%q HostConfigDir=%q want host %q", te.CodebuddyConfigDir, te.HostConfigDir, hostCB)
	}
	if !sameCleanPath(te.AuthFile, hostAuth) || !sameCleanPath(te.HostAuthFile, hostAuth) {
		t.Fatalf("AuthFile=%q HostAuthFile=%q want host %q", te.AuthFile, te.HostAuthFile, hostAuth)
	}
	slug, err := CodeBuddyProjectSlug(work)
	if err != nil {
		t.Fatal(err)
	}
	wantProjectDir := filepath.Join(hostCB, "projects", slug)
	if !sameCleanPath(te.HostProjectDir, wantProjectDir) {
		t.Fatalf("HostProjectDir=%q want %q", te.HostProjectDir, wantProjectDir)
	}
	if st, serr := os.Stat(wantProjectDir); serr != nil || !st.IsDir() {
		t.Fatalf("host project dir not pre-created: %v", serr)
	}
	m := envMap(t, te.Env)
	if !sameCleanPath(m["CODEBUDDY_CONFIG_DIR"], hostCB) {
		t.Fatalf("env CODEBUDDY_CONFIG_DIR=%q want host %q", m["CODEBUDDY_CONFIG_DIR"], hostCB)
	}
	if !sameCleanPath(m["PIEQI_SANDBOX_CODEBUDDY_HOST_PROJECT_DIR"], wantProjectDir) ||
		!sameCleanPath(m["PIEQI_SANDBOX_CODEBUDDY_HOST_AUTH_FILE"], hostAuth) {
		t.Fatalf("host codebuddy env missing/wrong: project=%q auth=%q", m["PIEQI_SANDBOX_CODEBUDDY_HOST_PROJECT_DIR"], m["PIEQI_SANDBOX_CODEBUDDY_HOST_AUTH_FILE"])
	}
	// 私有 HOME/tmp 隔离保持；宿主配置不被拷贝进私有根。
	for _, k := range []string{"HOME", "USERPROFILE", "TEMP", "TMP", "APPDATA", "LOCALAPPDATA"} {
		if m[k] == "" || !strings.HasPrefix(filepath.Clean(m[k]), filepath.Clean(te.PrivateRoot)) {
			t.Fatalf("%s=%q not private under %q", k, m[k], te.PrivateRoot)
		}
	}
	privateCBB := filepath.Join(te.HomeDir, ".codebuddy")
	for _, name := range []string{"models.json", "settings.json"} {
		if _, serr := os.Stat(filepath.Join(privateCBB, name)); !os.IsNotExist(serr) {
			t.Fatalf("private copy %s must not exist: %v", name, serr)
		}
	}
	// auth 通过私有根内 junction 直读宿主文件（同一文件对象，非拷贝）。
	if te.AuthViewFile == "" {
		t.Fatal("AuthViewFile is empty; auth junction missing")
	}
	gotAuth, rerr := os.ReadFile(te.AuthViewFile)
	if rerr != nil || string(gotAuth) != authSecret {
		t.Fatalf("auth view read=%q err=%v want host content", string(gotAuth), rerr)
	}
	stHost, _ := os.Stat(hostAuth)
	stView, _ := os.Stat(te.AuthViewFile)
	if stHost == nil || stView == nil || !os.SameFile(stHost, stView) {
		t.Fatalf("auth view is not the host file (copy detected): host=%v view=%v", stHost, stView)
	}
	orig, _ := os.ReadFile(hostAuth)
	if string(orig) != authSecret {
		t.Fatalf("host auth source mutated: %q", string(orig))
	}
	modelsOrig, _ := os.ReadFile(filepath.Join(hostCB, "models.json"))
	if string(modelsOrig) != modelsBody {
		t.Fatalf("host models.json mutated")
	}
	for _, kv := range te.Env {
		if strings.Contains(kv, authSecret) || strings.Contains(kv, "must-not-leak") {
			t.Fatalf("secret leaked into env: %q", kv)
		}
	}
	// 销毁私有根：不得跟随 junction 删除宿主 auth，也不得删除宿主项目状态。
	if err := RemoveTaskPrivateRoot(dataRoot, "task-auth-1", 1); err != nil {
		t.Fatalf("RemoveTaskPrivateRoot: %v", err)
	}
	if _, serr := os.Stat(te.PrivateRoot); !os.IsNotExist(serr) {
		t.Fatalf("private root still exists after destroy: %v", serr)
	}
	if got, rerr := os.ReadFile(hostAuth); rerr != nil || string(got) != authSecret {
		t.Fatalf("host auth damaged after private root removal: %q err=%v", string(got), rerr)
	}
	if got, rerr := os.ReadFile(filepath.Join(hostCB, "models.json")); rerr != nil || string(got) != modelsBody {
		t.Fatalf("host models damaged: err=%v", rerr)
	}
	if st, serr := os.Stat(wantProjectDir); serr != nil || !st.IsDir() {
		t.Fatalf("host project dir removed by private cleanup: %v", serr)
	}
	if err := RemoveTaskPrivateRoot(dataRoot, "task-auth-1", 1); err != nil {
		t.Fatalf("RemoveTaskPrivateRoot idempotent: %v", err)
	}
}

func TestBuildTaskEnv_MissingAuthDirSkipsLinkAndCopy(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	hostProfile := filepath.Join(base, "host-profile")
	te, err := BuildTaskEnv(TaskEnvOptions{
		TaskID: "task-noauth", WorkDir: work, DataRoot: filepath.Join(base, "data"),
		HostEnv: []string{
			"USERPROFILE=" + hostProfile,
			"LOCALAPPDATA=" + filepath.Join(base, "empty-local"),
			"PATH=C:/bin",
		},
		UseHostCodeBuddyConfig: true,
	})
	if err != nil {
		t.Fatalf("BuildTaskEnv: %v", err)
	}
	if te.AuthCopied || te.ModelsCopied || te.SettingsCopied {
		t.Fatal("copy flags must stay false")
	}
	if te.AuthViewFile != "" {
		t.Fatalf("AuthViewFile=%q, want empty without host auth dir", te.AuthViewFile)
	}
	if _, serr := os.Stat(TaskPrivateAuthViewDir(te.PrivateRoot)); !os.IsNotExist(serr) {
		t.Fatalf("private auth path created without host auth dir: %v", serr)
	}
	if _, serr := os.Stat(filepath.Join(te.HomeDir, ".codebuddy", "models.json")); !os.IsNotExist(serr) {
		t.Fatalf("private models copy created: %v", serr)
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
