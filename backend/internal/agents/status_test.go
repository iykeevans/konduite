package agents_test

import (
	"testing"

	"github.com/iykeevans/konduite/backend/internal/agents"
)

func TestDeriveStatus(t *testing.T) {
	tests := []struct {
		name      string
		connected bool
		running   int
		want      agents.Status
	}{
		{"connected and idle", true, 0, agents.StatusOnline},
		{"connected with one execution", true, 1, agents.StatusBusy},
		{"connected with many executions", true, 5, agents.StatusBusy},
		{"disconnected", false, 0, agents.StatusOffline},
		{"disconnected beats running executions", false, 2, agents.StatusOffline},
		{"negative count is idle", true, -1, agents.StatusOnline},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := agents.DeriveStatus(tt.connected, tt.running); got != tt.want {
				t.Errorf("DeriveStatus(%v, %d) = %q, want %q", tt.connected, tt.running, got, tt.want)
			}
		})
	}
}
