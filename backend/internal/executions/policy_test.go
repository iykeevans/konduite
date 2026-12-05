package executions

import "testing"

func TestEffectiveModeIsTheStricterOfWorkspaceAndRuntime(t *testing.T) {
	tests := []struct {
		name      string
		workspace Mode
		runtime   Mode
		want      Mode
	}{
		{"both auto", ModeAuto, ModeAuto, ModeAuto},
		{"workspace required, runtime auto", ModeRequired, ModeAuto, ModeRequired},
		{"workspace auto, runtime required", ModeAuto, ModeRequired, ModeRequired},
		{"both required", ModeRequired, ModeRequired, ModeRequired},
		{"runtime mode unknown", ModeAuto, "", ModeRequired},
		{"workspace mode unknown", "", ModeAuto, ModeRequired},
		{"both unknown", "", "", ModeRequired},
		{"unrecognised workspace value", Mode("bogus"), ModeAuto, ModeRequired},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Effective(tt.workspace, tt.runtime); got != tt.want {
				t.Fatalf("Effective(%q, %q) = %q, want %q", tt.workspace, tt.runtime, got, tt.want)
			}
		})
	}
}

func TestInitialStatusWaitsOnlyWhenApprovalIsRequired(t *testing.T) {
	tests := []struct {
		mode Mode
		want Status
	}{
		{ModeRequired, StatusAwaitingApproval},
		{ModeAuto, StatusQueued},
		{"", StatusAwaitingApproval},
	}
	for _, tt := range tests {
		if got := InitialStatus(tt.mode); got != tt.want {
			t.Fatalf("InitialStatus(%q) = %q, want %q", tt.mode, got, tt.want)
		}
	}
}

func TestDecisionAllows(t *testing.T) {
	tests := []struct {
		name string
		d    Decision
		from Status
		ok   bool
	}{
		{"approve from awaiting", ApproveDecision, StatusAwaitingApproval, true},
		{"deny from awaiting", DenyDecision, StatusAwaitingApproval, true},
		{"approve already queued is a no-op", ApproveDecision, StatusQueued, true},
		{"deny already cancelled is a no-op", DenyDecision, StatusCancelled, true},
		{"approve after cancel", ApproveDecision, StatusCancelled, false},
		{"deny after approval", DenyDecision, StatusQueued, false},
		{"approve while running", ApproveDecision, StatusRunning, false},
		{"deny after success", DenyDecision, StatusSucceeded, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.d.Allows(tt.from); got != tt.ok {
				t.Fatalf("Allows(%q) = %v, want %v", tt.from, got, tt.ok)
			}
		})
	}
}
