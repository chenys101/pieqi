package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pieqi/internal/agent"
	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

func testHasACLEntry(backend *sandbox.FakeACLBackend, principal, path, access string) bool {
	for _, e := range backend.Entries() {
		if e.Principal == principal && e.Access == access &&
			strings.EqualFold(filepath.Clean(e.Path), filepath.Clean(path)) {
			return true
		}
	}
	return false
}

func TestSandboxRuntime_CodeBuddyHostLeasePlanSharedAndCleanup(t *testing.T) {
	store, dataRoot := newWiringTestStore(t)
	hostBase := t.TempDir()
	hostProfile := filepath.Join(hostBase, "profile")
	hostLocal := filepath.Join(hostBase, "local")
	work := filepath.Join(hostBase, "work")
	hostCB := filepath.Join(hostProfile, ".codebuddy")
	for _, d := range []string{work, filepath.Join(hostCB, "projects"), filepath.Join(hostCB, "memory")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	models := filepath.Join(hostCB, "models.json")
	settings := filepath.Join(hostCB, "settings.json")
	other := filepath.Join(hostCB, "other.txt")
	authDir := filepath.Join(hostLocal, "CodeBuddyExtension", "Data", "Public", "auth")
	if err := os.MkdirAll(authDir, 0o755); err != nil {
		t.Fatal(err)
	}
	authFile := filepath.Join(authDir, "Tencent-Cloud.coding-copilot.info")
	for _, f := range []string{models, settings, other, authFile} {
		if err := os.WriteFile(f, []byte("host-secret-placeholder"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	hostEnv := []string{
		"USERPROFILE=" + hostProfile,
		"HOME=" + hostProfile,
		"LOCALAPPDATA=" + hostLocal,
		"PATH=C:\\Windows\\System32",
	}
	paths, err := sandbox.ResolveHostCodeBuddyPaths(hostEnv)
	if err != nil {
		t.Fatal(err)
	}
	projectDir, err := sandbox.HostCodeBuddyProjectDir(paths, work)
	if err != nil {
		t.Fatal(err)
	}

	backend := sandbox.NewFakeACLBackend()
	opts := autoLeaseWiringOpts(store, dataRoot, backend, func(*model.Task) ([]sandbox.DenySpec, error) {
		return nil, nil
	})
	opts.HostEnv = hostEnv
	opts.LeaseWriteRoots = func(task *model.Task) ([]string, error) {
		state, err := sandbox.TaskStateWriteRootsForTask(dataRoot, hostEnv, task)
		if err != nil {
			return nil, err
		}
		roots := []string{task.WorktreePath}
		roots = append(roots, state...)
		return roots, nil
	}
	rt, err := AssembleSandboxRuntime(context.Background(), opts)
	if err != nil || rt == nil {
		t.Fatalf("AssembleSandboxRuntime rt=%v err=%v", rt, err)
	}
	defer rt.Close()

	task, err := store.Create(&model.Task{
		ProjectID: "p-cb-host", ProjectPath: work, WorktreePath: work,
		Prompt: "codebuddy host state", Agent: agent.AgentCodebuddy,
		SandboxMode: model.SandboxModeSandbox,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.EnsureTaskReady(context.Background(), task); err != nil {
		t.Fatalf("EnsureTaskReady: %v", err)
	}
	plan, err := rt.PlanForTask(task)
	if err != nil {
		t.Fatalf("PlanForTask: %v", err)
	}
	writeSlug, writeTmp, readPrivate, readModels, readSettings, readAuth := 0, 0, 0, 0, 0, 0
	sharedSlug, sharedModels, sharedAuth := false, false, false
	for _, g := range plan.Grants {
		p := g.Resource.Value
		switch g.Operation {
		case sandbox.OperationWrite:
			if strings.EqualFold(filepath.Clean(p), filepath.Clean(projectDir)) {
				writeSlug++
				sharedSlug = g.Shared
			}
			if strings.HasSuffix(filepath.ToSlash(filepath.Clean(p)), "/tmp") {
				writeTmp++
			}
		case sandbox.OperationRead:
			switch {
			case strings.EqualFold(filepath.Clean(p), filepath.Clean(sandbox.TaskPrivateRoot(dataRoot, task.ID, 1))):
				readPrivate++
			case strings.EqualFold(filepath.Clean(p), filepath.Clean(models)):
				readModels++
				sharedModels = g.Shared
			case strings.EqualFold(filepath.Clean(p), filepath.Clean(settings)):
				readSettings++
			case strings.EqualFold(filepath.Clean(p), filepath.Clean(authFile)):
				readAuth++
				sharedAuth = g.Shared
			}
		}
	}
	if writeSlug != 1 || writeTmp != 1 || readPrivate != 1 || readModels != 1 || readSettings != 1 || readAuth != 1 {
		t.Fatalf("grants wrong: slug=%d tmp=%d privateRead=%d models=%d settings=%d auth=%d plan=%+v",
			writeSlug, writeTmp, readPrivate, readModels, readSettings, readAuth, plan.Grants)
	}
	if !sharedSlug || !sharedModels || !sharedAuth {
		t.Fatalf("host shared flags wrong: slug=%v models=%v auth=%v", sharedSlug, sharedModels, sharedAuth)
	}
	// 不得授写宿主父目录/整个 .codebuddy。
	for _, g := range plan.Grants {
		if g.Operation != sandbox.OperationRead {
			continue
		}
		if strings.EqualFold(filepath.Clean(g.Resource.Value), filepath.Clean(paths.ConfigDir)) {
			t.Fatalf("read grant escaped to whole config dir: %+v", g)
		}
	}
	principal := sandbox.AttemptPrincipal(task.ID, 1)
	if !testHasACLEntry(backend, principal, projectDir, sandbox.ACLAccessWrite) {
		t.Fatalf("missing host slug write ACL: %+v", backend.Entries())
	}
	for _, p := range []string{models, settings, authFile} {
		if !testHasACLEntry(backend, principal, p, sandbox.ACLAccessRead) {
			t.Fatalf("missing read ACL for %s: %+v", p, backend.Entries())
		}
	}
	// 宿主目录 deny：~/.codebuddy（读+写）、projects（读+写）、memory（读+写）、auth（写）。
	for _, tc := range []struct {
		path   string
		access string
	}{
		{paths.ConfigDir, sandbox.ACLAccessDenyRead},
		{paths.ConfigDir, sandbox.ACLAccessDenyWrite},
		{filepath.Join(paths.ConfigDir, "projects"), sandbox.ACLAccessDenyRead},
		{filepath.Join(paths.ConfigDir, "projects"), sandbox.ACLAccessDenyWrite},
		{filepath.Join(paths.ConfigDir, "memory"), sandbox.ACLAccessDenyRead},
		{filepath.Join(paths.ConfigDir, "memory"), sandbox.ACLAccessDenyWrite},
		{authFile, sandbox.ACLAccessDenyWrite},
	} {
		if !testHasACLEntry(backend, sandbox.SecretDenyPrincipal, tc.path, tc.access) {
			t.Fatalf("missing deny ACE %s on %s: %+v", tc.access, tc.path, backend.Entries())
		}
	}
	// 终态清理：撤销宿主读写 ACE 与 deny，不影响宿主文件/目录本身。
	if err := rt.CleanupTask(task); err != nil {
		t.Fatalf("CleanupTask: %v", err)
	}
	if testHasACLEntry(backend, principal, projectDir, sandbox.ACLAccessWrite) ||
		testHasACLEntry(backend, principal, models, sandbox.ACLAccessRead) ||
		testHasACLEntry(backend, principal, authFile, sandbox.ACLAccessRead) {
		t.Fatalf("host allow ACE leaked after cleanup: %+v", backend.Entries())
	}
	if testHasACLEntry(backend, sandbox.SecretDenyPrincipal, paths.ConfigDir, sandbox.ACLAccessDenyRead) ||
		testHasACLEntry(backend, sandbox.SecretDenyPrincipal, filepath.Join(paths.ConfigDir, "memory"), sandbox.ACLAccessDenyWrite) {
		t.Fatalf("host deny ACE leaked after cleanup: %+v", backend.Entries())
	}
	for _, f := range []string{models, settings, authFile} {
		if _, serr := os.Stat(f); serr != nil {
			t.Fatalf("host file removed by sandbox cleanup: %s (%v)", f, serr)
		}
	}
	if st, serr := os.Stat(projectDir); serr != nil || !st.IsDir() {
		t.Fatalf("host project state dir removed by cleanup: %v", serr)
	}
}
