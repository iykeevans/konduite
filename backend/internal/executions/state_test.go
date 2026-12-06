package executions

import (
	"errors"
	"testing"
)

func TestTransition(t *testing.T) {
	tests := []struct {
		name    string
		from    Status
		to      Status
		wantErr bool
	}{
		{"queued starts running", StatusQueued, StatusRunning, false},
		{"queued is held for approval", StatusQueued, StatusAwaitingApproval, false},
		{"queued can be cancelled", StatusQueued, StatusCancelled, false},
		{"queued can fail before start", StatusQueued, StatusFailed, false},
		{"queued cannot succeed without running", StatusQueued, StatusSucceeded, true},
		{"approval releases to queued", StatusAwaitingApproval, StatusQueued, false},
		{"denial cancels", StatusAwaitingApproval, StatusCancelled, false},
		{"awaiting approval cannot run directly", StatusAwaitingApproval, StatusRunning, true},
		{"running succeeds", StatusRunning, StatusSucceeded, false},
		{"running fails", StatusRunning, StatusFailed, false},
		{"running is cancelled", StatusRunning, StatusCancelled, false},
		{"running cannot go back to queued", StatusRunning, StatusQueued, true},
		{"succeeded is final", StatusSucceeded, StatusRunning, true},
		{"failed is final", StatusFailed, StatusQueued, true},
		{"cancelled is final", StatusCancelled, StatusQueued, true},
		{"unknown source", Status("bogus"), StatusRunning, true},
		{"unknown target", StatusQueued, Status("bogus"), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Transition(tt.from, tt.to)
			if tt.wantErr {
				if !errors.Is(err, ErrInvalidTransition) {
					t.Fatalf("Transition(%s, %s) = %v, want ErrInvalidTransition", tt.from, tt.to, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Transition(%s, %s) = %v, want nil", tt.from, tt.to, err)
			}
		})
	}
}

func TestIsTerminal(t *testing.T) {
	tests := map[Status]bool{
		StatusQueued:           false,
		StatusAwaitingApproval: false,
		StatusRunning:          false,
		StatusSucceeded:        true,
		StatusFailed:           true,
		StatusCancelled:        true,
	}
	for s, want := range tests {
		if got := s.IsTerminal(); got != want {
			t.Errorf("%s.IsTerminal() = %v, want %v", s, got, want)
		}
	}
}

func TestCancelable(t *testing.T) {
	tests := map[Status]bool{
		StatusQueued:           true,
		StatusAwaitingApproval: true,
		StatusRunning:          true,
		StatusSucceeded:        false,
		StatusFailed:           false,
		StatusCancelled:        false,
	}
	for s, want := range tests {
		if got := Cancelable(s); got != want {
			t.Errorf("Cancelable(%s) = %v, want %v", s, got, want)
		}
	}
}
