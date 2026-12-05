package executions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/gateway"
	"github.com/iykeevans/konduite/packages/contracts"
	"github.com/iykeevans/konduite/packages/contracts/validate"
)

// Frame types for a run's reported status.
const (
	// FrameStatus is the runtime's report of where a run is.
	FrameStatus = "execution.status"
	// FrameStatusAck is the server's receipt for a status report.
	FrameStatusAck = "execution.status_ack"
)

// HandleStatus is the gateway.FrameHandler for execution.status. The runtime
// id comes from the verified connection, so a runtime can only report on its
// own agents; no authz.Can call applies because the runtime's access token is
// the authorization, as for runtime.event_ack. A payload that fails its schema
// closes the connection. Anything else is acked, so the runtime stops resending
// the report.
func (s *Service) HandleStatus(ctx context.Context, c *gateway.Conn, f contracts.Frame) error {
	ack, err := s.ApplyStatus(ctx, c.RuntimeID, f)
	if err != nil {
		return err
	}
	return c.Send(ctx, ack)
}

// ApplyStatus applies one status report from runtimeID and returns the ack to
// send back. The report drives the state machine, with its history row and
// outbox event, and the OBS-005 metrics are recorded once the change has
// committed. A repeat, a report for a run that does not exist or lives on
// another runtime, and one the machine refuses are all acked and change
// nothing, which is what makes a resend safe.
func (s *Service) ApplyStatus(ctx context.Context, runtimeID uuid.UUID, f contracts.Frame) (contracts.Frame, error) {
	raw, err := json.Marshal(f)
	if err != nil {
		return contracts.Frame{}, fmt.Errorf("encode %s: %w", FrameStatus, err)
	}
	if _, err := validate.Frame(raw); err != nil {
		return contracts.Frame{}, fmt.Errorf("invalid %s: %w", FrameStatus, err)
	}
	var report contracts.ExecutionStatus
	if err := json.Unmarshal(f.Data, &report); err != nil {
		return contracts.Frame{}, fmt.Errorf("decode %s: %w", FrameStatus, err)
	}
	messageID, err := uuid.Parse(report.MessageID)
	if err != nil {
		return contracts.Frame{}, fmt.Errorf("%s message id: %w", FrameStatus, err)
	}
	agentID, err := uuid.Parse(report.AgentID)
	if err != nil {
		return contracts.Frame{}, fmt.Errorf("%s agent id: %w", FrameStatus, err)
	}
	var reason FailureReason
	if report.Status == contracts.ExecutionStatusStatusFailed && report.Reason != nil {
		reason = FailureReason(*report.Reason)
	}
	res, err := s.repo.ReportStatus(ctx, runtimeID, messageID, agentID, Status(report.Status), reason)
	switch {
	case errors.Is(err, ErrNotFound):
		slog.WarnContext(ctx, "execution status for no run on this runtime",
			"runtime_id", runtimeID, "message_id", messageID, "agent_id", agentID)
	case err != nil:
		return contracts.Frame{}, err
	case res.Changed:
		s.observeTransition(ctx, res.Execution, res.From)
	}
	body, err := json.Marshal(contracts.ExecutionStatusAck{EventID: f.ID})
	if err != nil {
		return contracts.Frame{}, err
	}
	return contracts.Frame{ID: uuid.NewString(), Type: FrameStatusAck, Version: 1, SentAt: time.Now().UTC(), Data: body}, nil
}
