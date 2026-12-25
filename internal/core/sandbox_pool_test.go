package core

import (
	"errors"
	"fmt"
	"sort"
	"sync"
	"testing"
	"time"

	"pieqi/internal/store"
)

// fakePoolRepo 内存版 store.SandboxPoolRepo（含 CAS 语义）。
type fakePoolRepo struct {
	mu   sync.Mutex
	rows map[string]store.SandboxPoolLeaseRow
}

func newFakePoolRepo() *fakePoolRepo {
	return &fakePoolRepo{rows: map[string]store.SandboxPoolLeaseRow{}}
}

func (r *fakePoolRepo) ListSandboxPoolLeases() ([]store.SandboxPoolLeaseRow, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]store.SandboxPoolLeaseRow, 0, len(r.rows))
	for _, row := range r.rows {
		out = append(out, row)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt < out[j].CreatedAt
		}
		return out[i].LeaseID < out[j].LeaseID
	})
	return out, nil
}

func (r *fakePoolRepo) InsertSandboxPoolLease(row store.SandboxPoolLeaseRow) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.rows[row.LeaseID]; exists {
		return fmt.Errorf("duplicate lease %s", row.LeaseID)
	}
	r.rows[row.LeaseID] = row
	return nil
}

func (r *fakePoolRepo) UpdateSandboxPoolLeaseCAS(row store.SandboxPoolLeaseRow, fromState string, fromGeneration uint64) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cur, ok := r.rows[row.LeaseID]
	if !ok || cur.State != fromState || cur.Generation != fromGeneration {
		return false, nil
	}
	r.rows[row.LeaseID] = row
	return true, nil
}

func (r *fakePoolRepo) DeleteSandboxPoolLease(leaseID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.rows, leaseID)
	return nil
}

func testPoolKey(project, agent string) SandboxPoolKey {
	return SandboxPoolKey{
		ProjectPath: project, Layout: "worktree", Agent: agent,
		Model: "deepseek-v4.1-flash", Mode: "default", BaseCommit: "abc123",
		PolicyFingerprint: "policy-v5", SettingsRevision: "rev-7",
	}
}

