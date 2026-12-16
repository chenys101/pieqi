package installer

import "context"

// ElevationStatus reports the external one-time UAC result. The installer
// never triggers UAC itself: a human confirms it in the external launcher.
type ElevationStatus struct {
	Elevated      bool   `json:"elevated"`
	UserConfirmed bool   `json:"user_confirmed"`
	Reason        string `json:"reason,omitempty"`
}

// ElevationChecker abstracts the external UAC/user confirmation gate.
type ElevationChecker interface {
	Check(ctx context.Context) (ElevationStatus, error)
}

// FakeElevationChecker is an in-memory checker for tests.
type FakeElevationChecker struct {
	Status ElevationStatus
	Err    error
	Calls  int
}

func (f *FakeElevationChecker) Check(ctx context.Context) (ElevationStatus, error) {
	if err := ctx.Err(); err != nil {
		return ElevationStatus{}, err
	}
	f.Calls++
	if f.Err != nil {
		return ElevationStatus{}, f.Err
	}
	return f.Status, nil
}

// DisabledElevationChecker is the fail-closed production placeholder: it
// never elevates or triggers UAC.
type DisabledElevationChecker struct{}

func (DisabledElevationChecker) Check(ctx context.Context) (ElevationStatus, error) {
	return ElevationStatus{Elevated: false, UserConfirmed: false, Reason: "elevation disabled in M5-3 prep"}, nil
}
