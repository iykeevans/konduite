package runtimes

import (
	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/events"
)

// EventRevoked is the type of the event a revocation enqueues.
const EventRevoked = "runtime.revoked"

// RevokedSubject is the NATS subject runtime.revoked is published on. It sits
// under the runtime's own subject filter, so the gateway instance holding its
// connection hears it.
func RevokedSubject(runtimeID uuid.UUID) string {
	return "agenthub.rt." + runtimeID.String() + ".revoked"
}

// RevokedEvent builds the runtime.revoked event for r.
func RevokedEvent(r Revocation) events.Event {
	return events.Event{
		Type:        EventRevoked,
		Version:     1,
		WorkspaceID: r.WorkspaceID,
		AggregateID: r.RuntimeID,
		Data:        map[string]string{"runtime_id": r.RuntimeID.String()},
		Subject:     RevokedSubject(r.RuntimeID),
	}
}
