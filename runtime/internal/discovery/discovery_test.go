package discovery_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/iykeevans/konduite/runtime/internal/adapters"
	"github.com/iykeevans/konduite/runtime/internal/discovery"
)

type fake struct {
	provider string
	det      adapters.Detection
	err      error
	block    bool
	caps     adapters.Capabilities
}

func (f *fake) Provider() string                    { return f.provider }
func (f *fake) Capabilities() adapters.Capabilities { return f.caps }
func (f *fake) Detect(ctx context.Context) (adapters.Detection, error) {
	if f.block {
		<-ctx.Done()
		return adapters.Detection{}, ctx.Err()
	}
	return f.det, f.err
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestRun(t *testing.T) {
	yes := adapters.Detection{Installed: true, Version: "1.2.0", Path: "/usr/local/bin/claude"}
	tests := []struct {
		name    string
		adapter []discovery.Detector
		want    []string // provider/name pairs in announce order
	}{
		{
			name:    "installed adapter is announced under its provider as name",
			adapter: []discovery.Detector{&fake{provider: "claude_code", det: yes}},
			want:    []string{"claude_code/claude_code"},
		},
		{
			name:    "not installed is left out",
			adapter: []discovery.Detector{&fake{provider: "codex", det: adapters.Detection{}}},
			want:    nil,
		},
		{
			name:    "detect error is left out and does not drop the others",
			adapter: []discovery.Detector{&fake{provider: "codex", err: errors.New("boom")}, &fake{provider: "echo", det: yes}},
			want:    []string{"echo/echo"},
		},
		{
			name:    "adapter that never returns is cut off at the timeout",
			adapter: []discovery.Detector{&fake{provider: "codex", block: true}, &fake{provider: "echo", det: yes}},
			want:    []string{"echo/echo"},
		},
		{
			name:    "invalid provider is left out so the hello frame still validates",
			adapter: []discovery.Detector{&fake{provider: "Claude-Code", det: yes}, &fake{provider: "1abc", det: yes}, &fake{provider: "", det: yes}},
			want:    nil,
		},
		{
			name:    "duplicate provider is announced once",
			adapter: []discovery.Detector{&fake{provider: "echo", det: yes}, &fake{provider: "echo", det: yes}},
			want:    []string{"echo/echo"},
		},
		{
			name:    "no adapters announces an empty list",
			adapter: nil,
			want:    nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := discovery.Run(t.Context(), quiet(), 50*time.Millisecond, tt.adapter)
			if got == nil {
				t.Fatal("Run returned nil, want a non-nil slice for the hello frame")
			}
			var pairs []string
			for _, a := range got {
				pairs = append(pairs, a.Provider+"/"+a.Name)
			}
			if strings.Join(pairs, ",") != strings.Join(tt.want, ",") {
				t.Errorf("announced = %v, want %v", pairs, tt.want)
			}
		})
	}
}

func TestRunAnnouncesVersionAndCapabilitiesButNoPath(t *testing.T) {
	f := &fake{
		provider: "codex",
		det:      adapters.Detection{Installed: true, Version: "0.9.1", Path: "/home/dev/bin/codex"},
		caps:     adapters.Capabilities{SupportsResume: true, SupportsCancel: true},
	}
	got := discovery.Run(t.Context(), quiet(), time.Second, []discovery.Detector{f})
	if len(got) != 1 {
		t.Fatalf("announced %d agents, want 1", len(got))
	}
	a := got[0]
	if a.Version == nil || *a.Version != "0.9.1" {
		t.Errorf("version = %v, want 0.9.1", a.Version)
	}
	if a.Capabilities == nil || a.Capabilities.SupportsResume == nil || !*a.Capabilities.SupportsResume ||
		a.Capabilities.SupportsCancel == nil || !*a.Capabilities.SupportsCancel {
		t.Errorf("capabilities = %+v, want resume and cancel set", a.Capabilities)
	}
	if a.Capabilities.SupportsStreaming == nil || *a.Capabilities.SupportsStreaming {
		t.Errorf("streaming = %v, want an explicit false", a.Capabilities.SupportsStreaming)
	}
}

func TestRunAnnouncesEveryCapabilityFlag(t *testing.T) {
	f := &fake{
		provider: "codex",
		det:      adapters.Detection{Installed: true},
		caps:     adapters.Capabilities{SupportsCancel: true, SessionScope: "project", SupportsSessionList: true},
	}
	got := discovery.Run(t.Context(), quiet(), time.Second, []discovery.Detector{f})
	if len(got) != 1 || got[0].Capabilities == nil {
		t.Fatalf("announced %+v, want one agent with capabilities", got)
	}
	c := got[0].Capabilities
	if c.SessionScope == nil || *c.SessionScope != "project" {
		t.Errorf("session_scope = %v, want project", c.SessionScope)
	}
	if c.SupportsCancel == nil || !*c.SupportsCancel {
		t.Errorf("supports_cancel = %v, want true", c.SupportsCancel)
	}
	if c.SupportsResume == nil || *c.SupportsResume || c.SupportsStreaming == nil || *c.SupportsStreaming {
		t.Errorf("resume and streaming = %v, %v, want explicit false", c.SupportsResume, c.SupportsStreaming)
	}
}

func TestRunLeavesOutAgentWithInvalidCapabilities(t *testing.T) {
	yes := adapters.Detection{Installed: true}
	bad := &fake{provider: "codex", det: yes, caps: adapters.Capabilities{SessionScope: strings.Repeat("x", 65)}}
	ok := &fake{provider: "echo", det: yes}
	got := discovery.Run(t.Context(), quiet(), time.Second, []discovery.Detector{bad, ok})
	if len(got) != 1 || got[0].Provider != "echo" {
		t.Fatalf("announced %+v, want only echo; an invalid capability must not fail the whole hello", got)
	}
}

func TestRunCapsAnnouncedAgents(t *testing.T) {
	var list []discovery.Detector
	for i := 0; i < 70; i++ {
		list = append(list, &fake{provider: fmt.Sprintf("p%02d", i), det: adapters.Detection{Installed: true}})
	}
	got := discovery.Run(t.Context(), quiet(), time.Second, list)
	if len(got) > 64 {
		t.Errorf("announced %d agents, the hello schema allows 64", len(got))
	}
}
