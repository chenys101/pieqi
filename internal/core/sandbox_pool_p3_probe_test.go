//go:build p3probe

package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"pieqi/internal/model"
)

// P3 真机探针：认领原子性 7 点故障注入。
// 使用真实 SQLite（tasks + sandbox_pool_leases）与真实 PreparedLeasePool CAS 状态机，
// 仅在既定 7 个阶段注入崩溃/失败，逐点断言 I3（单向所有权、不双认领、不回池）与
// 「不重复建任务/事件、不重复绑定、未完成认领可可靠回收」。
type p3Check struct {
	Stage  string `json:"stage"`
	Pass   bool   `json:"pass"`
	Detail string `json:"detail"`
}

func TestP3Probe_ClaimAtomicity7Points(t *testing.T) {
	stages := []string{
		"store_create_before",
		"store_create_after",
		"handler_switch_after",
		"acp_session_id_persisted_after",
		"notify_session_bound_after",
		"claim_commit_before",
		"prompt_after",
	}
	var results []p3Check
	for _, stage := range stages {
		s := stage
		ok, detail := runP3Case(t, s)
		results = append(results, p3Check{Stage: s, Pass: ok, Detail: detail})
		t.Logf("P3 %s pass=%v %s", s, ok, detail)
	}
	passed := true
	for _, c := range results {
		if !c.Pass {
			passed = false
		}
	}
	b, _ := json.MarshalIndent(map[string]any{
		"probe": "P3", "passed": passed, "checks": results,
	}, "", "  ")
	_ = os.WriteFile(`D:\code\agent\pieqi\pieqi\.tmp\probes\p3-result.json`, b, 0o644)
	if !passed {
		t.Fatalf("P3 probe failed; see .tmp/probes/p3-result.json")
	}
}

