package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type fakePathProber struct {
	goEnv     map[string]string
	npmConfig map[string]string
	which     map[string]string
	calls     int
}

func (f *fakePathProber) GoEnv(_ context.Context, key string) (string, error) {
	f.calls++
	if v, ok := f.goEnv[key]; ok {
		return v, nil
	}
	return "", errors.New("not found")
}
func (f *fakePathProber) NpmConfig(_ context.Context, key string) (string, error) {
	f.calls++
	if v, ok := f.npmConfig[key]; ok {
		return v, nil
	}
	return "", errors.New("not found")
}
func (f *fakePathProber) Which(_ context.Context, name string) (string, error) {
	f.calls++
	if v, ok := f.which[name]; ok {
		return v, nil
	}
	return "", errors.New("not found")
}

func makeTestDirLink(t *testing.T, link, target string) bool {
	t.Helper()
	if err := os.Symlink(target, link); err == nil {
		t.Cleanup(func() { _ = os.Remove(link) })
		return true
	}
	if runtime.GOOS == "windows" {
		out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput()
		if err == nil {
			t.Cleanup(func() { _ = os.Remove(link) })
			return true
		}
		t.Logf("junction creation failed (skipping): %v %s", err, out)
	}
	return false
}

func TestDiscoverPaths_GivenRealMissingSkipped(t *testing.T) {
	base := t.TempDir()
	existing := filepath.Join(base, "existing-cache")
	if err := os.MkdirAll(existing, 0o755); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(base, "does-not-exist")
	prober := &fakePathProber{
		goEnv:     map[string]string{"GOCACHE": existing},
		npmConfig: map[string]string{"cache": existing},
		which:     map[string]string{"git": existing},
	}
	specs := []PathSpec{
		{Key: "go_cache", From: "go_env", KeyName: "GOCACHE", Mode: "rw"},
		{Key: "npm_cache", From: "npm_config", KeyName: "cache", Mode: "rw"},
		{Key: "git", From: "which", Name: "git", Mode: "r"},
		{Key: "missing_probe", From: "go_env", KeyName: "NOPE", Mode: "r"},
		{Key: "missing_override", From: "override", Mode: "rw"},
	}
	snap := DiscoverPaths(context.Background(), specs, map[string]string{"missing_override": missing}, prober)
	if snap.Version != PathsSnapshotVersion || snap.GeneratedAt == "" {
		t.Fatalf("snapshot meta wrong: %+v", snap)
	}
	if len(snap.Entries) != len(specs) {
		t.Fatalf("entries=%d want %d: %+v", len(snap.Entries), len(specs), snap.Entries)
	}
	byKey := map[string]PathEntry{}
	for _, e := range snap.Entries {
		byKey[e.Key] = e
	}
	gc := byKey["go_cache"]
	if gc.Given != existing || !gc.Exists || gc.Status != PathStatusOK || gc.Mode != "rw" || !strings.HasPrefix(gc.Source, "go_env:") || gc.Real == "" {
		t.Fatalf("go_cache entry=%+v", gc)
	}
	if byKey["npm_cache"].Source != "npm_config:cache" || byKey["git"].Source != "which:git" {
		t.Fatalf("source fields wrong: %+v %+v", byKey["npm_cache"], byKey["git"])
	}
	for _, k := range []string{"missing_probe", "missing_override"} {
		e := byKey[k]
		if e.Status != PathStatusSkipped || e.Exists {
			t.Fatalf("%s must be skipped: %+v", k, e)
		}
	}
}

func TestDiscoverPaths_JunctionRecordsLinkAndTargetOnce(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "real-target")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link-path")
	if !makeTestDirLink(t, link, target) {
		t.Skip("symlink/junction unavailable on this machine")
	}
	snap := DiscoverPaths(context.Background(), []PathSpec{{Key: "cache", From: "override", Mode: "rw"}},
		map[string]string{"cache": link}, &fakePathProber{})
	if len(snap.Entries) != 2 {
		t.Fatalf("want link+target entries (2), got %d: %+v", len(snap.Entries), snap.Entries)
	}
	linkEntry, targetEntry := snap.Entries[0], snap.Entries[1]
	if linkEntry.Key != "cache" || !sameCleanPath(linkEntry.Given, link) {
		t.Fatalf("link entry given wrong: %+v", linkEntry)
	}
	if !linkEntry.IsJunction && !linkEntry.IsSymlink {
		t.Fatalf("link entry must flag junction/symlink: %+v", linkEntry)
	}
	if !sameCleanPath(linkEntry.Real, target) {
		t.Fatalf("link entry real=%q want target %q", linkEntry.Real, target)
	}
	if !linkEntry.Exists || linkEntry.Status != PathStatusOK || linkEntry.Mode != "rw" {
		t.Fatalf("link entry fields wrong: %+v", linkEntry)
	}
	if targetEntry.Key != "cache#target" || !sameCleanPath(targetEntry.Given, target) ||
		!sameCleanPath(targetEntry.Real, target) || targetEntry.IsJunction || targetEntry.IsSymlink ||
		!targetEntry.Exists || targetEntry.Status != PathStatusOK {
		t.Fatalf("target entry wrong: %+v", targetEntry)
	}
	seen := map[string]bool{}
	for _, e := range snap.Entries {
		k := strings.ToLower(filepath.Clean(e.Given))
		if seen[k] {
			t.Fatalf("duplicate given path recorded: %s", e.Given)
		}
		seen[k] = true
	}
}

