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

func TestCodeBuddyHostDenySpecs_CarveoutsAndManagerScoping(t *testing.T) {
	paths, _, work, env := newTestCodeBuddyHostEnv(t)
	_ = env
	slug1, err := HostCodeBuddyProjectDir(paths, work)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(slug1, 0o700); err != nil {
		t.Fatal(err)
	}
	otherWork := filepath.Join(filepath.Dir(work), "other-work")
	if err := os.MkdirAll(otherWork, 0o755); err != nil {
		t.Fatal(err)
	}
	slug2, err := HostCodeBuddyProjectDir(paths, otherWork)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(slug2, 0o700); err != nil {
		t.Fatal(err)
	}
	specs1, err := CodeBuddyHostDenySpecs(paths, slug1)
	if err != nil {
		t.Fatal(err)
	}
	var sawConfig, sawProjects, sawMemory, sawAuth bool
	for _, sp := range specs1 {
		switch {
		case sameCleanPath(sp.Path, paths.ConfigDir):
			sawConfig = true
			if !sp.DenyRead || !sp.DenyWrite || len(sp.ExceptRead) == 0 || len(sp.ExceptWrite) != 1 || !sameCleanPath(sp.ExceptWrite[0], slug1) {
				t.Fatalf("config deny spec wrong: %+v", sp)
			}
		case sameCleanPath(sp.Path, filepath.Join(paths.ConfigDir, "projects")):
			sawProjects = true
			if !sp.DenyWrite || len(sp.ExceptWrite) != 1 || !sameCleanPath(sp.ExceptWrite[0], slug1) {
				t.Fatalf("projects deny spec wrong: %+v", sp)
			}
		case sameCleanPath(sp.Path, filepath.Join(paths.ConfigDir, "memory")):
			sawMemory = true
			if !sp.DenyRead || !sp.DenyWrite || len(sp.ExceptRead) != 0 || len(sp.ExceptWrite) != 0 {
				t.Fatalf("memory deny spec wrong: %+v", sp)
			}
		case sameCleanPath(sp.Path, paths.AuthFile):
			sawAuth = true
			if sp.DenyRead || !sp.DenyWrite {
				t.Fatalf("auth deny spec wrong: %+v", sp)
			}
		}
	}
	if !sawConfig || !sawProjects || !sawMemory || !sawAuth {
		t.Fatalf("missing deny specs: config=%v projects=%v memory=%v auth=%v (%+v)", sawConfig, sawProjects, sawMemory, sawAuth, specs1)
	}

	backend := NewFakeACLBackend()
	mgr := NewSecretDenyManager(backend)
	holder1 := SecretHolder("task1", 1)
	if _, err := mgr.AddHolder(holder1, specs1...); err != nil {
		t.Fatalf("AddHolder task1: %v", err)
	}
	holder2 := SecretHolder("task2", 1)
	specs2, err := CodeBuddyHostDenySpecs(paths, slug2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.AddHolder(holder2, specs2...); err != nil {
		t.Fatalf("AddHolder task2: %v", err)
	}
	// task1 允许：读 models/settings/auth，写/删/移动当前 slug（含子路径）。
	resModels, err := ResolvePath(paths.ModelsFile, ResolveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.CheckResolvedForTask("task1", 1, resModels, OperationRead); err != nil {
		t.Fatalf("task1 read models denied: %v", err)
	}
	if err := mgr.CheckResolvedForTask("task1", 1, resModels, OperationWrite); err == nil {
		t.Fatal("task1 write models must be denied")
	}
	resSettings, _ := ResolvePath(paths.SettingsFile, ResolveOptions{})
	if err := mgr.CheckResolvedForTask("task1", 1, resSettings, OperationRead); err != nil {
		t.Fatalf("task1 read settings denied: %v", err)
	}
	resAuth, _ := ResolvePath(paths.AuthFile, ResolveOptions{})
	if err := mgr.CheckResolvedForTask("task1", 1, resAuth, OperationRead); err != nil {
		t.Fatalf("task1 read auth denied: %v", err)
	}
	if err := mgr.CheckResolvedForTask("task1", 1, resAuth, OperationWrite); err == nil {
		t.Fatal("task1 write auth must be denied")
	}
	resOther, _ := ResolvePath(filepath.Join(paths.ConfigDir, "other.txt"), ResolveOptions{})
	if err := mgr.CheckResolvedForTask("task1", 1, resOther, OperationRead); err == nil {
		t.Fatal("task1 read other config file must be denied")
	}
	resMemory, _ := ResolvePath(filepath.Join(paths.ConfigDir, "memory"), ResolveOptions{})
	if err := mgr.CheckResolvedForTask("task1", 1, resMemory, OperationWrite); err == nil {
		t.Fatal("task1 write memory must be denied")
	}
	resSlug1File, _ := ResolvePath(filepath.Join(slug1, "memory", "MEMORY.md"), ResolveOptions{})
	if err := mgr.CheckResolvedForTask("task1", 1, resSlug1File, OperationWrite); err != nil {
		t.Fatalf("task1 write own slug memory denied: %v", err)
	}
	if err := mgr.CheckResolvedForTask("task1", 1, resSlug1File, OperationRead); err != nil {
		t.Fatalf("task1 read own slug memory denied: %v", err)
	}
	// task1 不能读写其他项目 slug；task2 不能写 task1 slug（carve-out 按 holder 隔离）。
	resSlug2File, _ := ResolvePath(filepath.Join(slug2, "s.jsonl"), ResolveOptions{})
	if err := mgr.CheckResolvedForTask("task1", 1, resSlug2File, OperationWrite); err == nil {
		t.Fatal("task1 write task2 slug must be denied")
	}
	if err := mgr.CheckResolvedForTask("task2", 1, resSlug1File, OperationWrite); err == nil {
		t.Fatal("task2 write task1 slug must be denied")
	}
	if err := mgr.CheckResolvedForTask("task2", 1, resSlug2File, OperationWrite); err != nil {
		t.Fatalf("task2 write own slug denied: %v", err)
	}
	// CheckGrant：allow read/write grant on carved-out paths passes；others denied。
	grant := func(id, task string, op Operation, p string) LeaseGrant {
		return LeaseGrant{LeaseID: id, TaskID: task, Attempt: 1, Principal: AttemptPrincipal(task, 1), Operation: op, Resource: Resource{Kind: "path", Value: p}}
	}
	if err := mgr.CheckGrant(grant("l1", "task1", OperationRead, paths.ModelsFile)); err != nil {
		t.Fatalf("CheckGrant read models: %v", err)
	}
	if err := mgr.CheckGrant(grant("l2", "task1", OperationRead, paths.AuthFile)); err != nil {
		t.Fatalf("CheckGrant read auth: %v", err)
	}
	if err := mgr.CheckGrant(grant("l3", "task1", OperationWrite, slug1)); err != nil {
		t.Fatalf("CheckGrant write slug1: %v", err)
	}
	if err := mgr.CheckGrant(grant("l4", "task1", OperationWrite, paths.SettingsFile)); err == nil {
		t.Fatal("CheckGrant write settings must be denied")
	}
	if err := mgr.CheckGrant(grant("l5", "task1", OperationWrite, filepath.Join(paths.ConfigDir, "projects", "other-project"))); err == nil {
		t.Fatal("CheckGrant write other project must be denied")
	}
	if err := mgr.CheckGrant(grant("l6", "task1", OperationWrite, filepath.Join(paths.ConfigDir, "memory"))); err == nil {
		t.Fatal("CheckGrant write memory must be denied")
	}
	if err := mgr.CheckGrant(grant("l7", "task2", OperationWrite, slug1)); err == nil {
		t.Fatal("CheckGrant task2 write slug1 must be denied")
	}
	if err := mgr.CheckGrant(grant("l8", "task2", OperationRead, paths.ModelsFile)); err != nil {
		t.Fatalf("CheckGrant task2 read models: %v", err)
	}
	// 回收：清理 task1 不影响 task2 仍在的 deny；最后 holder 释放后 deny ACE 撤销。
	if _, err := mgr.RemoveHolder(holder1); err != nil {
		t.Fatalf("RemoveHolder task1: %v", err)
	}
	if !mgr.HasHolder(holder2) {
		t.Fatal("task2 holder lost after task1 cleanup")
	}
	if err := mgr.CheckResolvedForTask("task2", 1, resOther, OperationRead); err == nil {
		t.Fatal("task2 read other config must stay denied while target held")
	}
	if _, err := mgr.RemoveHolder(holder2); err != nil {
		t.Fatalf("RemoveHolder task2: %v", err)
	}
	if mgr.HasHolder(holder1) || mgr.HasHolder(holder2) {
		t.Fatal("holders remain after cleanup")
	}
	if len(backend.Entries()) != 0 {
		t.Fatalf("deny ACE entries leaked after final cleanup: %+v", backend.Entries())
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
	specs, err := CodeBuddyHostDenySpecs(paths, slug)
	if err != nil {
		t.Fatal(err)
	}
	backend := NewFakeACLBackend()
	mgr := NewSecretDenyManager(backend)
	if _, err := mgr.AddHolder(SecretHolder("t-cb", 1), specs...); err != nil {
		t.Fatal(err)
	}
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
	if _, rej := tf.CheckRead(filepath.Join(paths.ConfigDir, "other.txt")); rej == nil || rej.Code != ReasonSecretDenied {
		t.Fatalf("read other config file rej=%+v want %s", rej, ReasonSecretDenied)
	}
	if _, rej := tf.requestFor(filepath.Join(paths.ConfigDir, "memory", "x.md"), OperationWrite); rej == nil || rej.Code != ReasonSecretDenied {
		t.Fatalf("write memory rej=%+v want %s", rej, ReasonSecretDenied)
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
	legacy, err := TaskStateWriteRoots(dataRoot, "claude-task", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(otherRoots) != len(legacy) {
		t.Fatalf("non-codebuddy write roots changed: %v want %v", otherRoots, legacy)
	}
	for i := range legacy {
		if !sameCleanPath(otherRoots[i], legacy[i]) {
			t.Fatalf("non-codebuddy root[%d]=%q want %q", i, otherRoots[i], legacy[i])
		}
	}
}