func runP3Case(t *testing.T, stage string) (bool, string) {
	t.Helper()
	tr, ts, rt, _, fake, work := newClaimTestEnv(t)
	// 真实 SQLite 池仓库（与生产同表 sandbox_pool_leases）
	pool, err := NewPreparedLeasePool(ts.SandboxPoolRepo(), 10*time.Minute, nil)
	if err != nil {
		return false, "open real pool repo: " + err.Error()
	}
	tr.SetSandboxPool(pool)
	in := PoolClaimInput{ProjectPath: work, Agent: "codebuddy", Model: "m1", Mode: "default"}
	lease := provisionPoolLeaseForTest(t, tr, rt, pool, fake, "p3-"+stage, work, in)

	ClaimProbeStage = func(s string) error {
		if s == stage {
			return errors.New("injected:" + s)
		}
		return nil
	}
	defer func() { ClaimProbeStage = nil }()

	claimed, ok := tr.TryClaimPooledSandboxTask(context.Background(), in)
	if !ok || claimed.LeaseID != lease.LeaseID {
		return false, fmt.Sprintf("TryClaimPooledSandboxTask ok=%v lease=%+v", ok, claimed)
	}
	preLease, _ := pool.Get(lease.LeaseID)

	var task *model.Task
	if stage == "store_create_before" {
		// 模拟 store.Create 失败：创建入口调 AbortPooledClaim
		tr.AbortPooledClaim(context.Background(), claimed.LeaseID, "task_create_failed")
	} else {
		task, err = ts.Create(&model.Task{
			ID: claimed.LeaseID, LogicalTaskID: claimed.LeaseID, Source: model.SourceHTTP,
			ProjectID: "proj-p3", ProjectPath: work, WorktreePath: claimed.WorktreePath,
			Prompt: "111", Agent: "codebuddy", Model: "m1", Mode: "default",
			SandboxMode: model.SandboxModeSandbox,
			Events:      []model.TaskEvent{{Type: model.EventUser, Text: "111", Seq: 1}},
		})
		if err != nil {
			return false, "ts.Create: " + err.Error()
		}
		if stage == "store_create_after" {
			// 模拟 store.Create 后崩溃：不调用 tr.Start；用新进程重载池并做启动对账
			pool2, err2 := NewPreparedLeasePool(ts.SandboxPoolRepo(), 10*time.Minute, nil)
			if err2 != nil {
				return false, "reload pool: " + err2.Error()
			}
			report, err2 := rt.ReconcilePoolLeasesOnStartup(context.Background(), pool2, ActiveSandboxAttempts(ts), tr.poolReclaimDeps())
			if err2 != nil {
				return false, "startup reconcile: " + err2.Error()
			}
			got, exists := pool2.Get(lease.LeaseID)
			// task 处于 pending（未 Start）⇒ ActiveSandboxAttempts 不含它 ⇒ 未完成认领的
			// claiming Lease 应由启动对账可靠回收（不滞留 claiming，也不回 ready 池）。
			recycled := len(report.Recycled) == 1 && report.Recycled[0] == lease.LeaseID
			kept := len(report.Kept) == 1 && report.Kept[0] == lease.LeaseID
			if !recycled && !kept {
				return false, fmt.Sprintf("unfinished claim not recovered: got=%+v report=%+v", got, report)
			}
			if exists && (got.State == PoolLeaseStateReady || got.State == PoolLeaseStateClaiming) {
				return false, fmt.Sprintf("lease stuck/returned to pool after crash: %+v", got)
			}
			fake.mu.Lock()
			prompts := append([]string(nil), fake.runPrompts...)
			claimedIDs := append([]string(nil), fake.claimed...)
			fake.mu.Unlock()
			if len(prompts) != 0 || len(claimedIDs) != 0 {
				return false, fmt.Sprintf("unexpected prompt/slot after crash: prompts=%v slots=%v", prompts, claimedIDs)
			}
			if len(ts.List()) != 1 {
				return false, fmt.Sprintf("duplicate/missing task after crash: count=%d", len(ts.List()))
			}
			action := "kept"
			if recycled {
				action = "recycled"
			}
			return true, fmt.Sprintf("unfinished claim reliably %s (not returned to ready pool), 1 task, no prompt, no slot", action)
		}
		tr.Start(context.Background(), task)
		waitRunACPDone(t, ts, task.ID)
	}

	// 公共不变量核对
	tasks := ts.List()
	wantTasks := 1
	if stage == "store_create_before" {
		wantTasks = 0
	}
	if len(tasks) != wantTasks {
		return false, fmt.Sprintf("task count=%d want %d", len(tasks), wantTasks)
	}
	userEvents := 0
	for _, tt := range tasks {
		for _, e := range tt.Events {
			if e.Type == model.EventUser {
				userEvents++
			}
		}
	}
	if userEvents != wantTasks {
		return false, fmt.Sprintf("user event count=%d want %d", userEvents, wantTasks)
	}
	fake.mu.Lock()
	prompts := append([]string(nil), fake.runPrompts...)
	claimedIDs := append([]string(nil), fake.claimed...)
	fake.mu.Unlock()
	if len(claimedIDs) > 1 {
		return false, fmt.Sprintf("double claim: %v", claimedIDs)
	}
	wantPrompts := 0
	if stage == "prompt_after" {
		wantPrompts = 1
	}
	if len(prompts) != wantPrompts {
		return false, fmt.Sprintf("prompts=%v want %d", prompts, wantPrompts)
	}

	got, exists := pool.Get(lease.LeaseID)
	if stage == "prompt_after" {
		// 已认领不回池：active + Owner=Task
		if exists && (got.State != PoolLeaseStateActive || got.OwnerKind != PoolOwnerTask || got.TaskID != lease.LeaseID) {
			return false, fmt.Sprintf("claimed lease not active/owned by task: %+v", got)
		}
		if got.State == PoolLeaseStateReady || got.State == PoolLeaseStateClaiming {
			return false, fmt.Sprintf("claimed lease returned to pool: %+v", got)
		}
		return true, fmt.Sprintf("lease=%s owner=%s generation=%d->%d, 1 prompt, no double claim",
			got.State, got.OwnerKind, preLease.Generation, got.Generation)
	}
	// 未完成认领必须可靠回收：不滞留 ready/claiming，不双认领，不发 prompt
	if exists && (got.State == PoolLeaseStateReady || got.State == PoolLeaseStateClaiming) {
		return false, fmt.Sprintf("unfinished claim leaked in %s: %+v", got.State, got)
	}
	if stage != "store_create_before" {
		final, _ := ts.Get(task.ID)
		if final == nil || final.Status != model.TaskFailed {
			return false, fmt.Sprintf("task status=%v want failed", final)
		}
		_ = rt.CleanupTask(final)
	}
	rt.repoSessionMu.Lock()
	held := len(rt.repoSessionHeld)
	rt.repoSessionMu.Unlock()
	if held != 0 {
		return false, fmt.Sprintf("repo session lock leaked: %d", held)
	}
	return true, fmt.Sprintf("lease=%v recycled/deleted, 0 prompt, 0 double claim, no lock leak", got.State)
}
