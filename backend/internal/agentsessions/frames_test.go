package agentsessions_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/iykeevans/konduite/backend/internal/agentsessions"
	"github.com/iykeevans/konduite/backend/internal/gateway"
	"github.com/iykeevans/konduite/packages/contracts"
	"github.com/iykeevans/konduite/packages/contracts/validate"
)

type fakeRecorder struct {
	calls   []agentsessions.Observation
	runtime []uuid.UUID
	outcome agentsessions.Outcome
	err     error
}

func (f *fakeRecorder) Record(_ context.Context, runtimeID uuid.UUID, obs agentsessions.Observation) (agentsessions.Outcome, error) {
	f.calls = append(f.calls, obs)
	f.runtime = append(f.runtime, runtimeID)
	return f.outcome, f.err
}

func frameWith(typ, data string) contracts.Frame {
	return contracts.Frame{Type: typ, Version: 1, Data: json.RawMessage(data)}
}

func TestFramesRouteToTheRecorderWithTheConnectionsRuntime(t *testing.T) {
	rt := uuid.New()
	at := time.Now().Add(-time.Minute).UTC().Truncate(time.Second)
	data := `{"provider":"claude_code","agent_name":"claude","session_id":"s-1","status":"idle","title":"fix it","observed_at":"` +
		at.Format(time.RFC3339) + `"}`

	for _, tc := range []struct {
		typ     string
		handler func(*agentsessions.Frames) gateway.FrameHandler
	}{
		{agentsessions.FrameDiscovered, func(f *agentsessions.Frames) gateway.FrameHandler { return f.HandleDiscovered }},
		{agentsessions.FrameUpdated, func(f *agentsessions.Frames) gateway.FrameHandler { return f.HandleUpdated }},
	} {
		t.Run(tc.typ, func(t *testing.T) {
			rec := &fakeRecorder{outcome: agentsessions.OutcomeCreated}
			h := tc.handler(agentsessions.NewFrames(rec))
			if err := h(t.Context(), &gateway.Conn{RuntimeID: rt}, frameWith(tc.typ, data)); err != nil {
				t.Fatal(err)
			}
			if len(rec.calls) != 1 || rec.runtime[0] != rt {
				t.Fatalf("recorded %d times for %v, want once for %v", len(rec.calls), rec.runtime, rt)
			}
			got := rec.calls[0]
			if got.Provider != "claude_code" || got.AgentName != "claude" || got.SessionID != "s-1" ||
				got.Status != agentsessions.StatusIdle || got.Title == nil || *got.Title != "fix it" || !got.ObservedAt.Equal(at) {
				t.Errorf("observation = %+v", got)
			}
		})
	}
}

func TestFramesRealPayloadsPassTheContractAndTheHandler(t *testing.T) {
	raw := `{"id":"6f1c2b9e-3a4d-4e8f-9b1a-2c3d4e5f6a7b","type":"runtime.session.updated","version":1,"sent_at":"2026-12-05T10:00:00Z",` +
		`"data":{"provider":"codex","agent_name":"c","session_id":"s","status":"ended","observed_at":"2026-12-05T10:00:00Z"}}`
	f, err := validate.Frame([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	rec := &fakeRecorder{outcome: agentsessions.OutcomeUpdated}
	if err := agentsessions.NewFrames(rec).HandleUpdated(t.Context(), &gateway.Conn{RuntimeID: uuid.New()}, f); err != nil {
		t.Fatal(err)
	}
	if len(rec.calls) != 1 || rec.calls[0].Status != agentsessions.StatusEnded {
		t.Errorf("calls = %+v", rec.calls)
	}
}

func TestFramesCapTheTitleAndClampTheClock(t *testing.T) {
	rec := &fakeRecorder{outcome: agentsessions.OutcomeCreated}
	h := agentsessions.NewFrames(rec).HandleDiscovered
	far := time.Now().Add(48 * time.Hour).UTC().Format(time.RFC3339)
	data := `{"provider":"p","agent_name":"a","session_id":"s","status":"active","title":"` + strings.Repeat("x", 300) + `","observed_at":"` + far + `"}`
	if err := h(t.Context(), &gateway.Conn{}, frameWith(agentsessions.FrameDiscovered, data)); err != nil {
		t.Fatal(err)
	}
	got := rec.calls[0]
	if len(*got.Title) != agentsessions.MaxTitleLength {
		t.Errorf("title length = %d, want %d", len(*got.Title), agentsessions.MaxTitleLength)
	}
	if got.ObservedAt.After(time.Now().Add(time.Minute)) {
		t.Errorf("observed_at %v was not clamped", got.ObservedAt)
	}
}

func TestFramesDropWhatCannotBeRecordedWithoutClosingTheConnection(t *testing.T) {
	good := `{"provider":"p","agent_name":"a","session_id":"s","status":"active","observed_at":"2026-12-05T10:00:00Z"}`
	tests := []struct {
		name        string
		data        string
		recErr      error
		wantRecords int
		wantErr     bool
		wantOutcome string
	}{
		{name: "unknown agent", data: good, recErr: agentsessions.ErrAgentNotFound, wantRecords: 1, wantOutcome: "unknown_agent"},
		{name: "not json", data: `[]`, wantOutcome: "invalid"},
		{name: "unknown status", data: strings.Replace(good, "active", "paused", 1), wantOutcome: "invalid"},
		{name: "zero time", data: strings.Replace(good, "2026-12-05T10:00:00Z", "0001-01-01T00:00:00Z", 1), wantOutcome: "invalid"},
		{name: "empty session id", data: strings.Replace(good, `"s"`, `""`, 1), wantOutcome: "invalid"},
		{name: "database error closes the connection", data: good, recErr: errors.New("db down"), wantRecords: 1, wantErr: true, wantOutcome: "error"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reader := sdkmetric.NewManualReader()
			rec := &fakeRecorder{err: tt.recErr}
			h := agentsessions.NewFrames(rec, agentsessions.WithMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))))
			err := h.HandleUpdated(t.Context(), &gateway.Conn{}, frameWith(agentsessions.FrameUpdated, tt.data))
			if (err != nil) != tt.wantErr {
				t.Errorf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if len(rec.calls) != tt.wantRecords {
				t.Errorf("recorded %d, want %d", len(rec.calls), tt.wantRecords)
			}
			if n := frameCount(t, reader, agentsessions.FrameUpdated, tt.wantOutcome); n != 1 {
				t.Errorf("frames{type=updated,outcome=%s} = %d, want 1", tt.wantOutcome, n)
			}
		})
	}
}

