package projectagents

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/events"
	"github.com/iykeevans/konduite/backend/internal/platform/db"
	"github.com/iykeevans/konduite/backend/internal/store"
)

const (
	actionGranted        = "project.agent_granted"
	actionPermsChanged   = "project.agent_permissions_changed"
	actionRevoked        = "project.agent_revoked"
	maxRows              = 1000
	auditResourceProject = "project"
)

type postgresRepository struct {
	pool *pgxpool.Pool
}

// NewPostgresRepository returns a Repository backed by Postgres.
func NewPostgresRepository(pool *pgxpool.Pool) Repository {
	return postgresRepository{pool: pool}
}

func (r postgresRepository) List(ctx context.Context, projectID uuid.UUID, after Cursor, limit int) ([]Grant, error) {
	rows, err := store.New(r.pool).ListProjectAgentGrants(ctx, store.ListProjectAgentGrantsParams{
		ProjectID: projectID, AfterGrantedAt: after.GrantedAt, AfterAgentID: after.AgentID,
		RowLimit: int32(min(limit, maxRows)), //nolint:gosec // bounded by maxRows
	})
	if err != nil {
		return nil, err
	}
	out := make([]Grant, len(rows))
	for i, row := range rows {
		out[i] = Grant{
			AgentID: row.AgentID, ProjectID: row.ProjectID, WorkspaceID: row.WorkspaceID,
			RuntimeID: row.RuntimeID, Provider: row.Provider, Name: row.Name, DisplayName: deref(row.DisplayName),
			Permissions: actions(row.Permissions), GrantedBy: row.GrantedBy, GrantedAt: row.GrantedAt, UpdatedAt: row.UpdatedAt,
		}
	}
	return out, nil
}

// lockAgent returns the project's workspace and the agent's identity, with
// the agent row locked.
func lockAgent(ctx context.Context, q *store.Queries, projectID, agentID uuid.UUID) (uuid.UUID, store.GetAgentIdentityRow, error) {
	project, err := q.GetProject(ctx, projectID)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, store.GetAgentIdentityRow{}, ErrProjectNotFound
	}
	if err != nil {
		return uuid.Nil, store.GetAgentIdentityRow{}, err
	}
	agent, err := q.LockAgent(ctx, agentID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && agent.WorkspaceID != project.WorkspaceID) {
		return uuid.Nil, store.GetAgentIdentityRow{}, ErrAgentNotFound
	}
	if err != nil {
		return uuid.Nil, store.GetAgentIdentityRow{}, err
	}
	ident, err := q.GetAgentIdentity(ctx, store.GetAgentIdentityParams{ID: agentID, WorkspaceID: project.WorkspaceID})
	if err != nil {
		return uuid.Nil, store.GetAgentIdentityRow{}, err
	}
	return project.WorkspaceID, ident, nil
}

func (r postgresRepository) Put(ctx context.Context, c Change) (Grant, bool, error) {
	var (
		out     Grant
		created bool
	)
	err := db.WithTx(ctx, r.pool, func(ctx context.Context, tx pgx.Tx) error {
		q := store.New(tx)
		ws, ident, err := lockAgent(ctx, q, c.ProjectID, c.AgentID)
		if err != nil {
			return err
		}
		out = Grant{
			AgentID: c.AgentID, ProjectID: c.ProjectID, WorkspaceID: ws, RuntimeID: ident.RuntimeID,
			Provider: ident.Provider, Name: ident.Name, DisplayName: deref(ident.DisplayName), Permissions: c.Permissions,
		}
		perms := names(c.Permissions)

		current, err := q.LockAgentGrant(ctx, store.LockAgentGrantParams{AgentID: c.AgentID, ProjectID: c.ProjectID})
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			row, err := q.InsertAgentGrant(ctx, store.InsertAgentGrantParams{
				AgentID: c.AgentID, ProjectID: c.ProjectID, WorkspaceID: ws, GrantedBy: c.ActorID, Permissions: perms,
			})
			if err != nil {
				return err
			}
			out.GrantedBy, out.GrantedAt, out.UpdatedAt = c.ActorID, row.GrantedAt, row.UpdatedAt
			created = true
			if err := audit(ctx, q, ws, c, actionGranted, map[string]any{"agent_id": c.AgentID, "permissions": perms}); err != nil {
				return err
			}
		case err != nil:
			return err
		default:
			out.GrantedBy, out.GrantedAt, out.UpdatedAt = current.GrantedBy, current.GrantedAt, current.UpdatedAt
			if slices.Equal(sorted(current.Permissions), perms) {
				return nil
			}
			row, err := q.UpdateAgentGrantPermissions(ctx, store.UpdateAgentGrantPermissionsParams{
				AgentID: c.AgentID, ProjectID: c.ProjectID, Permissions: perms,
			})
			if err != nil {
				return err
			}
			out.UpdatedAt = row.UpdatedAt
			if err := audit(ctx, q, ws, c, actionPermsChanged,
				map[string]any{"agent_id": c.AgentID, "from": sorted(current.Permissions), "to": perms}); err != nil {
				return err
			}
		}
		_, err = events.Enqueue(ctx, q, GrantedEvent(out, c.ActorID))
		return err
	})
	return out, created, err
}

func (r postgresRepository) Revoke(ctx context.Context, c Change) error {
	return db.WithTx(ctx, r.pool, func(ctx context.Context, tx pgx.Tx) error {
		q := store.New(tx)
		ws, _, err := lockAgent(ctx, q, c.ProjectID, c.AgentID)
		if err != nil {
			return err
		}
		perms, err := q.DeleteAgentGrant(ctx, store.DeleteAgentGrantParams{AgentID: c.AgentID, ProjectID: c.ProjectID})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := audit(ctx, q, ws, c, actionRevoked, map[string]any{"agent_id": c.AgentID, "permissions": sorted(perms)}); err != nil {
			return err
		}
		_, err = events.Enqueue(ctx, q, RevokedEvent(ws, c.ProjectID, c.AgentID, c.ActorID))
		return err
	})
}

func (r postgresRepository) RuntimeOwner(ctx context.Context, projectID, agentID uuid.UUID) (uuid.UUID, error) {
	q := store.New(r.pool)
	project, err := q.GetProject(ctx, projectID)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, ErrProjectNotFound
	}
	if err != nil {
		return uuid.Nil, err
	}
	ident, err := q.GetAgentIdentity(ctx, store.GetAgentIdentityParams{ID: agentID, WorkspaceID: project.WorkspaceID})
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, ErrAgentNotFound
	}
	if err != nil {
		return uuid.Nil, err
	}
	return ident.RuntimeOwnerID, nil
}

func audit(ctx context.Context, q *store.Queries, workspaceID uuid.UUID, c Change, action string, metadata any) error {
	meta, err := json.Marshal(metadata)
	if err != nil {
		return err
	}
	return q.InsertAuditLog(ctx, store.InsertAuditLogParams{
		WorkspaceID:  &workspaceID,
		ActorType:    "user",
		ActorID:      &c.ActorID,
		Action:       action,
		ResourceType: auditResourceProject,
		ResourceID:   &c.ProjectID,
		Metadata:     meta,
	})
}

func names(in []authz.Action) []string {
	out := make([]string, len(in))
	for i, a := range in {
		out[i] = string(a)
	}
	return out
}

func actions(in []string) []authz.Action {
	out := make([]authz.Action, len(in))
	for i, s := range in {
		out[i] = authz.Action(s)
	}
	slices.Sort(out)
	return out
}

func sorted(in []string) []string {
	out := slices.Clone(in)
	slices.Sort(out)
	return out
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
