package conversations

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	auditlog "github.com/iykeevans/konduite/backend/internal/audit"
	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/platform/db"
	"github.com/iykeevans/konduite/backend/internal/store"
)

type postgresRepository struct {
	pool *pgxpool.Pool
}

// NewPostgresRepository returns a Repository backed by Postgres.
func NewPostgresRepository(pool *pgxpool.Pool) Repository {
	return postgresRepository{pool: pool}
}

func (r postgresRepository) Create(ctx context.Context, n NewConversation) (Conversation, error) {
	var c Conversation
	err := db.WithTx(ctx, r.pool, func(ctx context.Context, tx pgx.Tx) error {
		q := store.New(tx)
		if n.ProjectID != nil {
			// FOR KEY SHARE keeps the project from being deleted before commit.
			_, err := q.LockProjectInWorkspace(ctx, store.LockProjectInWorkspaceParams{ID: *n.ProjectID, WorkspaceID: n.WorkspaceID})
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrProjectNotFound
			}
			if err != nil {
				return err
			}
		}
		row, err := q.InsertConversation(ctx, store.InsertConversationParams{
			WorkspaceID: n.WorkspaceID, ProjectID: n.ProjectID, Title: n.Title, CreatedBy: n.CreatedBy,
		})
		if err != nil {
			return err
		}
		p, err := q.InsertConversationParticipant(ctx, store.InsertConversationParticipantParams{
			ConversationID: row.ID, ParticipantType: string(KindUser), ParticipantID: n.CreatedBy,
		})
		if err != nil {
			return err
		}
		meta := map[string]string{}
		if n.ProjectID != nil {
			meta["project_id"] = n.ProjectID.String()
		}
		if err := audit(ctx, q, n.Actor, row.WorkspaceID, row.ID, auditlog.ConversationCreated, meta); err != nil {
			return err
		}
		c = fromRow(row)
		c.Participants = []Participant{fromParticipantRow(p)}
		return nil
	})
	if err != nil {
		return Conversation{}, err
	}
	return c, nil
}

func (r postgresRepository) Get(ctx context.Context, id uuid.UUID) (Conversation, error) {
	q := store.New(r.pool)
	row, err := q.GetConversation(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Conversation{}, ErrNotFound
	}
	if err != nil {
		return Conversation{}, err
	}
	rows, err := q.ListConversationParticipants(ctx, id)
	if err != nil {
		return Conversation{}, err
	}
	c := fromRow(row)
	c.Participants = make([]Participant, 0, len(rows))
	for _, p := range rows {
		c.Participants = append(c.Participants, fromParticipantRow(p))
	}
	return c, nil
}

func (r postgresRepository) List(ctx context.Context, f ListFilter) ([]Conversation, error) {
	params := store.ListConversationsParams{WorkspaceID: f.WorkspaceID, ProjectID: f.ProjectID, ViewerID: f.ViewerID, RowLimit: int32(f.Limit)} //nolint:gosec // Limit is at most 101, set by the service.
	if f.After != nil {
		params.AfterCreatedAt = &f.After.CreatedAt
		params.AfterID = &f.After.ID
	}
	rows, err := store.New(r.pool).ListConversations(ctx, params)
	if err != nil {
		return nil, err
	}
	out := make([]Conversation, 0, len(rows))
	for _, row := range rows {
		out = append(out, fromRow(row))
	}
	return out, nil
}

func (r postgresRepository) AddParticipant(ctx context.Context, actor auth.Principal, conversationID, workspaceID uuid.UUID, kind ParticipantKind, id uuid.UUID) (Participant, bool, error) {
	var (
		out     Participant
		created bool
	)
	err := db.WithTx(ctx, r.pool, func(ctx context.Context, tx pgx.Tx) error {
		q := store.New(tx)
		var (
			inWorkspace = true
			err         error
		)
		switch kind {
		case KindAgent:
			inWorkspace, err = q.AgentInWorkspace(ctx, store.AgentInWorkspaceParams{ID: id, WorkspaceID: workspaceID})
		case KindRuntime:
			inWorkspace, err = q.RuntimeInWorkspace(ctx, store.RuntimeInWorkspaceParams{ID: id, WorkspaceID: workspaceID})
		}
		if err != nil {
			return err
		}
		if !inWorkspace {
			return ErrParticipantNotInWorkspace
		}
		row, err := q.AddConversationParticipant(ctx, store.AddConversationParticipantParams{
			ConversationID: conversationID, ParticipantType: string(kind), ParticipantID: id,
		})
		if err == nil {
			out, created = fromParticipantRow(row), true
			return audit(ctx, q, actor, workspaceID, conversationID, auditlog.ConversationParticipantAdded, participantMeta(kind, id))
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		row, err = q.GetConversationParticipant(ctx, store.GetConversationParticipantParams{
			ConversationID: conversationID, ParticipantType: string(kind), ParticipantID: id,
		})
		if err != nil {
			return err
		}
		out = fromParticipantRow(row)
		return nil
	})
	if err != nil {
		return Participant{}, false, err
	}
	return out, created, nil
}

func (r postgresRepository) RemoveParticipant(ctx context.Context, actor auth.Principal, conversationID, workspaceID uuid.UUID, kind ParticipantKind, id uuid.UUID) error {
	return db.WithTx(ctx, r.pool, func(ctx context.Context, tx pgx.Tx) error {
		q := store.New(tx)
		_, err := q.GetConversationParticipant(ctx, store.GetConversationParticipantParams{
			ConversationID: conversationID, ParticipantType: string(kind), ParticipantID: id,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := q.DeleteConversationParticipant(ctx, store.DeleteConversationParticipantParams{
			ConversationID: conversationID, ParticipantType: string(kind), ParticipantID: id,
		}); err != nil {
			return err
		}
		return audit(ctx, q, actor, workspaceID, conversationID, auditlog.ConversationParticipantRemoved, participantMeta(kind, id))
	})
}

func participantMeta(kind ParticipantKind, id uuid.UUID) map[string]string {
	return map[string]string{"participant_type": string(kind), "participant_id": id.String()}
}

func audit(ctx context.Context, q *store.Queries, actor auth.Principal, workspaceID, conversationID uuid.UUID, action string, meta map[string]string) error {
	return auditlog.Write(ctx, q, auditlog.Entry{
		WorkspaceID: workspaceID, Actor: auditlog.Actor{Type: string(actor.Kind), ID: actor.ID},
		Action: action, Resource: auditlog.Resource{Type: "conversation", ID: conversationID}, Metadata: meta,
	})
}

func fromRow(r store.Conversation) Conversation {
	return Conversation{
		ID: r.ID, WorkspaceID: r.WorkspaceID, ProjectID: r.ProjectID, Title: r.Title, CreatedBy: r.CreatedBy,
		LastSeq: r.LastSeq, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

func fromParticipantRow(p store.ConversationParticipant) Participant {
	return Participant{Kind: ParticipantKind(p.ParticipantType), ID: p.ParticipantID, JoinedAt: p.JoinedAt}
}
