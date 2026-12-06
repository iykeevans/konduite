package cli

import (
	"log/slog"
	"testing"

	"github.com/iykeevans/konduite/runtime/internal/adapters/claudecode"
)

func TestNewClaudeCodeAdapter(t *testing.T) {
	a := newClaudeCodeAdapter(slog.Default())
	if a.Provider() != claudecode.Provider {
		t.Errorf("Provider() = %q, want %q", a.Provider(), claudecode.Provider)
	}
	if !a.Capabilities().SupportsCancel {
		t.Error("claudecode adapter should support cancel")
	}
}
