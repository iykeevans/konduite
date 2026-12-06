package integrations

import (
	"time"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/events"
	"github.com/iykeevans/konduite/packages/contracts"
)

// Status is how an installed integration is doing, as the API and
// notifications report it.
type Status string

// Integration statuses.
const (
	StatusHealthy  Status = "healthy"
	StatusDegraded Status = "degraded"
	StatusRevoked  Status = "revoked"
)

// ErrCodePostFailed is recorded when an inbound event could not become a
// message. Codes are fixed here; provider text never becomes one.
const ErrCodePostFailed = "post_failed"

// ErrCodeSendRefused is recorded when Slack permanently refused an outbound
// post because of how the integration is set up (channel gone, bot not in it,
// missing scope).
const ErrCodeSendRefused = "send_refused"

// Health is the recorded state of one integration. Status is derived from
// it; nothing stores the status itself.
type Health struct {
	RevokedAt     *time.Time
	LastEventAt   *time.Time
	LastErrorAt   *time.Time
	LastErrorCode string
}

// Status derives the state: revoked once the provider revoked the token,
// degraded while the last processing attempt failed, healthy otherwise.
func (h Health) Status() Status {
	switch {
	case h.RevokedAt != nil:
		return StatusRevoked
	case h.LastErrorAt != nil:
		return StatusDegraded
	default:
		return StatusHealthy
	}
}

// RecordEvent notes an accepted provider event at t. The two events Slack
// sends when the app loses its token revoke the integration.
func (h *Health) RecordEvent(t time.Time, eventType string) {
	if h.LastEventAt == nil || t.After(*h.LastEventAt) {
		h.LastEventAt = &t
	}
	if eventType == "tokens_revoked" || eventType == "app_uninstalled" {
		h.Revoke(t)
	}
}

// Revoke marks the token dead at t. An integration already revoked keeps its
// first revocation time.
func (h *Health) Revoke(t time.Time) {
	if h.RevokedAt == nil {
		h.RevokedAt = &t
	}
}

// RecordFailure notes a processing attempt that failed at t with a fixed code.
func (h *Health) RecordFailure(t time.Time, code string) {
	h.LastErrorAt = &t
	h.LastErrorCode = code
}

// RecordSuccess clears a processing failure. A revocation is not cleared
// here: only a reinstall does that.
func (h *Health) RecordSuccess() {
	h.LastErrorAt = nil
	h.LastErrorCode = ""
}

// HealthChangedEvent is integration.health_changed for a status transition.
// It carries ids and the new status only.
func HealthChangedEvent(workspaceID, integrationID uuid.UUID, status Status) events.Event {
	return events.Event{
		Type:        "integration.health_changed",
		Version:     1,
		WorkspaceID: workspaceID,
		AggregateID: integrationID,
		Data: contracts.IntegrationHealthChanged{
			IntegrationID: integrationID.String(),
			WorkspaceID:   workspaceID.String(),
			Status:        contracts.IntegrationHealthChangedStatus(status),
		},
	}
}
