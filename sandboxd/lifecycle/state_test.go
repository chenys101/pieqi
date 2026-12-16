package lifecycle

import (
	"errors"
	"testing"
)

func TestStateMachineLegalAndIllegalTransitions(t *testing.T) {
	legal := []struct {
		state State
		event Event
		want  State
	}{
		{StateNotInstalled, EventInstall, StateConsentRequired},
		{StateNotInstalled, EventUninstall, StateNotInstalled},
		{StateConsentRequired, EventGrantConsent, StateInstalled},
		{StateConsentRequired, EventDeclineConsent, StateConsentRequired},
		{StateConsentRequired, EventRevokeConsent, StateConsentRequired},
		{StateConsentRequired, EventRepair, StateConsentRequired},
		{StateConsentRequired, EventUninstall, StateNotInstalled},
		{StateInstalled, EventStart, StateRunning},
		{StateInstalled, EventStop, StateStopped},
		{StateInstalled, EventRevokeConsent, StateConsentRequired},
		{StateInstalled, EventEnableAutostart, StateInstalled},
		{StateInstalled, EventDisableAutostart, StateInstalled},
		{StateInstalled, EventUpgradeComplete, StateInstalled},
		{StateInstalled, EventRollback, StateInstalled},
		{StateInstalled, EventRepair, StateInstalled},
		{StateInstalled, EventUninstall, StateNotInstalled},
		{StateStopped, EventStart, StateRunning},
		{StateStopped, EventStop, StateStopped},
		{StateStopped, EventRevokeConsent, StateConsentRequired},
		{StateStopped, EventEnableAutostart, StateStopped},
		{StateStopped, EventDisableAutostart, StateStopped},
		{StateStopped, EventUpgradeComplete, StateInstalled},
		{StateStopped, EventRollback, StateInstalled},
		{StateStopped, EventRepair, StateInstalled},
		{StateStopped, EventUninstall, StateNotInstalled},
		{StateRunning, EventBeginDrain, StateDraining},
		{StateRunning, EventStop, StateStopped},
		{StateRunning, EventProcessExit, StateStopped},
		{StateRunning, EventUpgradeStart, StateDraining},
		{StateRunning, EventUninstall, StateDraining},
		{StateDraining, EventDrainComplete, StateStopped},
		{StateDraining, EventDrainTimeout, StateRunning},
		{StateDraining, EventStop, StateStopped},
	}
	for _, tc := range legal {
		got, err := Transition(tc.state, tc.event)
		if err != nil {
			t.Fatalf("Transition(%s,%s) unexpected error: %v", tc.state, tc.event, err)
		}
		if got != tc.want {
			t.Fatalf("Transition(%s,%s) = %s, want %s", tc.state, tc.event, got, tc.want)
		}
		if !IsLegalTransition(tc.state, tc.event) {
			t.Fatalf("IsLegalTransition(%s,%s) = false", tc.state, tc.event)
		}
	}

	illegal := []struct {
		state State
		event Event
	}{
		{StateNotInstalled, EventStart},
		{StateNotInstalled, EventGrantConsent},
		{StateNotInstalled, EventRepair},
		{StateConsentRequired, EventStart},
		{StateConsentRequired, EventEnableAutostart},
		{StateConsentRequired, EventBeginDrain},
		{StateInstalled, EventGrantConsent},
		{StateInstalled, EventBeginDrain},
		{StateInstalled, EventProcessExit},
		{StateRunning, EventInstall},
		{StateRunning, EventStart},
		{StateRunning, EventGrantConsent},
		{StateRunning, EventEnableAutostart},
		{StateRunning, EventRepair},
		{StateDraining, EventStart},
		{StateDraining, EventUpgradeStart},
		{StateDraining, EventUninstall},
		{StateDraining, EventRepair},
		{State("bogus"), EventInstall},
	}
	for _, tc := range illegal {
		if _, err := Transition(tc.state, tc.event); !errors.Is(err, ErrIllegalTransition) {
			t.Fatalf("Transition(%s,%s) err=%v, want ErrIllegalTransition", tc.state, tc.event, err)
		}
		if IsLegalTransition(tc.state, tc.event) {
			t.Fatalf("IsLegalTransition(%s,%s) = true, want false", tc.state, tc.event)
		}
	}

	for _, st := range AllStates() {
		if !st.Valid() {
			t.Fatalf("state %q not valid", st)
		}
		for _, ev := range AllEvents() {
			next, err := Transition(st, ev)
			if err == nil && !next.Valid() {
				t.Fatalf("Transition(%s,%s) returned invalid state %q", st, ev, next)
			}
		}
	}
}
