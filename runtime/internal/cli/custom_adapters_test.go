package cli

import (
	"errors"
	"testing"

	"github.com/iykeevans/konduite/runtime/internal/adapters/subprocess"
	"github.com/iykeevans/konduite/runtime/internal/config"
)

func TestCustomAdaptersBuildsDeclaredAgents(t *testing.T) {
	got, err := customAdapters([]config.CustomAdapter{
		{Provider: "acme_bot", Command: "acme-agent", Capabilities: config.CustomCapabilities{SupportsCancel: true}},
		{Provider: "other", Command: "other-agent"},
	})
	if err != nil {
		t.Fatalf("customAdapters() error = %v", err)
	}
	if len(got) != 2 || got[0].Provider() != "acme_bot" || got[1].Provider() != "other" {
		t.Fatalf("adapters = %v, want acme_bot then other", got)
	}
	if !got[0].Capabilities().SupportsCancel {
		t.Error("SupportsCancel not carried from config")
	}
}

func TestCustomAdaptersRejectsBadDeclarations(t *testing.T) {
	tests := []struct {
		name    string
		specs   []config.CustomAdapter
		wantErr error
	}{
		{
			"provider collides with built-in echo",
			[]config.CustomAdapter{{Provider: "echo", Command: "x"}},
			ErrDuplicateProvider,
		},
		{
			"provider declared twice",
			[]config.CustomAdapter{{Provider: "acme", Command: "x"}, {Provider: "acme", Command: "y"}},
			ErrDuplicateProvider,
		},
		{
			"provider fails the hello schema",
			[]config.CustomAdapter{{Provider: "Acme Bot", Command: "x"}},
			subprocess.ErrInvalidSpec,
		},
		{
			"command missing",
			[]config.CustomAdapter{{Provider: "acme"}},
			subprocess.ErrInvalidSpec,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := customAdapters(tt.specs)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("customAdapters() error = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func TestCustomAdaptersNoneDeclared(t *testing.T) {
	got, err := customAdapters(nil)
	if err != nil || len(got) != 0 {
		t.Fatalf("customAdapters(nil) = %v, %v; want none and no error", got, err)
	}
}
