package integrations

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	auditlog "github.com/iykeevans/konduite/backend/internal/audit"
	"github.com/iykeevans/konduite/backend/internal/platform/db"
	"github.com/iykeevans/konduite/backend/internal/store"
)

const (
	actionMappingCreated = "integration.mapping_created"
	actionMappingUpdated = "integration.mapping_updated"
	actionMappingDeleted = "integration.mapping_deleted"

	conversationConstraint = "integration_mappings_conversation_fk"
	memberConstraint       = "integration_mappings_member_fk"
)

func (r postgresRepository) CreateMapping(ctx context.Context, n NewMapping) (Mapping, error) {
	var out Mapping
	err := db.WithTx(ctx, r.pool, func(ctx context.Context, tx pgx.Tx) error {
		q := store.New(tx)
		params := store.InsertIntegrationMappingParams{
			IntegrationID: n.IntegrationID, WorkspaceID: n.WorkspaceID, Kind: string(n.Kind), ExternalID: n.ExternalID,
			ConversationID: n.ConversationID, UserID: n.UserID, CreatedBy: n.CreatedBy,
		}
		if n.Mode != "" {
			mode := string(n.Mode)
			params.Mode = &mode
		}
		row, err := q.InsertIntegrationMapping(ctx, params)
		if err != nil {
			return translateMapping(err)
		}
		out = mappingFromRow(row)
		return auditMapping(ctx, q, row, n.CreatedBy, actionMappingCreated, map[string]any{
			"integration_id": row.IntegrationID, "kind": row.Kind, "external_id": row.ExternalID,
			"conversation_id": row.ConversationID, "user_id": row.UserID, "mode": row.Mode,
		})
	})
	return out, err
}

func (r postgresRepository) ListMappings(ctx context.Context, integrationID uuid.UUID) ([]Mapping, error) {
	rows, err := store.New(r.pool).ListIntegrationMappings(ctx, integrationID)
	if err != nil {
		return nil, err
	}
	out := make([]Mapping, len(rows))
	for i, row := range rows {
		out[i] = mappingFromRow(row)
	}
	return out, nil
}

func (r postgresRepository) UpdateMappingMode(ctx context.Context, integrationID, id uuid.UUID, mode Mode, actorID uuid.UUID) (Mapping, error) {
	var out Mapping
	err := db.WithTx(ctx, r.pool, func(ctx context.Context, tx pgx.Tx) error {
		q := store.New(tx)
		cur, err := q.GetIntegrationMapping(ctx, store.GetIntegrationMappingParams{ID: id, IntegrationID: integrationID})
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && cur.Kind != string(KindChannel)) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if cur.Mode != nil && *cur.Mode == string(mode) {
			out = mappingFromRow(cur)
			return nil
		}
		next := string(mode)
		row, err := q.UpdateIntegrationMappingMode(ctx, store.UpdateIntegrationMappingModeParams{Mode: &next, ID: id, IntegrationID: integrationID})
		if err != nil {
			return err
		}
		out = mappingFromRow(row)
		return auditMapping(ctx, q, row, actorID, actionMappingUpdated, map[string]any{
			"integration_id": row.IntegrationID,
			"changes":        map[string]any{"mode": map[string]any{"from": cur.Mode, "to": next}},
		})
	})
	return out, err
}

func (r postgresRepository) DeleteMapping(ctx context.Context, integrationID, id, actorID uuid.UUID) error {
	return db.WithTx(ctx, r.pool, func(ctx context.Context, tx pgx.Tx) error {
		q := store.New(tx)
		row, err := q.DeleteIntegrationMapping(ctx, store.DeleteIntegrationMappingParams{ID: id, IntegrationID: integrationID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return auditMapping(ctx, q, row, actorID, actionMappingDeleted, map[string]any{
			"integration_id": row.IntegrationID, "kind": row.Kind, "external_id": row.ExternalID,
		})
	})
}

func auditMapping(ctx context.Context, q *store.Queries, m store.IntegrationMapping, actorID uuid.UUID, action string, metadata any) error {
	return auditlog.Write(ctx, q, auditlog.Entry{
		WorkspaceID: m.WorkspaceID, Actor: auditlog.Actor{Type: auditlog.ActorUser, ID: actorID},
		Action: action, Resource: auditlog.Resource{Type: "integration_mapping", ID: m.ID}, Metadata: metadata,
	})
}

func translateMapping(err error) error {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return err
	}
	switch {
	case pgErr.Code == "23505":
		return ErrMappingExists
	case pgErr.Code == "23503" && pgErr.ConstraintName == conversationConstraint:
		return ErrConversationNotInWorkspace
	case pgErr.Code == "23503" && pgErr.ConstraintName == memberConstraint:
		return ErrMemberNotInWorkspace
	}
	return err
}

func mappingFromRow(row store.IntegrationMapping) Mapping {
	m := Mapping{
		ID: row.ID, IntegrationID: row.IntegrationID, WorkspaceID: row.WorkspaceID, Kind: MappingKind(row.Kind),
		ExternalID: row.ExternalID, ConversationID: row.ConversationID, UserID: row.UserID,
		CreatedBy: row.CreatedBy, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
	if row.Mode != nil {
		m.Mode = Mode(*row.Mode)
	}
	return m
}
