package executions

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/iykeevans/konduite/backend/internal/deliveries"
	"github.com/iykeevans/konduite/backend/internal/store"
)

// RouteStarter records the run behind each agent delivery the message router
// inserts. It satisfies deliveries.ExecutionStarter.
type RouteStarter struct {
	metrics *metrics
}

// NewRouteStarter returns a RouteStarter.
func NewRouteStarter(opts ...Option) *RouteStarter {
	return &RouteStarter{metrics: newMetrics(newOptions(opts...).meterProvider)}
}

// StartForDelivery stores the run for the delivery in the router's
// transaction: queued when the effective approval mode is auto, otherwise
// awaiting_approval. The unique key on (message, agent) makes a replayed
// message, or a run POST /executions already made, a no-op that returns a nil
// afterCommit. The router has no principal: the run is requested by the
// message's sender, and the sender was authorized when the message was written.
func (s *RouteStarter) StartForDelivery(ctx context.Context, q *store.Queries, c deliveries.ExecutionCandidate) (func(context.Context), error) {
	workspaceMode := ModeRequired
	switch mode, err := q.GetExecutionPolicyMode(ctx, c.WorkspaceID); {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return nil, fmt.Errorf("workspace mode: %w", err)
	default:
		workspaceMode = Mode(mode)
	}
	rt, err := q.GetAgentRuntimeMode(ctx, c.AgentID)
	if err != nil {
		return nil, fmt.Errorf("agent runtime: %w", err)
	}
	runtimeMode := ModeRequired
	if rt.ApprovalMode != nil && *rt.ApprovalMode == string(ModeAuto) {
		runtimeMode = ModeAuto
	}
	run, created, err := startLocked(ctx, q, NewExecution{
		WorkspaceID:    c.WorkspaceID,
		ProjectID:      c.ProjectID,
		ConversationID: c.ConversationID,
		MessageID:      c.MessageID,
		AgentID:        c.AgentID,
		CorrelationID:  uuid.New(),
		Status:         InitialStatus(Effective(workspaceMode, runtimeMode)),
		RequestedBy:    c.RequestedBy,
	})
	if err != nil || !created {
		return nil, err
	}
	// A run queued at routing time was allowed to run then. The modes may flip
	// before the delivery is pushed, and the runtime would then hold it with no
	// decision coming. The approval recorded here releases it if it is held,
	// and is ignored if the runtime already runs it.
	if run.Status == StatusQueued {
		if err := enqueueDecision(ctx, q, run, StatusQueued); err != nil {
			return nil, err
		}
	}
	provider := unknownProvider
	if agent, err := q.GetAgent(ctx, c.AgentID); err == nil && agent.Provider != "" {
		provider = agent.Provider
	} else if err != nil {
		slog.WarnContext(ctx, "execution provider not read", "error", err)
	}
	return func(ctx context.Context) {
		s.metrics.started.Add(ctx, 1, metric.WithAttributes(attribute.String("provider", provider)))
	}, nil
}
