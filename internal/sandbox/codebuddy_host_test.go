package sandbox

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pieqi/internal/codebuddy"
	"pieqi/internal/model"
)

func newTestCodeBuddyHostEnv(t *testing.T) (HostCodeBuddyPaths, string, string, []string) {
	t.Helper()
	base := t.TempDir()
	home := filepath.Join(base, "home")
	work := filepath.Join(base, "work")
	local := filepath.Join(base, "localappdata")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	cb := filepath.Join(home, ".codebuddy")
	if err := os.MkdirAll(filepath.Join(cb, "projects"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(cb, "memory"), 0o755); err != nil {
		t.Fatal(err)
	}
	authDir := filepath.Join(local, "CodeBuddyExtension", "Data", "Public", "auth")
	if err := os.MkdirAll(authDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cb, "models.json"), []byte("MODELS"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cb, "settings.json"), []byte("SETTINGS"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cb, "other.txt"), []byte("OTHER"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(authDir, codeBuddyAuthFileName), []byte("AUTH"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := []string{"USERPROFILE=" + home, "HOME=" + home, "LOCALAPPDATA=" + local}
	paths, err := ResolveHostCodeBuddyPaths(env)
	if err != nil {
		t.Fatalf("ResolveHostCodeBuddyPaths: %v", err)
	}
	return paths, home, work, env
}

func TestCodeBuddyProjectSlug_RuleAndNormalization(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"d:/code/agent/pieqi/pieqi", "d-code-agent-pieqi-pieqi"},
		{"D:/foo_bar.baz/x--y/z/", "D-foo_bar.baz-x-y-z"},
		{"/home/me/repo", "home-me-repo"},
	}
	for _, tc := range cases {
		got, err := compressForTest(tc.in)
		if err != nil {
			t.Fatalf("slug %q: %v", tc.in, err)
		}
		if got != tc.want {
			t.Fatalf("slug %q = %q, want %q", tc.in, got, tc.want)
		}
	}
	longPath := "D:/" + strings.Repeat("a", 260)
	got, err := compressForTest(longPath)
	if err != nil {
		t.Fatal(err)
	}
	if got != "D-"+strings.Repeat("a", 178)+"-1yrdy3w" {
		t.Fatalf("long slug = %q", got)
	}
}

func compressForTest(p string) (string, error) {
	return codebuddy.CompressProjectSlug(p)
}

func TestCodeBuddyProjectSlug_TempAndJunction(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	slug, err := CodeBuddyProjectSlug(work)
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(slug, `/\:`) || slug == "" {
		t.Fatalf("invalid slug %q", slug)
	}
	realDir := filepath.Join(base, "real-target")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(realDir, link); err != nil {
		t.Skipf("symlink/junction unavailable: %v", err)
	}
	wantReal, err := CodeBuddyProjectSlug(realDir)
	if err != nil {
		t.Fatal(err)
	}
	gotLink, err := CodeBuddyProjectSlug(link)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.EqualFold(gotLink, wantReal) {
		t.Fatalf("junction slug=%q want target slug %q", gotLink, wantReal)
	}
}

func TestHostCodeBuddyReadFiles_OnlyThreeExistingFiles(t *testing.T) {
	paths, _, _, _ := newTestCodeBuddyHostEnv(t)
	files := ExistingHostCodeBuddyReadFiles(paths)
	if len(files) != 3 {
		t.Fatalf("read files = %v, want exactly models/settings/auth", files)
	}
	want := map[string]bool{
		strings.ToLower(filepath.Clean(paths.ModelsFile)):   false,
		strings.ToLower(filepath.Clean(paths.SettingsFile)): false,
		strings.ToLower(filepath.Clean(paths.AuthFile)):     false,
	}
	for _, f := range files {
		key := strings.ToLower(filepath.Clean(f))
		if _, ok := want[key]; !ok {
			t.Fatalf("unexpected host read file %q in %v", f, files)
		}
		want[key] = true
	}
	for f, seen := range want {
		if !seen {
			t.Fatalf("missing host read file %s in %v", f, files)
		}
	}
}

func TestTaskFilesystem_CodeBuddyHostScope(t *testing.T) {
	paths, _, work, _ := newTestCodeBuddyHostEnv(t)
	slug, err := HostCodeBuddyProjectDir(paths, work)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(slug, "memory"), 0o700); err != nil {
		t.Fatal(err)
	}
	otherWork := filepath.Join(filepath.Dir(work), "work2")
	if err := os.MkdirAll(otherWork, 0o755); err != nil {
		t.Fatal(err)
	}
	otherSlug, err := HostCodeBuddyProjectDir(paths, otherWork)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(otherSlug, 0o700); err != nil {
		t.Fatal(err)
	}
	// 宿主配置不再生成任何 ACL deny 规格；越权读写由「不在读/写根内（out_of_lease）」
	// + OS 默认拒绝（无 srt-sandbox ACE）保证。
	mgr := NewSecretDenyManager(NewFakeACLBackend())
	plan := LeasePlan{Revision: 1, Grants: []LeaseGrant{
		{LeaseID: "write-slug", TaskID: "t-cb", Attempt: 1, LogicalTaskID: "t-cb", Principal: AttemptPrincipal("t-cb", 1), Operation: OperationWrite, Resource: Resource{Kind: "path", Value: slug}},
		{LeaseID: "read-models", TaskID: "t-cb", Attempt: 1, LogicalTaskID: "t-cb", Principal: AttemptPrincipal("t-cb", 1), Operation: OperationRead, Resource: Resource{Kind: "path", Value: paths.ModelsFile}},
	}}
	tf := NewTaskFilesystem(TaskFilesystemOptions{
		Service: NewFilesystemService(), Plan: plan, LogicalTaskID: "t-cb", TaskID: "t-cb", Attempt: 1,
		SecretDenies: mgr, ReadRoots: ExistingHostCodeBuddyReadFiles(paths),
	})
	// Allowed: read host three files, write own slug/memory.
	if _, rej := tf.CheckRead(paths.ModelsFile); rej != nil {
		t.Fatalf("CheckRead models: %+v", rej)
	}
	if _, rej := tf.CheckRead(paths.SettingsFile); rej != nil {
		t.Fatalf("CheckRead settings: %+v", rej)
	}
	if _, rej := tf.CheckRead(paths.AuthFile); rej != nil {
		t.Fatalf("CheckRead auth: %+v", rej)
	}
	if _, rej := tf.requestFor(filepath.Join(slug, "memory", "MEMORY.md"), OperationWrite); rej != nil {
		t.Fatalf("write own slug memory rejected: %+v", rej)
	}
	// Denied: other host config file, memory, other project, models write.
	// 其它宿主配置/全局 memory 不再做目录级 deny，由「不在读/写根内」（out_of_lease）
	// 拒绝；models/settings/auth 的写与其它项目 slug 的拒绝可落在 out_of_lease 或 deny-write。
	if _, rej := tf.CheckRead(filepath.Join(paths.ConfigDir, "other.txt")); rej == nil || (rej.Code != ReasonSecretDenied && rej.Code != FsCodeOutOfLease) {
		t.Fatalf("read other config file rej=%+v want reject (%s/%s)", rej, ReasonSecretDenied, FsCodeOutOfLease)
	}
	if _, rej := tf.requestFor(filepath.Join(paths.ConfigDir, "memory", "x.md"), OperationWrite); rej == nil || (rej.Code != ReasonSecretDenied && rej.Code != FsCodeOutOfLease) {
		t.Fatalf("write memory rej=%+v want reject (%s/%s)", rej, ReasonSecretDenied, FsCodeOutOfLease)
	}
	if _, rej := tf.requestFor(filepath.Join(otherSlug, "s.jsonl"), OperationWrite); rej != nil && rej.Code != FsCodeOutOfLease && rej.Code != ReasonSecretDenied {
		t.Fatalf("write other slug rej=%+v want reject", rej)
	} else if rej == nil {
		t.Fatal("write other project slug must be rejected")
	}
	if _, rej := tf.requestFor(paths.ModelsFile, OperationWrite); rej == nil {
		t.Fatal("write models must be rejected")
	}
}

