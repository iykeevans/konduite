package notifications

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/platform/nats"
	"github.com/iykeevans/konduite/backend/internal/store"
	"github.com/iykeevans/konduite/packages/contracts"
)

// KindIntegrationHealth is the notification kind for an installed integration
// that became degraded or revoked.
const KindIntegrationHealth = "integration_health"

// resolveIntegrationHealthChanged tells the workspace's owners and admins when
// an integration becomes degraded or revoked. A return to healthy notifies
// nobody. The payload carries ids and the status only.
func resolveIntegrationHealthChanged(ctx context.Context, q *store.Queries, env contracts.Envelope) ([]Draft, error) {
	var ev contracts.IntegrationHealthChanged
	if err := json.Unmarshal(env.Data, &ev); err != nil {
		return nil, nats.Permanent(fmt.Errorf("decode integration.health_changed: %w", err))
	}
	integrationID, err := uuid.Parse(ev.IntegrationID)
	if err != nil {
		return nil, nats.Permanent(fmt.Errorf("integration id: %w", err))
	}
	workspaceID, err := uuid.Parse(ev.WorkspaceID)
	if err != nil {
		return nil, nats.Permanent(fmt.Errorf("workspace id: %w", err))
	}
	if ev.Status == contracts.IntegrationHealthChangedStatusHealthy {
		return nil, nil
	}
	managers, err := q.ListWorkspaceManagers(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("list workspace managers: %w", err)
	}
	drafts := make([]Draft, 0, len(managers))
	for _, userID := range managers {
		drafts = append(drafts, Draft{UserID: userID, Kind: KindIntegrationHealth, ResourceType: "integration", ResourceID: integrationID})
	}
	return drafts, nil
}
