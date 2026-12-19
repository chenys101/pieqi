package doctor

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestDoctorSingleFlightConcurrentHealthy verifies that N concurrent forced
// startup checks share one actual probe execution. Without single-flight the
// real probes queue on realState.mu and burn their per-probe timeout while
// waiting, which is the E2E-D concurrency cascade.
func TestDoctorSingleFlightConcurrentHealthy(t *testing.T) {
	var calls atomic.Int64
	entered := atomic.Int64{}
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	spec := ProbeSpec{
		Name:     "sf.healthy",
		Category: CategoryBackend,
		Kind:     KindPositive,
		Required: true,
		Timeout:  3 * time.Second,
	}
	p := NewFuncProbe(spec, func(ctx context.Context) Outcome {
		calls.Add(1)
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-release:
		case <-ctx.Done():
			return Outcome{Status: StatusFail, ReasonCode: "probe_canceled"}
		}
		return Outcome{Status: StatusPass, Evidence: "ok"}
	})
	reg := NewRegistry()
	if err := reg.Register(p); err != nil {
		t.Fatal(err)
	}
	d, err := New(Config{Registry: reg, RequiredChecks: []string{spec.Name}})
	if err != nil {
		t.Fatal(err)
	}

	const n = 8
	reports := make([]Report, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			entered.Add(1)
			reports[i], errs[i] = d.EnsureFreshForStartup(context.Background())
		}(i)
	}
	deadline := time.Now().Add(2 * time.Second)
	for entered.Load() < n && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if entered.Load() != n {
		t.Fatalf("entered=%d want %d", entered.Load(), n)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("probe was not started")
	}
	// Give every caller time to join the in-flight run while the probe is blocked.
	time.Sleep(100 * time.Millisecond)
	close(release)
	wg.Wait()

	if got := calls.Load(); got != 1 {
		t.Fatalf("actual probe executions=%d want 1", got)
	}
	for i := 0; i < n; i++ {
		if errs[i] != nil {
			t.Fatalf("caller %d error=%v", i, errs[i])
		}
		if reports[i].Health != HealthHealthy || reports[i].Summary.RequiredFailed != 0 {
			t.Fatalf("caller %d report unhealthy: %+v", i, reports[i].Summary)
		}
	}
}

// TestDoctorSingleFlightSharesFailureAndRetries verifies fail-closed semantics:
// a failed shared report is returned to every caller, is never promoted to a
// healthy cache entry, and a later call performs a new live run.
func TestDoctorSingleFlightSharesFailureAndRetries(t *testing.T) {
	var fail atomic.Bool
	fail.Store(true)
	var calls atomic.Int64
	release := make(chan struct{})
	spec := ProbeSpec{
		Name:     "sf.retry",
		Category: CategoryBackend,
		Kind:     KindPositive,
		Required: true,
		Timeout:  3 * time.Second,
	}
	p := NewFuncProbe(spec, func(ctx context.Context) Outcome {
		calls.Add(1)
		<-release
		if fail.Load() {
			return Outcome{Status: StatusFail, ReasonCode: "forced_failure", Evidence: "down"}
		}
		return Outcome{Status: StatusPass, Evidence: "ok"}
	})
	reg := NewRegistry()
	if err := reg.Register(p); err != nil {
		t.Fatal(err)
	}
	d, err := New(Config{Registry: reg, RequiredChecks: []string{spec.Name}})
	if err != nil {
		t.Fatal(err)
	}

	const n = 4
	reports := make([]Report, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			reports[i], errs[i] = d.EnsureFreshForStartup(context.Background())
		}(i)
	}
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()

	if got := calls.Load(); got != 1 {
		t.Fatalf("concurrent probe executions=%d want 1", got)
	}
	for i := 0; i < n; i++ {
		if errs[i] != nil {
			t.Fatalf("caller %d error=%v", i, errs[i])
		}
		if reports[i].Health != HealthUnhealthy || reports[i].Summary.RequiredFailed != 1 {
			t.Fatalf("caller %d should share failure, got %+v", i, reports[i].Summary)
		}
	}
	if d.flight != nil {
		t.Fatal("in-flight state was not cleared after failure")
	}

	fail.Store(false)
	rep, err := d.EnsureFreshForStartup(context.Background())
	if err != nil || rep.Health != HealthHealthy {
		t.Fatalf("retry after failure: health=%q err=%v", rep.Health, err)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("probe executions after retry=%d want 2 (failure must not be cached)", got)
	}
}

// TestDoctorSingleFlightWaiterCancel verifies a canceled waiter does not abort
// the shared run for other callers, and still gets a fail-closed canceled report.
func TestDoctorSingleFlightWaiterCancel(t *testing.T) {
	var calls atomic.Int64
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	spec := ProbeSpec{
		Name:     "sf.cancel",
		Category: CategoryBackend,
		Kind:     KindPositive,
		Required: true,
		Timeout:  3 * time.Second,
	}
	p := NewFuncProbe(spec, func(ctx context.Context) Outcome {
		calls.Add(1)
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
		return Outcome{Status: StatusPass, Evidence: "ok"}
	})
	reg := NewRegistry()
	if err := reg.Register(p); err != nil {
		t.Fatal(err)
	}
	d, err := New(Config{Registry: reg, RequiredChecks: []string{spec.Name}})
	if err != nil {
		t.Fatal(err)
	}

	ownerDone := make(chan Report, 1)
	go func() {
		rep, _ := d.EnsureFreshForStartup(context.Background())
		ownerDone <- rep
	}()
	<-started

	waitCtx, cancel := context.WithCancel(context.Background())
	waitDone := make(chan error, 1)
	go func() {
		rep, err := d.EnsureFreshForStartup(waitCtx)
		if rep.Health != HealthUnhealthy || !rep.Canceled {
			waitDone <- errors.New("waiter report is not fail-closed canceled")
			return
		}
		waitDone <- err
	}()
	cancel()
	if err := <-waitDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("waiter err=%v want context.Canceled", err)
	}

	close(release)
	rep := <-ownerDone
	if rep.Health != HealthHealthy || calls.Load() != 1 {
		t.Fatalf("owner health=%q calls=%d want healthy/1", rep.Health, calls.Load())
	}
}
