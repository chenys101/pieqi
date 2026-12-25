package core

import (
	"context"
	"testing"
	"time"

	"pieqi/internal/sandbox"
)

// Phase 2 组 D：生产装配开关（sandbox.pool_enabled）与池仓库/大小校验。
func TestAssembleSandboxRuntime_PoolOptions(t *testing.T) {
	// 默认（未启用）不创建池。
	t.Run("disabled_by_flag", func(t *testing.T) {
		store, dataRoot := newWiringTestStore(t)
		opts := baseWiringOpts(store, dataRoot, sandbox.NewFakeACLBackend(), wiringFakeProbes(nil))
		rt, err := AssembleSandboxRuntime(context.Background(), opts)
		if err != nil || rt == nil {
			t.Fatalf("assemble rt=%v err=%v", rt, err)
		}
		defer func() { _ = rt.Close() }()
		if rt.pool != nil || rt.poolSize != 0 {
			t.Fatalf("pool must stay disabled by default: pool=%v size=%d", rt.pool, rt.poolSize)
		}
	})
	// pool_size<=0 视为关闭（即使 PoolEnabled=true）。
	t.Run("size_zero_disables", func(t *testing.T) {
		store, dataRoot := newWiringTestStore(t)
		opts := baseWiringOpts(store, dataRoot, sandbox.NewFakeACLBackend(), wiringFakeProbes(nil))
		opts.PoolEnabled = true
		opts.PoolSize = 0
		rt, err := AssembleSandboxRuntime(context.Background(), opts)
		if err != nil || rt == nil {
			t.Fatalf("assemble rt=%v err=%v", rt, err)
		}
		defer func() { _ = rt.Close() }()
		if rt.pool != nil {
			t.Fatal("pool_size=0 must disable pool")
		}
	})
	// 启用但缺池仓库 → fail-closed。
	t.Run("enabled_requires_pool_repo", func(t *testing.T) {
		store, dataRoot := newWiringTestStore(t)
		opts := baseWiringOpts(store, dataRoot, sandbox.NewFakeACLBackend(), wiringFakeProbes(nil))
		opts.PoolEnabled = true
		opts.PoolSize = 1
		opts.PoolRepo = nil
		rt, err := AssembleSandboxRuntime(context.Background(), opts)
		if rt != nil || err == nil {
			t.Fatalf("assemble rt=%v err=%v, want fail-closed", rt, err)
		}
		if code := SandboxWiringErrorCode(err); code != SandboxWiringCodeLeaseStoreFailed {
			t.Fatalf("error code=%q, want %q (%v)", code, SandboxWiringCodeLeaseStoreFailed, err)
		}
	})
	// 启用 + 池仓库：装配成功，TTL 采用配置值。
	t.Run("enabled_with_repo", func(t *testing.T) {
		store, dataRoot := newWiringTestStore(t)
		opts := baseWiringOpts(store, dataRoot, sandbox.NewFakeACLBackend(), wiringFakeProbes(nil))
		opts.PoolEnabled = true
		opts.PoolSize = 2
		opts.PoolTTL = 7 * time.Minute
		opts.PoolRepo = store.SandboxPoolRepo()
		if opts.PoolRepo == nil {
			t.Skip("test TaskStore backend has no SandboxPoolRepo")
		}
		rt, err := AssembleSandboxRuntime(context.Background(), opts)
		if err != nil || rt == nil {
			t.Fatalf("assemble rt=%v err=%v", rt, err)
		}
		defer func() { _ = rt.Close() }()
		if rt.pool == nil || rt.poolSize != 2 {
			t.Fatalf("pool=%v size=%d, want enabled size 2", rt.pool, rt.poolSize)
		}
		if ttl := rt.pool.TTL(); ttl != 7*time.Minute {
			t.Fatalf("pool ttl=%v, want 7m", ttl)
		}
	})
}
