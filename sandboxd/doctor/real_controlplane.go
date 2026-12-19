package doctor

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/chenys101/pieqi/sandboxd/controlpipe"
)

// M5-4 real reachability probe: controlplane.reachable.
//
// Fail-closed: unconfigured/invalid-config/dial-failed/timeout all return a
// structured fail outcome. It only dials the configured local named pipe as
// the current user with a short timeout (or calls an injected Dial function)
// and closes the connection immediately. It never accesses a running
// management service or port 3000 and never starts/installs a service.

func (st *realState) probeControlPlaneReachable(ctx context.Context) Outcome {
	if st.cfg.ControlPlaneDial == nil && strings.TrimSpace(st.cfg.ControlPlanePipeName) == "" {
		return Outcome{
			Status:     StatusFail,
			ReasonCode: "controlplane_not_configured",
			Evidence:   "control-plane pipe is not configured",
			Samples: []SampleSummary{{
				Name: "controlplane_config", Expected: "configured pipe name",
				Observed: "missing", Count: 1, OK: false,
			}},
		}
	}
	pipeName := strings.TrimSpace(st.cfg.ControlPlanePipeName)
	if pipeName != "" {
		if err := controlpipe.ValidatePipeName(pipeName); err != nil {
			return Outcome{
				Status:     StatusFail,
				ReasonCode: "controlplane_invalid_config",
				Evidence:   sanitizeText("control-plane pipe name invalid: "+err.Error(), maxEvidenceRunes),
				Samples: []SampleSummary{{
					Name: "controlplane_config", Expected: "valid local pipe name",
					Observed: "invalid", Count: 1, OK: false,
				}},
			}
		}
	}
	timeout := st.cfg.ControlPlaneTimeout
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	if timeout > 5*time.Second {
		timeout = 5 * time.Second
	}
	if deadline, ok := ctx.Deadline(); ok {
		if remaining := time.Until(deadline); remaining > 0 && remaining < timeout {
			timeout = remaining
		}
	}
	dial := st.cfg.ControlPlaneDial
	if dial == nil {
		dial = func(_ context.Context, name string, t time.Duration) error {
			stream, err := controlpipe.Dial(name, t)
			if err != nil {
				return err
			}
			if stream != nil {
				_ = stream.Close()
			}
			return nil
		}
	}
	if err := ctx.Err(); err != nil {
		return controlPlaneCtxOutcome(err)
	}
	done := make(chan error, 1)
	go func() { done <- dial(ctx, pipeName, timeout) }()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case err := <-done:
		if err != nil {
			if ctx.Err() != nil {
				return controlPlaneCtxOutcome(ctx.Err())
			}
			if errors.Is(err, context.DeadlineExceeded) {
				return Outcome{
					Status: StatusFail, ReasonCode: "controlplane_timeout",
					Evidence: "control-plane pipe dial timed out",
					Samples: []SampleSummary{{
						Name: "controlplane_dial", Expected: "dial ok",
						Observed: "timeout", Count: 1, OK: false,
					}},
				}
			}
			return Outcome{
				Status:     StatusFail,
				ReasonCode: "controlplane_unreachable",
				Evidence:   sanitizeText("control-plane pipe dial failed: "+err.Error(), maxEvidenceRunes),
				Samples: []SampleSummary{{
					Name: "controlplane_dial", Expected: "dial ok current user",
					Observed: "failed", Count: 1, OK: false,
				}},
			}
		}
		return Outcome{
			Status:   StatusPass,
			Evidence: "control-plane pipe dial ok (current user); connection closed (no management API access)",
			Samples: []SampleSummary{{
				Name: "controlplane_dial", Expected: "dial ok current user",
				Observed: "dial=ok closed=true", Count: 1, OK: true,
			}},
		}
	case <-ctx.Done():
		return controlPlaneCtxOutcome(ctx.Err())
	case <-timer.C:
		return Outcome{
			Status: StatusFail, ReasonCode: "controlplane_timeout",
			Evidence: fmt.Sprintf("control-plane pipe dial timed out after %s", timeout.Round(time.Millisecond)),
			Samples: []SampleSummary{{
				Name: "controlplane_dial", Expected: "dial ok",
				Observed: "timeout", Count: 1, OK: false,
			}},
		}
	}
}

func controlPlaneCtxOutcome(err error) Outcome {
	reason := "controlplane_canceled"
	if errors.Is(err, context.DeadlineExceeded) {
		reason = "controlplane_timeout"
	}
	return Outcome{
		Status: StatusFail, ReasonCode: reason,
		Evidence: sanitizeText("control-plane reachability context ended: "+err.Error(), maxEvidenceRunes),
	}
}
