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

// UnsignedConfirmation is the explicit user confirmation gate for installing
// or upgrading to an unsigned bundle under the personal-use signing policy.
// The default (nil/DisabledUnsignedConfirmation) is fail-closed.
type UnsignedConfirmation interface {
	ConfirmUnsigned(ctx context.Context, action, bundleVersion string) error
}

// UnsignedConfirmationFunc adapts a function to UnsignedConfirmation.
type UnsignedConfirmationFunc func(ctx context.Context, action, bundleVersion string) error

func (f UnsignedConfirmationFunc) ConfirmUnsigned(ctx context.Context, action, bundleVersion string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return f(ctx, action, bundleVersion)
}

// DisabledUnsignedConfirmation is the fail-closed default: unsigned installs
// are rejected unless a real confirmation gate is wired in.
type DisabledUnsignedConfirmation struct{}

func (DisabledUnsignedConfirmation) ConfirmUnsigned(ctx context.Context, action, bundleVersion string) error {
	return coded(ErrUnsignedConfirmationRequired, "unsigned_confirmation_required", "", "explicit user confirmation required for unsigned bundle", nil)
}

// FakeUnsignedConfirmation is an in-memory confirmation gate for tests.
type FakeUnsignedConfirmation struct {
	Confirmed   bool
	Err         error
	Calls       int
	LastAction  string
	LastVersion string
}

func (f *FakeUnsignedConfirmation) ConfirmUnsigned(ctx context.Context, action, bundleVersion string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.Calls++
	f.LastAction = action
	f.LastVersion = bundleVersion
	if f.Err != nil {
		return f.Err
	}
	if !f.Confirmed {
		return coded(ErrUnsignedConfirmationRequired, "unsigned_confirmation_required", "", "user did not confirm unsigned bundle", nil)
	}
	return nil
}
