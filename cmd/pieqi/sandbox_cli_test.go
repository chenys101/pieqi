package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pieqi/internal/sandbox"
)

func TestSandboxPathsCLI_DiscoverPlanApplyCheckExplain(t *testing.T) {
	base := t.TempDir()
	existing := filepath.Join(base, "cache")
	if err := os.MkdirAll(existing, 0o755); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(base, "missing")
	cfgPath := filepath.Join(base, "config.yaml")
	cfg := "server:\n  port: 3000\nsandbox:\n  paths:\n    demo:\n      from: override\n      mode: rw\n    missing:\n      from: override\n      mode: r\n  overrides:\n    demo: " + filepath.ToSlash(existing) + "\n    missing: " + filepath.ToSlash(missing) + "\n"
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PIEQI_CONFIG", cfgPath)
	dataRoot := filepath.Join(base, "data")

	run := func(args ...string) (int, string, string) {
		var out, errOut bytes.Buffer
		code := runSandboxWith(append([]string{"paths"}, args...), &out, &errOut)
		return code, out.String(), errOut.String()
	}

	code, out, errOut := run("discover", "--json", "--write", "--data-root", dataRoot)
	if code != 0 {
		t.Fatalf("discover code=%d err=%s", code, errOut)
	}
	var snap sandbox.PathsSnapshot
	if err := json.Unmarshal([]byte(out), &snap); err != nil {
		t.Fatalf("discover json: %v out=%s", err, out)
	}
	if len(snap.Entries) != 2 {
		t.Fatalf("entries=%+v", snap.Entries)
	}
	byKey := map[string]sandbox.PathEntry{}
	for _, e := range snap.Entries {
		byKey[e.Key] = e
	}
	if byKey["demo"].Status != sandbox.PathStatusOK || !byKey["demo"].Exists || byKey["demo"].Source != "override" {
		t.Fatalf("demo entry=%+v", byKey["demo"])
	}
	if byKey["missing"].Status != sandbox.PathStatusSkipped || byKey["missing"].Exists {
		t.Fatalf("missing entry=%+v", byKey["missing"])
	}
	snapFile := sandbox.SnapshotPath(dataRoot)
	if _, err := os.Stat(snapFile); err != nil {
		t.Fatalf("snapshot not written: %v", err)
	}

	code, out, errOut = run("plan", "--json", "--data-root", dataRoot)
	if code != 0 {
		t.Fatalf("plan code=%d err=%s", code, errOut)
	}
	var plan sandbox.GrantPlan
	if err := json.Unmarshal([]byte(out), &plan); err != nil {
		t.Fatalf("plan json: %v out=%s", err, out)
	}
	if plan.ACLApplied || plan.Backend != "plan-only" {
		t.Fatalf("plan=%+v", plan)
	}

	code, out, errOut = run("apply", "--json", "--data-root", dataRoot)
	if code != 0 {
		t.Fatalf("apply code=%d err=%s", code, errOut)
	}
	var applied sandbox.GrantPlan
	if err := json.Unmarshal([]byte(out), &applied); err != nil || applied.ACLApplied {
		t.Fatalf("apply json=%s err=%v", out, err)
	}
	if _, err := os.Stat(sandbox.PlanPath(dataRoot)); err != nil {
		t.Fatalf("plan file not written: %v", err)
	}

	code, out, errOut = run("check", "--json", "--data-root", dataRoot)
	if code != 0 {
		t.Fatalf("check code=%d err=%s", code, errOut)
	}
	var chk sandbox.PathCheckResult
	if err := json.Unmarshal([]byte(out), &chk); err != nil {
		t.Fatalf("check json: %v out=%s", err, out)
	}
	if !chk.OK || len(chk.Skipped) != 1 || chk.Skipped[0] != "missing" {
		t.Fatalf("check=%+v", chk)
	}

	code, out, errOut = run("explain", "--json", "--data-root", dataRoot, "demo")
	if code != 0 {
		t.Fatalf("explain code=%d err=%s", code, errOut)
	}
	var exp sandbox.PathExplanation
	if err := json.Unmarshal([]byte(out), &exp); err != nil {
		t.Fatalf("explain json: %v out=%s", err, out)
	}
	if exp.Key != "demo" || !strings.Contains(exp.Explanation, "source=override") {
		t.Fatalf("explain=%+v", exp)
	}

	// 表格输出路径也可用（默认非 --json）。
	code, out, errOut = run("discover", "--data-root", dataRoot)
	if code != 0 || !strings.Contains(out, "demo") || !strings.Contains(out, "missing") {
		t.Fatalf("table discover code=%d out=%s err=%s", code, out, errOut)
	}
}
