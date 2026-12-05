//go:build integration

package codex

import (
	"context"
	"os/exec"
	"testing"
)

// TestDetectRealBinary runs Detect against the codex binary on PATH. It skips
// when codex is not installed, so it never fails for a missing CLI.
func TestDetectRealBinary(t *testing.T) {
	if _, err := exec.LookPath(binary); err != nil {
		t.Skip("codex not on PATH")
	}
	d, err := NewExec().Detect(context.Background())
	if err != nil {
		t.Fatalf("Detect() error = %v", err)
	}
	if !d.Installed || d.Version == "" {
		t.Errorf("Detect() = %+v, want installed with a version", d)
	}
}
