// Package deadletters lets platform admins inspect and replay events that
// consumers gave up on (the AGENTHUB_DLQ stream).
package deadletters

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
	"github.com/iykeevans/konduite/backend/internal/platform/nats"
)

// Store reads and replays DLQ entries. *nats.Client satisfies it.
type Store interface {
	DeadLetters(ctx context.Context, after uint64, limit int) ([]nats.DeadLetter, error)
	ReplayDeadLetter(ctx context.Context, seq uint64) (nats.DeadLetter, error)
}

// Gate decides who is a platform admin. admin.Allowlist satisfies it.
type Gate interface {
	Check(p auth.Principal) error
}

// Recorder writes the audit row for a replay.
type Recorder interface {
	RecordReplay(ctx context.Context, actor auth.Principal, dl nats.DeadLetter) error
}

// Service applies the admin gate in front of the DLQ.
type Service struct {
	store    Store
	gate     Gate
	recorder Recorder
}

// NewService returns a Service over store, allowing only callers gate
// passes and recording each replay through recorder.
func NewService(store Store, gate Gate, recorder Recorder) *Service {
	return &Service{store: store, gate: gate, recorder: recorder}
}

// Page is one page of entries. Next is the cursor sequence for the
// following page, or 0 on the last one.
type Page struct {
	Items []nats.DeadLetter
	Next  uint64
}

// List returns up to limit entries after sequence after, oldest first.
func (s *Service) List(ctx context.Context, p auth.Principal, after uint64, limit int) (Page, error) {
	if err := s.gate.Check(p); err != nil {
		return Page{}, err
	}
	items, err := s.store.DeadLetters(ctx, after, limit+1)
	if err != nil {
		return Page{}, err
	}
	var next uint64
	if len(items) > limit {
		items = items[:limit]
		next = items[limit-1].Seq
	}
	return Page{Items: items, Next: next}, nil
}

// Replay republishes entry seq to its original subject and removes it.
func (s *Service) Replay(ctx context.Context, p auth.Principal, seq uint64) error {
	if err := s.gate.Check(p); err != nil {
		return err
	}
	dl, err := s.store.ReplayDeadLetter(ctx, seq)
	switch {
	case errors.Is(err, nats.ErrDeadLetterNotFound):
		return errs.NotFound("dead letter not found")
	case errors.Is(err, nats.ErrNotReplayable):
		return errs.Conflict("dead letter has no original subject to replay to")
	case err != nil && dl.Seq == 0: // a non-zero Seq with an error means the republish happened
		return err
	}
	// The republish cannot be undone, so a failed audit write leaves a replay
	// with no row. Say so loudly instead of hiding it.
	if aerr := s.recorder.RecordReplay(ctx, p, dl); aerr != nil {
		slog.ErrorContext(ctx, "dead letter replayed but audit row not written",
			"seq", seq, "subject", dl.Subject, "event_id", dl.EventID, "admin_id", p.ID, "error", aerr)
		return fmt.Errorf("dead letter %d replayed but the audit row was not written: %w", seq, aerr)
	}
	return err
}
