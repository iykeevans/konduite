package deadletters

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iykeevans/konduite/backend/internal/audit"
	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/platform/db"
	"github.com/iykeevans/konduite/backend/internal/platform/nats"
	"github.com/iykeevans/konduite/backend/internal/store"
)

// PostgresRecorder writes replays to the audit log as platform-scope rows.
type PostgresRecorder struct {
	pool *pgxpool.Pool
}

// NewPostgresRecorder returns a Recorder backed by pool.
func NewPostgresRecorder(pool *pgxpool.Pool) *PostgresRecorder {
	return &PostgresRecorder{pool: pool}
}

// RecordReplay writes a deadletter.replayed row. Metadata is the sequence
// and routing ids only, never the payload.
func (r *PostgresRecorder) RecordReplay(ctx context.Context, actor auth.Principal, dl nats.DeadLetter) error {
	return db.WithTx(ctx, r.pool, func(ctx context.Context, tx pgx.Tx) error {
		return audit.WritePlatform(ctx, store.New(tx), audit.Entry{
			Actor:    audit.Actor{Type: audit.ActorUser, ID: actor.ID},
			Action:   audit.DeadLetterReplayed,
			Resource: audit.Resource{Type: "dead_letter"},
			Metadata: map[string]any{"seq": dl.Seq, "subject": dl.Subject, "event_id": dl.EventID, "consumer": dl.Consumer},
		})
	})
}
