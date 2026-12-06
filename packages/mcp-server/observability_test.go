package mcpserver_test

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	mcpserver "github.com/iykeevans/konduite/packages/mcp-server"
)

type observed struct {
	cs   *mcp.ClientSession
	b    *backend
	logs *bytes.Buffer
	rdr  *sdkmetric.ManualReader
}

func observe(t *testing.T) observed {
	t.Helper()
	b := newBackend(t)
	logs := &bytes.Buffer{}
	rdr := sdkmetric.NewManualReader()
	srv := mcpserver.New(&mcpserver.Client{BaseURL: b.srv.URL, AgentID: agentID, HTTP: b.srv.Client(),
		Token: func(context.Context) (string, error) { return secret, nil }}, "test",
		mcpserver.WithLogger(slog.New(slog.NewTextHandler(logs, nil))),
		mcpserver.WithMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(rdr))))
	ct, st := mcp.NewInMemoryTransports()
	ss, err := srv.Connect(t.Context(), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "0"}, nil).Connect(t.Context(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return observed{cs: cs, b: b, logs: logs, rdr: rdr}
}

func (o observed) calls(t *testing.T) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := o.rdr.Collect(t.Context(), &rm); err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	durations := 0
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			switch d := m.Data.(type) {
			case metricdata.Sum[int64]:
				if m.Name != "konduite.mcp.tool.calls" {
					continue
				}
				for _, dp := range d.DataPoints {
					tool, _ := dp.Attributes.Value(attribute.Key("tool"))
					out, _ := dp.Attributes.Value(attribute.Key("outcome"))
					got[tool.AsString()+"/"+out.AsString()] += dp.Value
				}
			case metricdata.Histogram[float64]:
				if m.Name == "konduite.mcp.tool.duration" {
					durations += len(d.DataPoints)
				}
			}
		}
	}
	if durations == 0 && len(got) > 0 {
		t.Error("no konduite.mcp.tool.duration recorded")
	}
	return got
}

func TestToolCallsAreCountedByBoundedOutcome(t *testing.T) {
	o := observe(t)
	call(t, o.cs, "list_agents", nil)
	call(t, o.cs, "read_messages", map[string]any{"conversation_id": "not-a-uuid"})
	o.b.reply(http.StatusForbidden, `{"error":{"code":"forbidden","message":"no"}}`)
	call(t, o.cs, "create_task", map[string]any{"project_id": proj, "title": "x"})
	o.b.reply(http.StatusBadGateway, `bad`)
	call(t, o.cs, "list_tasks", map[string]any{"project_id": proj})

	want := map[string]int64{
		"list_agents/ok": 1, "read_messages/invalid": 1, "create_task/refused": 1, "list_tasks/error": 1,
	}
	got := o.calls(t)
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %d, want %d (all: %v)", k, got[k], v, got)
		}
	}
	if len(got) != len(want) {
		t.Errorf("series = %v, want only %v", got, want)
	}
}

func TestToolCallLogsNameOutcomeAndNothingFromTheCall(t *testing.T) {
	o := observe(t)
	const private = "private-message-body-xyz"
	o.b.reply(http.StatusForbidden, `{"error":{"code":"forbidden","message":"echoed `+private+`"}}`)
	call(t, o.cs, "post_message", map[string]any{"conversation_id": conv, "content": private})

	out := o.logs.String()
	for _, w := range []string{"tool=post_message", "outcome=refused", "status=403", "duration="} {
		if !strings.Contains(out, w) {
			t.Errorf("log %q lacks %q", out, w)
		}
	}
	for _, leak := range []string{secret, private, conv, "Bearer"} {
		if strings.Contains(out, leak) {
			t.Errorf("log leaks %q: %s", leak, out)
		}
	}
}
