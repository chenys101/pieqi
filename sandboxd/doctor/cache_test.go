package doctor

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

type cacheFixture struct {
	clk      *testClock
	cache    *MemoryCache
	doc      *Doctor
	calls    *int32
	fail     *atomic.Bool
	registry *Registry
	audit    *MemoryAuditSink
}

func newCacheFixture(t *testing.T) *cacheFixture {
	t.Helper()
	clk := &testClock{t: time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)}
	cache := NewMemoryCache()
	calls := int32(0)
	var fail atomic.Bool
	reg := NewRegistry().MustRegister(NewFuncProbe(
		ProbeSpec{Name: "core.required", Category: CategoryBackend, Kind: KindPositive, Required: true},
		func(ctx context.Context) Outcome {
			atomic.AddInt32(&calls, 1)
			if fail.Load() {
				return Outcome{Status: StatusFail, ReasonCode: "probe_failed"}
			}
			return Outcome{Status: StatusPass, Evidence: "ok", Samples: []SampleSummary{{Name: "core.required", Expected: "pass", Observed: "ok", Count: 1, OK: true}}}
		}))
	audit := NewMemoryAuditSink()
	d, err := New(Config{
		Registry: reg, Cache: cache, CacheTTL: time.Minute, AuditSink: audit,
		DoctorVersion: "test-doctor-1", Backend: "fake-backend", BackendVersion: "backend-v1",
		PolicyVersion: "policy-v1", Now: clk.Now,
		RequiredChecks: []string{"core.required"},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return &cacheFixture{clk: clk, cache: cache, doc: d, calls: &calls, fail: &fail, registry: reg, audit: audit}
}

func TestCache_TTLVersionAndStartupForce(t *testing.T) {
	f := newCacheFixture(t)
	ctx := context.Background()
	t0 := f.clk.Now()

	rep, err := f.doc.EnsureFresh(ctx, false)
	if err != nil {
		t.Fatalf("EnsureFresh miss: %v", err)
	}
	if rep.Cached || rep.CacheStatus != "miss" || rep.Health != HealthHealthy {
		t.Fatalf("miss report = %+v", rep)
	}
	if atomic.LoadInt32(f.calls) != 1 || len(f.cache.Data()) == 0 {
		t.Fatalf("calls=%d cache_len=%d", *f.calls, len(f.cache.Data()))
	}

	rep, err = f.doc.EnsureFresh(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Cached || rep.CacheStatus != "hit" || !rep.CheckedAt.Equal(t0) || rep.CacheAgeMS != 0 {
		t.Fatalf("hit report = %+v", rep)
	}
	if atomic.LoadInt32(f.calls) != 1 {
		t.Fatalf("cached hit re-ran probe: calls=%d", *f.calls)
	}

	f.clk.Advance(30 * time.Second)
	rep, err = f.doc.EnsureFresh(ctx, false)
	if err != nil || !rep.Cached || rep.CacheAgeMS != 30000 {
		t.Fatalf("aged hit = %+v err=%v", rep, err)
	}

	rep, err = f.doc.EnsureFreshForStartup(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Cached || rep.CacheStatus != "force" || atomic.LoadInt32(f.calls) != 2 {
		t.Fatalf("force report = %+v calls=%d", rep, *f.calls)
	}

	f.clk.Advance(time.Minute)
	rep, err = f.doc.EnsureFresh(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Cached || rep.CacheStatus != "stale" || atomic.LoadInt32(f.calls) != 3 {
		t.Fatalf("stale report = %+v calls=%d", rep, *f.calls)
	}

	// Backend version change invalidates cache within TTL.
	d2, err := New(Config{
		Registry: f.registry, Cache: f.cache, CacheTTL: time.Minute, AuditSink: f.audit,
		DoctorVersion: "test-doctor-1", Backend: "fake-backend", BackendVersion: "backend-v2",
		PolicyVersion: "policy-v1", Now: f.clk.Now, RequiredChecks: []string{"core.required"},
	})
	if err != nil {
		t.Fatal(err)
	}
	rep, err = d2.EnsureFresh(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Cached || rep.CacheStatus != "fingerprint_mismatch" || rep.BackendVersion != "backend-v2" ||
		atomic.LoadInt32(f.calls) != 4 {
		t.Fatalf("version change report = %+v calls=%d", rep, *f.calls)
	}

	// Doctor version change also invalidates cache.
	d3, err := New(Config{
		Registry: f.registry, Cache: f.cache, CacheTTL: time.Minute, AuditSink: f.audit,
		DoctorVersion: "test-doctor-2", Backend: "fake-backend", BackendVersion: "backend-v2",
		PolicyVersion: "policy-v1", Now: f.clk.Now, RequiredChecks: []string{"core.required"},
	})
	if err != nil {
		t.Fatal(err)
	}
	rep, err = d3.EnsureFresh(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Cached || rep.CacheStatus != "fingerprint_mismatch" || rep.DoctorVersion != "test-doctor-2" {
		t.Fatalf("doctor version change = %+v", rep)
	}
}

func TestCache_InvalidConfigRejected(t *testing.T) {
	reg := NewRegistry().MustRegister(passProbe("a", true))
	if _, err := New(Config{Registry: reg, CacheTTL: -time.Second}); err == nil {
		t.Fatal("negative TTL accepted")
	}
	if _, err := New(Config{Registry: reg, CacheTTL: MaxCacheTTL + time.Second}); err == nil {
		t.Fatal("TTL above MaxCacheTTL accepted (permanent cache risk)")
	}
	if _, err := New(Config{Registry: reg, DefaultProbeTimeout: -time.Second}); err == nil {
		t.Fatal("negative timeout accepted")
	}
}

func TestCache_FailClosedCorruptTamperedAndClockRollback(t *testing.T) {
	ctx := context.Background()
	mutateCache := func(t *testing.T, f *cacheFixture, fn func(map[string]any)) {
		t.Helper()
		raw := f.cache.Data()
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatalf("unmarshal cache: %v", err)
		}
		fn(m)
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		f.cache.SetData(b)
	}
	seed := func(t *testing.T) *cacheFixture {
		t.Helper()
		f := newCacheFixture(t)
		if _, err := f.doc.EnsureFresh(ctx, false); err != nil {
			t.Fatal(err)
		}
		return f
	}

	t.Run("corrupt json", func(t *testing.T) {
		f := seed(t)
		before := atomic.LoadInt32(f.calls)
		f.cache.SetData([]byte("{not-json"))
		rep, err := f.doc.EnsureFresh(ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		if rep.Cached || rep.CacheStatus != "corrupt" || rep.Health != HealthHealthy ||
			atomic.LoadInt32(f.calls) != before+1 {
			t.Fatalf("corrupt cache report = %+v calls=%d", rep, *f.calls)
		}
	})

	t.Run("unknown field strict decode", func(t *testing.T) {
		f := seed(t)
		mutateCache(t, f, func(m map[string]any) { m["unexpected_field"] = true })
		rep, err := f.doc.EnsureFresh(ctx, false)
		if err != nil || rep.Cached || rep.CacheStatus != "corrupt" {
			t.Fatalf("unknown field report = %+v err=%v", rep, err)
		}
	})

	t.Run("schema mismatch", func(t *testing.T) {
		f := seed(t)
		mutateCache(t, f, func(m map[string]any) { m["schema_version"] = DoctorSchemaVersion + 1 })
		rep, err := f.doc.EnsureFresh(ctx, false)
		if err != nil || rep.Cached || rep.CacheStatus != "schema_mismatch" {
			t.Fatalf("schema mismatch report = %+v err=%v", rep, err)
		}
	})

	t.Run("version mismatch inside envelope", func(t *testing.T) {
		f := seed(t)
		mutateCache(t, f, func(m map[string]any) { m["doctor_version"] = "tampered" })
		rep, err := f.doc.EnsureFresh(ctx, false)
		if err != nil || rep.Cached || rep.CacheStatus != "version_mismatch" {
			t.Fatalf("version mismatch report = %+v err=%v", rep, err)
		}
	})

	t.Run("fingerprint mismatch", func(t *testing.T) {
		f := seed(t)
		mutateCache(t, f, func(m map[string]any) { m["fingerprint"] = "deadbeef" })
		rep, err := f.doc.EnsureFresh(ctx, false)
		if err != nil || rep.Cached || rep.CacheStatus != "fingerprint_mismatch" {
			t.Fatalf("fingerprint mismatch report = %+v err=%v", rep, err)
		}
	})

	t.Run("ttl invalid and changed", func(t *testing.T) {
		f := seed(t)
		mutateCache(t, f, func(m map[string]any) { m["ttl_seconds"] = 0 })
		rep, err := f.doc.EnsureFresh(ctx, false)
		if err != nil || rep.Cached || rep.CacheStatus != "ttl_invalid" {
			t.Fatalf("ttl invalid report = %+v err=%v", rep, err)
		}
		mutateCache(t, f, func(m map[string]any) { m["ttl_seconds"] = 120 })
		rep, err = f.doc.EnsureFresh(ctx, false)
		if err != nil || rep.Cached || rep.CacheStatus != "ttl_changed" {
			t.Fatalf("ttl changed report = %+v err=%v", rep, err)
		}
	})

	t.Run("clock rollback", func(t *testing.T) {
		f := newCacheFixture(t)
		t0 := f.clk.Now()
		if _, err := f.doc.EnsureFresh(ctx, false); err != nil {
			t.Fatal(err)
		}
		f.clk.Set(t0.Add(-time.Second))
		rep, err := f.doc.EnsureFresh(ctx, false)
		if err != nil || rep.Cached || rep.CacheStatus != "clock_rollback" || atomic.LoadInt32(f.calls) != 2 {
			t.Fatalf("clock rollback report = %+v err=%v calls=%d", rep, err, *f.calls)
		}
	})

	t.Run("unhealthy cached rejected", func(t *testing.T) {
		f := seed(t)
		var env CacheEnvelope
		if err := json.Unmarshal(f.cache.Data(), &env); err != nil {
			t.Fatal(err)
		}
		env.Report.Health = HealthUnhealthy
		env.Report.Summary.RequiredFailed = 1
		b, _ := json.Marshal(env)
		f.cache.SetData(b)
		rep, err := f.doc.EnsureFresh(ctx, false)
		if err != nil || rep.Cached || rep.CacheStatus != "unhealthy_cached" {
			t.Fatalf("unhealthy cached report = %+v err=%v", rep, err)
		}
	})

	t.Run("load error revalidates", func(t *testing.T) {
		f := newCacheFixture(t)
		f.cache.SetLoadErr(errors.New("disk unreadable"))
		rep, err := f.doc.EnsureFresh(ctx, false)
		if err != nil || rep.Cached || rep.CacheStatus != "load_error" || rep.Health != HealthHealthy {
			t.Fatalf("load error report = %+v err=%v", rep, err)
		}
	})
}

func TestCache_FailureCannotBeBypassedByCache(t *testing.T) {
	ctx := context.Background()
	f := newCacheFixture(t)
	rep, err := f.doc.EnsureFresh(ctx, false)
	if err != nil || rep.Health != HealthHealthy {
		t.Fatalf("initial healthy = %+v err=%v", rep, err)
	}
	if len(f.cache.Data()) == 0 {
		t.Fatal("expected cache after healthy")
	}
	f.fail.Store(true)
	// Force pre-start revalidation fails; old healthy cache must be purged.
	rep, err = f.doc.EnsureFreshForStartup(ctx)
	if err != nil {
		t.Fatalf("force unhealthy returned Go error: %v", err)
	}
	if rep.Health != HealthUnhealthy || rep.Cached {
		t.Fatalf("force unhealthy report = %+v", rep)
	}
	if len(f.cache.Data()) != 0 {
		t.Fatal("failed check must invalidate cached healthy report")
	}
	// Subsequent non-force call must still probe live and fail (no cache bypass).
	before := atomic.LoadInt32(f.calls)
	rep, err = f.doc.EnsureFresh(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Health != HealthUnhealthy || rep.Cached || atomic.LoadInt32(f.calls) != before+1 {
		t.Fatalf("cache bypassed failure: %+v calls=%d", rep, *f.calls)
	}
	if len(f.cache.Data()) != 0 {
		t.Fatal("unhealthy report must not be cached")
	}
}

func TestCache_SaveErrorAuditErrorAndFileCache(t *testing.T) {
	ctx := context.Background()
	t.Run("save error recorded and cache deleted", func(t *testing.T) {
		f := newCacheFixture(t)
		f.cache.SetSaveErr(errors.New("disk full"))
		rep, err := f.doc.EnsureFresh(ctx, false)
		if err != nil {
			t.Fatalf("save failure should not fail health: %v", err)
		}
		if rep.CacheError != "cache_save_failed" || rep.CacheStatus != "save_error" || len(f.cache.Data()) != 0 {
			t.Fatalf("save error report = %+v data_len=%d", rep, len(f.cache.Data()))
		}
	})

	t.Run("audit error fails closed and does not cache", func(t *testing.T) {
		f := newCacheFixture(t)
		f.audit.SetErr(errors.New("audit sink down"))
		rep, err := f.doc.EnsureFresh(ctx, false)
		if err == nil {
			t.Fatal("audit failure must be returned")
		}
		if rep.Health != HealthHealthy {
			t.Fatalf("report = %+v", rep)
		}
		if len(f.cache.Data()) != 0 {
			t.Fatal("audit failure must not cache result")
		}
	})

	t.Run("file cache round trip", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "doctor-cache.json")
		clk := &testClock{t: time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)}
		reg := NewRegistry().MustRegister(passProbe("a.req", true))
		mk := func() *Doctor {
			d, err := New(Config{Registry: reg, Cache: NewFileCache(path), CacheTTL: time.Minute,
				Backend: "b", BackendVersion: "v1", Now: clk.Now})
			if err != nil {
				t.Fatal(err)
			}
			return d
		}
		rep, err := mk().EnsureFresh(ctx, false)
		if err != nil || rep.Cached {
			t.Fatalf("file cache miss = %+v err=%v", rep, err)
		}
		fi, err := os.Stat(path)
		if err != nil || fi.IsDir() {
			t.Fatalf("cache file missing: %v", err)
		}
		rep, err = mk().EnsureFresh(ctx, false)
		if err != nil || !rep.Cached || rep.CacheStatus != "hit" {
			t.Fatalf("file cache hit = %+v err=%v", rep, err)
		}
	})
}