func TestFramesNeverLogSessionIDsOrTitles(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	const secret = "SECRET-PROMPT-TEXT"
	data := `{"provider":"p","agent_name":"a","session_id":"` + secret + `","status":"active","title":"` + secret + `","observed_at":"2026-12-05T10:00:00Z"}`
	for _, recErr := range []error{nil, agentsessions.ErrAgentNotFound} {
		rec := &fakeRecorder{outcome: agentsessions.OutcomeCreated, err: recErr}
		_ = agentsessions.NewFrames(rec).HandleDiscovered(t.Context(), &gateway.Conn{}, frameWith(agentsessions.FrameDiscovered, data))
	}
	_ = agentsessions.NewFrames(&fakeRecorder{}).HandleDiscovered(t.Context(), &gateway.Conn{},
		frameWith(agentsessions.FrameDiscovered, strings.Replace(data, "active", "bogus", 1)))
	if strings.Contains(buf.String(), secret) {
		t.Errorf("log leaked session text: %s", buf.String())
	}
	if buf.Len() == 0 {
		t.Error("expected the dropped frames to be logged")
	}
}

func frameCount(t *testing.T, r *sdkmetric.ManualReader, typ, outcome string) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := r.Collect(t.Context(), &rm); err != nil {
		t.Fatal(err)
	}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			sum, ok := m.Data.(metricdata.Sum[int64])
			if m.Name != "konduite.session.frames" || !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				gotType, _ := dp.Attributes.Value(attribute.Key("type"))
				gotOutcome, _ := dp.Attributes.Value(attribute.Key("outcome"))
				if gotType.AsString() == typ && gotOutcome.AsString() == outcome {
					if dp.Attributes.Len() != 2 {
						t.Errorf("attributes = %v, want only type and outcome", dp.Attributes)
					}
					return dp.Value
				}
			}
		}
	}
	return 0
}

func TestMuxRoutesEachSessionFrameTypeToItsHandler(t *testing.T) {
	rec := &fakeRecorder{outcome: agentsessions.OutcomeCreated}
	frames := agentsessions.NewFrames(rec)
	mux := gateway.NewMux()
	mux.Handle(agentsessions.FrameDiscovered, frames.HandleDiscovered)
	mux.Handle(agentsessions.FrameUpdated, frames.HandleUpdated)

	data := `{"provider":"p","agent_name":"a","session_id":"s","status":"active","observed_at":"2026-12-05T10:00:00Z"}`
	for _, typ := range []string{agentsessions.FrameDiscovered, agentsessions.FrameUpdated} {
		if err := mux.Receive(t.Context(), &gateway.Conn{RuntimeID: uuid.New()}, frameWith(typ, data)); err != nil {
			t.Fatal(err)
		}
	}
	if len(rec.calls) != 2 {
		t.Errorf("recorded %d observations, want 2", len(rec.calls))
	}
}
