package core

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"pieqi/internal/agent"
	"pieqi/internal/model"
	"pieqi/internal/sandbox"
)

func fixEnvHealthyBase() FixEnvProbeResult {
	return FixEnvProbeResult{
		WorkspaceLabel:     "host",
		GoModCacheExists:   true,
		GoModCacheReadable: true,
		GoModCacheWritable: true,
		SrtWinAvailable:    true,
		TokenProbeOK:       true,
		IntegrityRID:       fixEnvIntegrityMedium,
		IntegrityName:      "medium",
	}
}

func TestFixEnvProbe_Classify(t *testing.T) {
	cases := []struct {
		name        string
		mutate      func(*FixEnvProbeResult)
		wantStatus  string
		wantBlocker string
		wantSkip    bool
	}{
		{"healthy", func(r *FixEnvProbeResult) {}, FixEnvStatusHealthy, "", false},
		{"missing cache", func(r *FixEnvProbeResult) {
			r.GoModCacheExists = false
			r.GoModCacheReadable = false
			r.GoModCacheWritable = false
		}, FixEnvStatusMissingModCache, FixEnvStatusMissingModCache, true},
		{"permission denied", func(r *FixEnvProbeResult) {
			r.GoModCacheReadable = false
		}, FixEnvStatusPermissionDenied, FixEnvStatusPermissionDenied, true},
		{"permission denied write", func(r *FixEnvProbeResult) {
			r.GoModCacheWritable = false
		}, FixEnvStatusPermissionDenied, FixEnvStatusPermissionDenied, true},
		{"integrity low label", func(r *FixEnvProbeResult) {
			r.IntegrityRID = fixEnvIntegrityLow
		}, FixEnvStatusIntegrityLabel, FixEnvStatusIntegrityLabel, true},
		{"integrity restricted token", func(r *FixEnvProbeResult) {
			r.Restricted = true
		}, FixEnvStatusIntegrityLabel, FixEnvStatusIntegrityLabel, true},
		{"srtwin unavailable in sandbox", func(r *FixEnvProbeResult) {
			r.WorkspaceLabel = "sandbox"
			r.SrtWinAvailable = false
		}, FixEnvStatusSrtWinUnavailable, FixEnvStatusSrtWinUnavailable, true},
		{"srtwin unavailable on host not blocker", func(r *FixEnvProbeResult) {
			r.SrtWinAvailable = false
		}, FixEnvStatusHealthy, "", false},
		{"token probe failure fail-open healthy", func(r *FixEnvProbeResult) {
			r.TokenProbeOK = false
			r.TokenError = "token unavailable"
		}, FixEnvStatusHealthy, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := fixEnvHealthyBase()
			tc.mutate(&r)
			got := classifyFixEnvProbe(r)
			if got.Status != tc.wantStatus || got.Blocker != tc.wantBlocker || got.SkipFullACRerun != tc.wantSkip {
				t.Fatalf("status=%q blocker=%q skip=%v, want %q/%q/%v",
					got.Status, got.Blocker, got.SkipFullACRerun, tc.wantStatus, tc.wantBlocker, tc.wantSkip)
			}
		})
	}
}

func TestFixEnvProbe_FailOpenOnMissingPaths(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "no-such-gomodcache")
	hostEnv := []string{"GOMODCACHE=" + missing}
	r := probeFixEnvWith(
		&model.Task{},
		hostEnv,
		func(string) (string, error) { return "", errors.New("srt-win not found") },
		func() (sandbox.TokenFacts, error) { return sandbox.TokenFacts{}, errors.New("token unavailable") },
	)
	if r.Status != FixEnvStatusMissingModCache || r.Blocker != FixEnvStatusMissingModCache || !r.SkipFullACRerun {
		t.Fatalf("missing path classified wrong: %+v", r)
	}
	if len(r.ProbeErrors) == 0 || r.TokenError == "" {
		t.Fatalf("probe errors must be recorded fail-open: %+v", r)
	}
	// nil task 也不得 panic。
	r2 := probeFixEnvWith(nil, hostEnv,
		func(string) (string, error) { return "", errors.New("missing") },
		func() (sandbox.TokenFacts, error) { return sandbox.TokenFacts{}, nil })
	if r2.WorkspaceLabel != "unknown" || r2.Status == "" {
		t.Fatalf("nil task probe result=%+v", r2)
	}
}