func TestCheckSnapshot_ReadsSnapshotOnlyAndMarksMissingSkipped(t *testing.T) {
	base := t.TempDir()
	existsFile := filepath.Join(base, "present")
	if err := os.WriteFile(existsFile, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(base, "gone")
	snap := PathsSnapshot{
		Version: PathsSnapshotVersion,
		Entries: []PathEntry{
			{Key: "present", Given: existsFile, Real: existsFile, Mode: "rw", Exists: true, Source: "override", Status: PathStatusOK},
			{Key: "gone", Given: gone, Real: gone, Mode: "r", Exists: true, Source: "override", Status: PathStatusOK},
			{Key: "skipped_probe", Mode: "r", Exists: false, Source: "go_env:NOPE", Status: PathStatusSkipped, Reason: "not detected"},
		},
	}
	snapPath := filepath.Join(base, PathsSnapshotFilename)
	if err := SaveSnapshot(snapPath, snap); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(snapPath)
	if err != nil {
		t.Fatal(err)
	}
	res, err := CheckSnapshot(snapPath)
	if err != nil {
		t.Fatalf("check must not fail on missing paths: %v", err)
	}
	if !res.OK {
		t.Fatalf("check OK must stay true: %+v", res)
	}
	if len(res.Skipped) != 2 {
		t.Fatalf("skipped=%v want 2 (gone + skipped_probe)", res.Skipped)
	}
	byKey := map[string]PathCheckEntry{}
	for _, e := range res.Entries {
		byKey[e.Key] = e
	}
	if byKey["present"].Status != PathStatusOK || !byKey["present"].Exists {
		t.Fatalf("present entry=%+v", byKey["present"])
	}
	if byKey["gone"].Status != PathStatusSkipped || byKey["gone"].Exists {
		t.Fatalf("gone entry=%+v", byKey["gone"])
	}
	after, err := os.ReadFile(snapPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("check must not modify snapshot")
	}
	t.Setenv("PATH", "")
	t.Setenv("PIEQI_CONFIG", filepath.Join(base, "missing-config.yaml"))
	res2, err := CheckSnapshot(snapPath)
	if err != nil || len(res2.Entries) != len(res.Entries) {
		t.Fatalf("check depended on environment/discover: res=%+v err=%v", res2, err)
	}
}

func TestPlan_PlanOnlyDualPathsAndApplyWritesJSON(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "target")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if !makeTestDirLink(t, link, target) {
		t.Skip("symlink/junction unavailable on this machine")
	}
	snap := DiscoverPaths(context.Background(), []PathSpec{{Key: "p", From: "override", Mode: "rw"}},
		map[string]string{"p": link}, &fakePathProber{})
	snapPath := filepath.Join(base, PathsSnapshotFilename)
	if err := SaveSnapshot(snapPath, snap); err != nil {
		t.Fatal(err)
	}
	plan := BuildPlan(snapPath, snap)
	if plan.ACLApplied || plan.Backend != "plan-only" || plan.Note == "" {
		t.Fatalf("plan must be plan-only: %+v", plan)
	}
	foundLink, foundTarget := false, false
	for _, it := range plan.Items {
		if sameCleanPath(it.Path, link) {
			foundLink = true
		}
		if sameCleanPath(it.Path, target) {
			foundTarget = true
		}
	}
	if !foundLink || !foundTarget {
		t.Fatalf("plan must contain dual grant paths (link + target): %+v", plan.Items)
	}
	planPath := filepath.Join(base, PathsPlanFilename)
	applied, err := ApplyPlan(snapPath, planPath, snap)
	if err != nil {
		t.Fatal(err)
	}
	if applied.ACLApplied {
		t.Fatal("apply must not apply ACL in M2-1")
	}
	raw, err := os.ReadFile(planPath)
	if err != nil {
		t.Fatal(err)
	}
	var decoded GrantPlan
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("plan json invalid: %v", err)
	}
	if decoded.ACLApplied || len(decoded.Items) != len(plan.Items) {
		t.Fatalf("decoded plan=%+v", decoded)
	}
}

func TestExplainPath(t *testing.T) {
	snap := PathsSnapshot{Entries: []PathEntry{
		{Key: "go_cache", Given: "C:/cache", Real: "D:/real-cache", IsJunction: true, Mode: "rw", Exists: true, Source: "go_env:GOCACHE", Status: PathStatusOK},
	}}
	exp, err := ExplainPath(snap, "go_cache")
	if err != nil {
		t.Fatal(err)
	}
	if exp.Entry.Source != "go_env:GOCACHE" || !strings.Contains(exp.Explanation, "junction") {
		t.Fatalf("explanation=%+v", exp)
	}
	if _, err := ExplainPath(snap, "nope"); err == nil {
		t.Fatal("unknown key must error")
	}
}
