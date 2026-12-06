package tasks

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	auditlog "github.com/iykeevans/konduite/backend/internal/audit"
	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/events"
	"github.com/iykeevans/konduite/backend/internal/platform/db"
	"github.com/iykeevans/konduite/backend/internal/store"
)

const (
	actionCreated = "task.created"
	actionUpdated = "task.updated"
)

type postgresRepository struct {
	pool *pgxpool.Pool
}

// NewPostgresRepository returns a Repository backed by Postgres.
func NewPostgresRepository(pool *pgxpool.Pool) Repository {
	return postgresRepository{pool: pool}
}

func (r postgresRepository) Create(ctx context.Context, n NewTask) (Task, error) {
	var task Task
	err := db.WithTx(ctx, r.pool, func(ctx context.Context, tx pgx.Tx) error {
		q := store.New(tx)
		workspaceID, err := q.GetProjectWorkspace(ctx, n.ProjectID)
		if err != nil {
			return err
		}
		if err := checkConversation(ctx, q, workspaceID, n.ProjectID, n.ConversationID); err != nil {
			return err
		}
		if err := checkAssignee(ctx, q, n.ProjectID, n.Assignee); err != nil {
			return err
		}
		typ, id := assigneeColumns(n.Assignee)
		row, err := q.InsertTask(ctx, store.InsertTaskParams{
			WorkspaceID: workspaceID, ProjectID: n.ProjectID, ConversationID: n.ConversationID,
			Title: n.Title, Description: n.Description, Status: n.Status, CreatedBy: n.CreatorID,
			AssigneeType: typ, AssigneeID: id,
		})
		if err != nil {
			return err
		}
		task = fromRow(row)
		if err := audit(ctx, q, task, n.CreatorID, actionCreated, map[string]any{"project_id": task.ProjectID}); err != nil {
			return err
		}
		if _, err := events.Enqueue(ctx, q, CreatedEvent(task)); err != nil {
			return err
		}
		if task.Assignee == nil {
			return nil
		}
		_, err = events.Enqueue(ctx, q, AssignedEvent(task, n.CreatorID))
		return err
	})
	return task, translate(err)
}

func (r postgresRepository) Get(ctx context.Context, id uuid.UUID) (Task, error) {
	row, err := store.New(r.pool).GetTask(ctx, id)
	if err != nil {
		return Task{}, translate(err)
	}
	return fromRow(row), nil
}

func (r postgresRepository) List(ctx context.Context, f ListFilter) ([]Task, error) {
	p := store.ListProjectTasksParams{
		ProjectID:      f.ProjectID,
		AfterCreatedAt: time.Unix(0, 0).UTC(),
		RowLimit:       int32(min(f.Limit, 1000)), //nolint:gosec // bounded just above
		Status:         f.Status,
	}
	if f.After != nil {
		p.AfterCreatedAt, p.AfterID = f.After.CreatedAt, f.After.ID
	}
	if f.ConversationID != nil {
		p.ConversationID = *f.ConversationID
	}
	rows, err := store.New(r.pool).ListProjectTasks(ctx, p)
	if err != nil {
		return nil, err
	}
	out := make([]Task, len(rows))
	for i, row := range rows {
		out[i] = fromRow(row)
	}
	return out, nil
}

type change struct {
	From string `json:"from"`
	To   string `json:"to"`
}

func (r postgresRepository) Update(ctx context.Context, id, actorID uuid.UUID, in UpdateInput) (Task, error) {
	var task Task
	err := db.WithTx(ctx, r.pool, func(ctx context.Context, tx pgx.Tx) error {
		q := store.New(tx)
		row, err := q.LockTask(ctx, id)
		if err != nil {
			return err
		}
		cur := fromRow(row)
		next := cur
		var changed []string
		changes := map[string]change{}
		apply := func(field string, to *string, dst *string) {
			if to != nil && *to != *dst {
				changes[field] = change{From: *dst, To: *to}
				changed = append(changed, field)
				*dst = *to
			}
		}
		apply("title", in.Title, &next.Title)
		apply("description", in.Description, &next.Description)
		apply("status", in.Status, &next.Status)
		if in.ConversationID.Set && !sameID(in.ConversationID.ID, cur.ConversationID) {
			if err := checkConversation(ctx, q, cur.WorkspaceID, cur.ProjectID, in.ConversationID.ID); err != nil {
				return err
			}
			changes["conversation_id"] = change{From: idString(cur.ConversationID), To: idString(in.ConversationID.ID)}
			changed = append(changed, "conversation_id")
			next.ConversationID = in.ConversationID.ID
		}
		if in.Assignee.Set && !sameAssignee(in.Assignee.Value, cur.Assignee) {
			if err := checkAssignee(ctx, q, cur.ProjectID, in.Assignee.Value); err != nil {
				return err
			}
			changes["assignee"] = change{From: assigneeString(cur.Assignee), To: assigneeString(in.Assignee.Value)}
			changed = append(changed, "assignee")
			next.Assignee = in.Assignee.Value
		}
		if len(changed) == 0 {
			task = cur
			return nil
		}
		typ, aid := assigneeColumns(next.Assignee)
		row, err = q.UpdateTask(ctx, store.UpdateTaskParams{
			ID: id, Title: next.Title, Description: next.Description, Status: next.Status,
			ConversationID: next.ConversationID, AssigneeType: typ, AssigneeID: aid,
		})
		if err != nil {
			return err
		}
		task = fromRow(row)
		if err := audit(ctx, q, task, actorID, actionUpdated, map[string]any{"fields": changed}); err != nil {
			return err
		}
		if _, err := events.Enqueue(ctx, q, UpdatedEvent(task, changed)); err != nil {
			return err
		}
		if _, ok := changes["assignee"]; !ok || task.Assignee == nil {
			return nil
		}
		_, err = events.Enqueue(ctx, q, AssignedEvent(task, actorID))
		return err
	})
	return task, translate(err)
}

