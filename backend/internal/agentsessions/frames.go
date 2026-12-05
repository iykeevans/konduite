package agentsessions

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/iykeevans/konduite/backend/internal/gateway"
	"github.com/iykeevans/konduite/packages/contracts"
)

// Frame types a runtime sends to report sessions.
const (
	FrameDiscovered = "runtime.session.discovered"
	FrameUpdated    = "runtime.session.updated"
)

// Frames are the gateway.FrameHandlers for the session frames.
type Frames struct {
	rec     Recorder
	metrics *metrics
}

// NewFrames returns Frames that store observations through rec.
func NewFrames(rec Recorder, opts ...Option) *Frames {
	return &Frames{rec: rec, metrics: newMetrics(newOptions(opts...).meterProvider)}
}

// HandleDiscovered is the gateway.FrameHandler for runtime.session.discovered.
func (f *Frames) HandleDiscovered(ctx context.Context, c *gateway.Conn, fr contracts.Frame) error {
	var d contracts.RuntimeSessionDiscovered
	if err := json.Unmarshal(fr.Data, &d); err != nil {
		return f.invalid(ctx, c, FrameDiscovered)
	}
	return f.record(ctx, c, FrameDiscovered, Observation{
		Provider: d.Provider, AgentName: d.AgentName, SessionID: d.SessionID,
		Status: Status(d.Status), Title: d.Title, ObservedAt: d.ObservedAt,
	})
}

// HandleUpdated is the gateway.FrameHandler for runtime.session.updated.
func (f *Frames) HandleUpdated(ctx context.Context, c *gateway.Conn, fr contracts.Frame) error {
	var u contracts.RuntimeSessionUpdated
	if err := json.Unmarshal(fr.Data, &u); err != nil {
		return f.invalid(ctx, c, FrameUpdated)
	}
	return f.record(ctx, c, FrameUpdated, Observation{
		Provider: u.Provider, AgentName: u.AgentName, SessionID: u.SessionID,
		Status: Status(u.Status), Title: u.Title, ObservedAt: u.ObservedAt,
	})
}

// record stores obs for the connection's runtime. An unknown agent or a bad
// payload is dropped: neither is worth closing the socket for. A database
// error is returned, which closes the connection. Logs name the runtime and
// frame type only, since session ids and titles may contain prompt text.
func (f *Frames) record(ctx context.Context, c *gateway.Conn, frameType string, obs Observation) error {
	if !obs.Status.Valid() || obs.SessionID == "" || obs.ObservedAt.IsZero() {
		return f.invalid(ctx, c, frameType)
	}
	obs.Title = NormalizeTitle(obs.Title)
	obs.ObservedAt = ClampObserved(obs.ObservedAt, time.Now())
	outcome, err := f.rec.Record(ctx, c.RuntimeID, obs)
	switch {
	case errors.Is(err, ErrAgentNotFound):
		f.metrics.frame(ctx, frameType, outcomeUnknownAgent)
		slog.WarnContext(ctx, "session frame ignored: runtime has no such agent", "runtime_id", c.RuntimeID, "type", frameType)
		return nil
	case err != nil:
		f.metrics.frame(ctx, frameType, outcomeError)
		return err
	}
	f.metrics.frame(ctx, frameType, string(outcome))
	return nil
}

func (f *Frames) invalid(ctx context.Context, c *gateway.Conn, frameType string) error {
	f.metrics.frame(ctx, frameType, outcomeInvalid)
	slog.WarnContext(ctx, "session frame ignored: invalid payload", "runtime_id", c.RuntimeID, "type", frameType)
	return nil
}
