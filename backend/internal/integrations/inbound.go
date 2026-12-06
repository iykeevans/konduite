package integrations

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iykeevans/konduite/backend/internal/events"
	"github.com/iykeevans/konduite/backend/internal/platform/db"
	"github.com/iykeevans/konduite/backend/internal/store"
	"github.com/iykeevans/konduite/packages/contracts"
)

// Team is the installation a provider team resolves to.
type Team struct {
	IntegrationID uuid.UUID
	WorkspaceID   uuid.UUID
	Revoked       bool
}

// NewInboundEvent is a verified provider event to store. Payload is the
// provider's JSON without its verification token.
type NewInboundEvent struct {
	Team
	Provider        string
	ExternalEventID string
	EventType       string
	Payload         []byte
}

// InboundStore is what the Events API endpoint needs from storage.
type InboundStore interface {
	// WorkspaceForTeam returns the installation of the provider's team, or
	// ErrNotFound.
	WorkspaceForTeam(ctx context.Context, provider, teamID string) (Team, error)
	// RecordEvent stores e and enqueues integration.event_received in one
	// transaction. It reports false, and enqueues nothing, when the provider
	// already delivered an event with that id.
	RecordEvent(ctx context.Context, e NewInboundEvent) (bool, error)
}

type postgresInbound struct {
	pool *pgxpool.Pool
}

// NewPostgresInbound returns an InboundStore backed by Postgres.
func NewPostgresInbound(pool *pgxpool.Pool) InboundStore {
	return postgresInbound{pool: pool}
}

func (s postgresInbound) WorkspaceForTeam(ctx context.Context, provider, teamID string) (Team, error) {
	row, err := store.New(s.pool).GetIntegrationByExternal(ctx, store.GetIntegrationByExternalParams{Provider: provider, ExternalID: teamID})
	if errors.Is(err, pgx.ErrNoRows) {
		return Team{}, ErrNotFound
	}
	if err != nil {
		return Team{}, err
	}
	return Team{IntegrationID: row.ID, WorkspaceID: row.WorkspaceID, Revoked: row.Revoked}, nil
}

func (s postgresInbound) RecordEvent(ctx context.Context, e NewInboundEvent) (bool, error) {
	inserted := false
	err := db.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		q := store.New(tx)
		id, err := q.InsertInboundEvent(ctx, store.InsertInboundEventParams{
			Provider: e.Provider, ExternalEventID: e.ExternalEventID, WorkspaceID: e.WorkspaceID,
			IntegrationID: e.IntegrationID, EventType: e.EventType, Payload: e.Payload,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		inserted = true
		at := time.Now().UTC()
		if err := updateHealth(ctx, q, e.IntegrationID, func(h *Health) { h.RecordEvent(at, e.EventType) }); err != nil {
			return err
		}
		_, err = events.Enqueue(ctx, q, EventReceivedEvent(id, e))
		return err
	})
	return inserted && err == nil, err
}

// EventReceivedEvent is the integration.event_received event for a stored
// inbound event. It carries ids and the validated event type, never the
// payload: consumers read the inbound_events row, so untrusted provider text
// stays off the bus.
func EventReceivedEvent(inboundID uuid.UUID, e NewInboundEvent) events.Event {
	return events.Event{
		Type:        "integration.event_received",
		Version:     1,
		WorkspaceID: e.WorkspaceID,
		AggregateID: inboundID,
		Data: contracts.IntegrationEventReceived{
			InboundEventID: inboundID.String(),
			IntegrationID:  e.IntegrationID.String(),
			Provider:       contracts.IntegrationEventReceivedProvider(e.Provider),
			EventType:      e.EventType,
		},
	}
}
