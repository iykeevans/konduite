package discovery_test

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/iykeevans/konduite/runtime/internal/adapters"
	"github.com/iykeevans/konduite/runtime/internal/discovery"
)

type recordHandler struct{ lines *[]string }

func (h recordHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h recordHandler) Handle(_ context.Context, r slog.Record) error {
	line := r.Level.String() + " " + r.Message
	r.Attrs(func(a slog.Attr) bool { line += " " + a.Key + "=" + a.Value.String(); return true })
	*h.lines = append(*h.lines, line)
	return nil
}
func (h recordHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h recordHandler) WithGroup(string) slog.Handler      { return h }

func TestDetectOnlyAgentIsReportedNotAnnounced(t *testing.T) {
	yes := adapters.Detection{Installed: true, Version: "1.0.0", Path: "/home/dev/bin/claude"}
	var lines []string
	log := slog.New(recordHandler{&lines})
	list := []discovery.Detector{
		discovery.DetectOnly(&fake{provider: "claude_code", det: yes}),
		discovery.DetectOnly(&fake{provider: "codex", det: adapters.Detection{}}),
		&fake{provider: "echo", det: yes},
	}

	got := discovery.Scan(t.Context(), log, time.Second, list)

	want := map[string]discovery.Status{
		"claude_code": discovery.StatusNoAdapter,
		"codex":       discovery.StatusNotInstalled,
		"echo":        discovery.StatusAnnounced,
	}
	if len(got) != len(want) {
		t.Fatalf("scan returned %d results, want %d", len(got), len(want))
	}
	for _, r := range got {
		if r.Status != want[r.Provider] {
			t.Errorf("%s status = %q, want %q", r.Provider, r.Status, want[r.Provider])
		}
	}
	announced := discovery.Announced(got)
	if len(announced) != 1 || announced[0].Provider != "echo" {
		t.Errorf("announced = %+v, want only echo", announced)
	}
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "WARN") || !strings.Contains(joined, "no adapter registered") || !strings.Contains(joined, "claude_code") {
		t.Errorf("logs = %q, want a warning that claude_code is installed with no adapter", joined)
	}
	if strings.Contains(joined, "/home/dev") {
		t.Errorf("logs leak a local path: %q", joined)
	}
}

func TestRunSkipsDetectOnlyAgents(t *testing.T) {
	yes := adapters.Detection{Installed: true}
	got := discovery.Run(t.Context(), quiet(), time.Second, []discovery.Detector{discovery.DetectOnly(&fake{provider: "codex", det: yes})})
	if got == nil || len(got) != 0 {
		t.Errorf("announced = %#v, want an empty non-nil slice", got)
	}
}