func TestFixTicket_BlockerAllowsLogicFixAndSkipsFullACRerun(t *testing.T) {
	tr, store, _, fake := newACPTestRunner(t, fakeScript{deltaText: "fixed"}, false)
	tr.fixEnvProbe = func(*model.Task) FixEnvProbeResult {
		r := fixEnvHealthyBase()
		r.GoModCacheExists = false
		r.GoModCacheReadable = false
		r.GoModCacheWritable = false
		r.TokenProbeOK = true
		return r
	}
	wt := t.TempDir()
	task, err := store.Create(&model.Task{
		ProjectID: "proj-fix-block", ProjectPath: wt, WorktreePath: wt,
		Prompt: "fix bug", Role: model.RoleFix, Agent: agent.AgentClaude,
		CoversAC: []string{"AC-1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	tr.Start(context.Background(), task)
	waitRunACPDone(t, store, task.ID)
	got := getTask(t, store, task.ID)
	if got.Status != model.TaskCompleted {
		t.Fatalf("env blocker must not prevent logical fix; status=%s error=%q", got.Status, got.Error)
	}
	if fake.runCount() == 0 {
		t.Fatal("agent must still run to fix logic defects")
	}
	prompt := fake.lastPrompt()
	if !strings.Contains(prompt, "定向测试") || !strings.Contains(prompt, "跳过环境相关 AC 的全量复跑") {
		t.Fatalf("fix prompt must keep targeted tests and skip full AC rerun: %q", prompt)
	}
	found := false
	for _, ev := range got.Events {
		if ev.Type != model.EventStatus || !strings.Contains(ev.Text, "环境探针") {
			continue
		}
		var payload struct {
			Status          string `json:"status"`
			Blocker         string `json:"blocker"`
			SkipFullACRerun bool   `json:"skip_full_ac_rerun"`
		}
		if err := json.Unmarshal(ev.Input, &payload); err != nil {
			t.Fatalf("probe event input invalid JSON: %v (%s)", err, string(ev.Input))
		}
		if payload.Status != FixEnvStatusMissingModCache || payload.Blocker != FixEnvStatusMissingModCache || !payload.SkipFullACRerun {
			t.Fatalf("probe event payload=%+v, want missing_modcache skip=true", payload)
		}
		found = true
		break
	}
	if !found {
		t.Fatalf("missing env probe event: %+v", got.Events)
	}
}

func TestFixTicket_EnvProbeFailOpenStillCompletes(t *testing.T) {
	tr, store, _, fake := newACPTestRunner(t, fakeScript{deltaText: "fixed"}, false)
	tr.fixEnvProbe = func(*model.Task) FixEnvProbeResult {
		missing := filepath.Join(t.TempDir(), "absent-gomodcache")
		return probeFixEnvWith(
			&model.Task{},
			[]string{"GOMODCACHE=" + missing},
			func(string) (string, error) { return "", errors.New("srt-win not found") },
			func() (sandbox.TokenFacts, error) { return sandbox.TokenFacts{}, errors.New("token error") },
		)
	}
	wt := t.TempDir()
	task, err := store.Create(&model.Task{
		ProjectID: "proj-fix-failopen", ProjectPath: wt, WorktreePath: wt,
		Prompt: "fix bug", Role: model.RoleFix, Agent: agent.AgentClaude,
	})
	if err != nil {
		t.Fatal(err)
	}
	tr.Start(context.Background(), task)
	waitRunACPDone(t, store, task.ID)
	got := getTask(t, store, task.ID)
	if got.Status != model.TaskCompleted {
		t.Fatalf("fail-open probe must not block task; status=%s error=%q", got.Status, got.Error)
	}
	if fake.runCount() == 0 {
		t.Fatal("agent did not run after fail-open probe")
	}
	found := false
	for _, ev := range got.Events {
		if strings.Contains(ev.Text, "环境探针") && len(ev.Input) > 0 {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("fail-open probe result must still be recorded as event: %+v", got.Events)
	}
}
