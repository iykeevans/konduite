package approvals

import (
	"errors"
	"testing"
)

func TestSettle(t *testing.T) {
	tests := []struct {
		name        string
		from, to    Status
		wantChanged bool
		wantErr     error
	}{
		{"pending to approved changes", StatusPending, StatusApproved, true, nil},
		{"pending to denied changes", StatusPending, StatusDenied, true, nil},
		{"pending to cancelled changes", StatusPending, StatusCancelled, true, nil},
		{"approved again is a no-op", StatusApproved, StatusApproved, false, nil},
		{"denied again is a no-op", StatusDenied, StatusDenied, false, nil},
		{"cancelled again is a no-op", StatusCancelled, StatusCancelled, false, nil},
		{"approved cannot be denied", StatusApproved, StatusDenied, false, ErrNotPending},
		{"denied cannot be approved", StatusDenied, StatusApproved, false, ErrNotPending},
		{"cancelled cannot be approved", StatusCancelled, StatusApproved, false, ErrNotPending},
		{"expired cannot be approved", StatusExpired, StatusApproved, false, ErrNotPending},
		{"approved cannot be cancelled", StatusApproved, StatusCancelled, false, ErrNotPending},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			changed, err := Settle(tt.from, tt.to)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Settle(%s, %s) error = %v, want %v", tt.from, tt.to, err, tt.wantErr)
			}
			if changed != tt.wantChanged {
				t.Fatalf("Settle(%s, %s) changed = %v, want %v", tt.from, tt.to, changed, tt.wantChanged)
			}
		})
	}
}