func TestPreparedLeasePool_LifecycleAndFencing(t *testing.T) {
	repo := newFakePoolRepo()
	now := time.Date(2026, 12, 25, 8, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	pool, err := NewPreparedLeasePool(repo, 10*time.Minute, clock)
	if err != nil {
		t.Fatal(err)
	}
	key := testPoolKey(`D:\repo`, "codebuddy")
	l, err := pool.Provisioning("lease-1", key, `D:\repo`, `D:\repo\.worktrees\l1`, `C:\data\private\l1`, 1)
	if err != nil {
		t.Fatal(err)
	}
	if l.State != PoolLeaseStateBuilding || l.Generation != 1 || l.OwnerKind != PoolOwnerPool || l.Attempt != 1 {
		t.Fatalf("provisioning lease = %+v", l)
	}
	if _, err := pool.Provisioning("lease-1", key, "", "", "", 1); !errors.Is(err, ErrSandboxPoolInvalid) {
		t.Fatalf("duplicate lease err = %v, want ErrSandboxPoolInvalid", err)
	}
	if _, err := pool.Provisioning("lease-bad", SandboxPoolKey{Agent: "codebuddy"}, "", "", "", 1); !errors.Is(err, ErrSandboxPoolInvalid) {
		t.Fatalf("empty project key err = %v, want ErrSandboxPoolInvalid", err)
	}

	// building 状态不可认领。
	if _, ok, err := pool.Claim(key); err != nil || ok {
		t.Fatalf("claim building: ok=%v err=%v", ok, err)
	}
	if _, err := pool.MarkClaimed("lease-1", l.Generation); !errors.Is(err, ErrSandboxPoolState) {
		t.Fatalf("MarkClaimed in building err = %v, want ErrSandboxPoolState", err)
	}

	ready, err := pool.MarkReady("lease-1")
	if err != nil {
		t.Fatal(err)
	}
	if ready.State != PoolLeaseStateReady || ready.Generation != 2 || !ready.ExpiresAt.Equal(now.Add(10*time.Minute)) {
		t.Fatalf("ready = %+v", ready)
	}
	// 键不一致不匹配。
	otherKey := key
	otherKey.BaseCommit = "other"
	if _, ok, err := pool.Claim(otherKey); err != nil || ok {
		t.Fatalf("claim other key: ok=%v err=%v", ok, err)
	}

	claiming, ok, err := pool.Claim(key)
	if err != nil || !ok {
		t.Fatalf("claim: ok=%v err=%v", ok, err)
	}
	if claiming.LeaseID != "lease-1" || claiming.State != PoolLeaseStateClaiming || claiming.Generation != 3 {
		t.Fatalf("claiming = %+v", claiming)
	}
	if claiming.OwnerKind != PoolOwnerPool {
		t.Fatalf("owner must stay pool until commit, got %+v", claiming)
	}

	// 旧 generation 的 commit 必须失败（fencing）。
	if _, err := pool.MarkClaimed("lease-1", ready.Generation); !errors.Is(err, ErrSandboxPoolCAS) {
		t.Fatalf("stale generation commit err = %v, want ErrSandboxPoolCAS", err)
	}
	claimed, err := pool.MarkClaimed("lease-1", claiming.Generation)
	if err != nil {
		t.Fatal(err)
	}
	if claimed.State != PoolLeaseStateClaimed || claimed.OwnerKind != PoolOwnerTask ||
		claimed.TaskID != "lease-1" || claimed.OwnerID != "lease-1" || claimed.Generation != 4 {
		t.Fatalf("claimed = %+v", claimed)
	}
	if !claimed.ExpiresAt.IsZero() {
		t.Fatalf("claimed lease must clear pool ttl, got expires=%v", claimed.ExpiresAt)
	}
	// 不可二次认领（所有权只能 Pool→Task 一次）。
	if _, ok, err := pool.Claim(key); err != nil || ok {
		t.Fatalf("re-claim after commit: ok=%v err=%v", ok, err)
	}
	if _, err := pool.MarkClaimed("lease-1", claimed.Generation); !errors.Is(err, ErrSandboxPoolState) {
		t.Fatalf("re-commit err = %v, want ErrSandboxPoolState", err)
	}

	active, err := pool.Activate("lease-1", claimed.Generation)
	if err != nil {
		t.Fatal(err)
	}
	if active.State != PoolLeaseStateActive || active.Generation != 5 {
		t.Fatalf("active = %+v", active)
	}

	rec, err := pool.Recycle("lease-1", "task_finished_cleanup")
	if err != nil {
		t.Fatal(err)
	}
	if rec.State != PoolLeaseStateRecycling || rec.Generation != 6 || rec.Err != "task_finished_cleanup" {
		t.Fatalf("recycling = %+v", rec)
	}
	// 幂等：已在 recycling 再调不推进 generation、不覆盖原因。
	rec2, err := pool.Recycle("lease-1", "other_reason")
	if err != nil || rec2.Generation != rec.Generation || rec2.Err != rec.Err {
		t.Fatalf("idempotent recycle = %+v err=%v", rec2, err)
	}
	recycled, err := pool.MarkRecycled("lease-1", rec.Generation)
	if err != nil {
		t.Fatal(err)
	}
	if recycled.State != PoolLeaseStateRecycled || recycled.Generation != 7 {
		t.Fatalf("recycled = %+v", recycled)
	}
	if err := pool.Delete("lease-1"); err != nil {
		t.Fatal(err)
	}
	if _, ok := pool.Get("lease-1"); ok {
		t.Fatal("lease still present after delete")
	}
}

func TestPreparedLeasePool_ClaimOnlyUnexpiredReadyFIFO(t *testing.T) {
	repo := newFakePoolRepo()
	now := time.Date(2026, 12, 25, 8, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	pool, err := NewPreparedLeasePool(repo, time.Minute, clock)
	if err != nil {
		t.Fatal(err)
	}
	key := testPoolKey(`D:\repo`, "codebuddy")
	for _, id := range []string{"lease-a", "lease-b"} {
		if _, err := pool.Provisioning(id, key, `D:\repo`, `D:\repo\.worktrees\`+id, "", 1); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.MarkReady("lease-a"); err != nil {
		t.Fatal(err)
	}
	now = now.Add(5 * time.Second)
	if _, err := pool.MarkReady("lease-b"); err != nil {
		t.Fatal(err)
	}
	// FIFO：a 先就绪先被认领。
	first, ok, err := pool.Claim(key)
	if err != nil || !ok || first.LeaseID != "lease-a" {
		t.Fatalf("first claim = %+v ok=%v err=%v, want lease-a", first, ok, err)
	}
	// 推进到 a 的过期时刻之后：a 已 claiming（非 ready），ExpireReady 不得回收它；
	// b（ready，+65s 过期）仍在有效期内，可被认领。
	now = now.Add(56 * time.Second) // T0+61s: a 已过 T0+60s，b 到 T0+65s 仍有效
	expired, err := pool.ExpireReady()
	if err != nil {
		t.Fatal(err)
	}
	if len(expired) != 0 {
		t.Fatalf("expired = %v, want empty (claiming lease must not be expired)", expired)
	}
	second, ok, err := pool.Claim(key)
	if err != nil || !ok || second.LeaseID != "lease-b" {
		t.Fatalf("second claim = %+v ok=%v err=%v, want lease-b", second, ok, err)
	}
	// 新就绪第三条：到过期时刻后不可认领、被 ExpireReady 回收。
	if _, err := pool.Provisioning("lease-c", key, `D:\repo`, "", "", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.MarkReady("lease-c"); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	if _, ok, err := pool.Claim(key); err != nil || ok {
		t.Fatalf("claim expired: ok=%v err=%v, want false", ok, err)
	}
	if n := pool.ReadyCount(key); n != 0 {
		t.Fatalf("ready count after expiry = %d, want 0", n)
	}
	expired, err = pool.ExpireReady()
	if err != nil {
		t.Fatal(err)
	}
	if len(expired) != 1 || expired[0] != "lease-c" {
		t.Fatalf("expired = %v, want [lease-c]", expired)
	}
}

func TestPreparedLeasePool_PersistAcrossReopen(t *testing.T) {
	repo := newFakePoolRepo()
	now := time.Date(2026, 12, 25, 8, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	pool1, err := NewPreparedLeasePool(repo, 10*time.Minute, clock)
	if err != nil {
		t.Fatal(err)
	}
	key := testPoolKey(`C:\Users\Administrator\repo`, "codebuddy")
	if _, err := pool1.Provisioning("lease-x", key, `C:\Users\Administrator\repo`, `C:\Users\Administrator\repo`, "", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := pool1.MarkReady("lease-x"); err != nil {
		t.Fatal(err)
	}
	// 模拟重启：新池实例从仓库恢复，claim 能力保留。
	pool2, err := NewPreparedLeasePool(repo, 10*time.Minute, clock)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := pool2.Get("lease-x")
	if !ok || got.State != PoolLeaseStateReady || !got.Key.equal(key) {
		t.Fatalf("reload lease = %+v ok=%v", got, ok)
	}
	claimed, ok, err := pool2.Claim(key)
	if err != nil || !ok || claimed.LeaseID != "lease-x" {
		t.Fatalf("claim after reopen = %+v ok=%v err=%v", claimed, ok, err)
	}
	if _, ok := pool1.Get("lease-x"); !ok {
		// pool1 内存副本未同步属预期；关键是在库 CAS 已推进，pool1 的过期 generation 会失败。
		_ = ok
	}
	if _, err := pool1.MarkClaimed("lease-x", got.Generation+1); !errors.Is(err, ErrSandboxPoolCAS) {
		t.Fatalf("old pool stale transition err = %v, want ErrSandboxPoolCAS", err)
	}
}