// checkConversation allows a conversation in the task's workspace that is
// either workspace-wide or in the task's own project.
func checkConversation(ctx context.Context, q *store.Queries, workspaceID, projectID uuid.UUID, conversationID *uuid.UUID) error {
	if conversationID == nil {
		return nil
	}
	c, err := q.GetConversation(ctx, *conversationID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrConversationInvalid
	}
	if err != nil {
		return err
	}
	if c.WorkspaceID != workspaceID || (c.ProjectID != nil && *c.ProjectID != projectID) {
		return ErrConversationInvalid
	}
	return nil
}

// checkAssignee allows a user who is a workspace owner or admin or has a
// project role, and an agent granted the project. Both are scoped to the
// project's own workspace by the queries.
func checkAssignee(ctx context.Context, q *store.Queries, projectID uuid.UUID, a *Assignee) error {
	if a == nil {
		return nil
	}
	var ok bool
	var err error
	switch a.Type {
	case AssigneeUser:
		roles := authz.ImplicitMaintainers()
		names := make([]string, len(roles))
		for i, role := range roles {
			names[i] = string(role)
		}
		ok, err = q.AssigneeUserCanWorkOnProject(ctx, store.AssigneeUserCanWorkOnProjectParams{
			UserID: a.ID, ProjectID: projectID, ImplicitRoles: names,
		})
	case AssigneeAgent:
		ok, err = q.AgentHasProjectAccess(ctx, store.AgentHasProjectAccessParams{AgentID: a.ID, ProjectID: projectID})
	}
	if err != nil {
		return err
	}
	if !ok {
		return ErrAssigneeInvalid
	}
	return nil
}

func assigneeColumns(a *Assignee) (*string, *uuid.UUID) {
	if a == nil {
		return nil, nil
	}
	return &a.Type, &a.ID
}

func sameAssignee(a, b *Assignee) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func assigneeString(a *Assignee) string {
	if a == nil {
		return ""
	}
	return a.Type + ":" + a.ID.String()
}

// audit attributes the write to an agent when the request's principal is that
// agent. The repository takes only the actor id, so the kind comes from the
// context the service was called with.
func audit(ctx context.Context, q *store.Queries, t Task, actorID uuid.UUID, action string, metadata any) error {
	actorType := auditlog.ActorUser
	if p, ok := auth.PrincipalFrom(ctx); ok && p.Kind == auth.KindAgent && p.ID == actorID {
		actorType = auditlog.ActorAgent
	}
	return auditlog.Write(ctx, q, auditlog.Entry{
		WorkspaceID: t.WorkspaceID, Actor: auditlog.Actor{Type: actorType, ID: actorID},
		Action: action, Resource: auditlog.Resource{Type: "task", ID: t.ID}, Metadata: metadata,
	})
}

func sameID(a, b *uuid.UUID) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func idString(id *uuid.UUID) string {
	if id == nil {
		return ""
	}
	return id.String()
}

func fromRow(row store.Task) Task {
	t := Task{
		ID: row.ID, WorkspaceID: row.WorkspaceID, ProjectID: row.ProjectID, ConversationID: row.ConversationID,
		Title: row.Title, Description: row.Description, Status: row.Status, CreatedBy: row.CreatedBy,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
	if row.AssigneeType != nil && row.AssigneeID != nil {
		t.Assignee = &Assignee{Type: *row.AssigneeType, ID: *row.AssigneeID}
	}
	return t
}

func translate(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}