func TestTaskStateWriteRootsForTask_CodeBuddyHostVsOther(t *testing.T) {
	base := t.TempDir()
	dataRoot := filepath.Join(base, "data")
	paths, _, work, env := newTestCodeBuddyHostEnv(t)
	cbTask := &model.Task{ID: "cb-task", Agent: "codebuddy", WorktreePath: work}
	roots, err := TaskStateWriteRootsForTask(dataRoot, env, cbTask)
	if err != nil {
		t.Fatalf("TaskStateWriteRootsForTask: %v", err)
	}
	wantProject, err := HostCodeBuddyProjectDir(paths, work)
	if err != nil {
		t.Fatal(err)
	}
	if len(roots) != 2 || !sameCleanPath(roots[0], wantProject) || !strings.HasSuffix(filepath.ToSlash(roots[1]), "/tmp") {
		t.Fatalf("codebuddy write roots=%v want [%q, private tmp]", roots, wantProject)
	}
	if st, serr := os.Stat(wantProject); serr != nil || !st.IsDir() {
		t.Fatalf("host project dir not created: %v", serr)
	}
	otherTask := &model.Task{ID: "claude-task", Agent: "claude", WorktreePath: work}
	otherRoots, err := TaskStateWriteRootsForTask(dataRoot, env, otherTask)
	if err != nil {
		t.Fatal(err)
	}
	wantPrivate := filepath.Join(TaskPrivateRoot(dataRoot, "claude-task", 1), "home", ".claude")
	if len(otherRoots) != 2 || !sameCleanPath(otherRoots[0], wantPrivate) ||
		!strings.HasSuffix(filepath.ToSlash(otherRoots[1]), "/tmp") {
		t.Fatalf("claude write roots=%v want [%q, private tmp]", otherRoots, wantPrivate)
	}
	// 其余 ACP agent 各自拿到私有 HOME 下的状态目录（互不共享）；cursor 额外含
	// 私有 APPDATA\Cursor（CursorExtra ACP 代理写 hook/状态）。
	for agentName, dirName := range map[string]string{"qoder": ".qoder", "dsh": ".dsh", "cursor": ".cursor"} {
		task := &model.Task{ID: "t-" + agentName, Agent: agentName, WorktreePath: work}
		got, err := TaskStateWriteRootsForTask(dataRoot, env, task)
		if err != nil {
			t.Fatalf("%s write roots: %v", agentName, err)
		}
		want := filepath.Join(TaskPrivateRoot(dataRoot, task.ID, 1), "home", dirName)
		wantLen := 2
		if agentName == "cursor" {
			wantLen = 3
		}
		if len(got) != wantLen || !sameCleanPath(got[0], want) || !strings.HasSuffix(filepath.ToSlash(got[len(got)-1]), "/tmp") {
			t.Fatalf("%s write roots=%v want [%q, private tmp] (len=%d)", agentName, got, want, wantLen)
		}
	}
}
