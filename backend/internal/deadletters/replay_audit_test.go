package deadletters_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
	"github.com/iykeevans/konduite/backend/internal/platform/nats"
)

func TestReplayRecordsWhoReplayedWhat(t *testing.T) {
	store := &fakeStore{entries: []nats.DeadLetter{{Seq: 4, Subject: "agenthub.message.created", EventID: "evt-4"}}}
	rec := &fakeRecorder{}
	svc := newServiceWith(store, rec)

	if err := svc.Replay(t.Context(), adminUser, 4); err != nil {
		t.Fatal(err)
	}
	if len(rec.entries) != 1 || rec.entries[0].Seq != 4 || rec.entries[0].EventID != "evt-4" || rec.actors[0].ID != adminUser.ID {
		t.Errorf("recorded %+v by %+v, want seq 4 by the admin", rec.entries, rec.actors)
	}
}

func TestReplayWritesNoRowWhenNothingWasReplayed(t *testing.T) {
	rec := &fakeRecorder{}
	svc := newServiceWith(&fakeStore{entries: entries(1)}, rec)
	other := auth.Principal{Kind: auth.KindUser, ID: uuid.New()}

	_ = svc.Replay(t.Context(), other, 1)
	_ = svc.Replay(t.Context(), adminUser, 9)
	if len(rec.entries) != 0 {
		t.Errorf("recorded %+v for a denied or missing replay", rec.entries)
	}
}

func TestReplayReportsAnAuditFailureAfterRepublishing(t *testing.T) {
	store := &fakeStore{entries: entries(1)}
	svc := newServiceWith(store, &fakeRecorder{err: errors.New("db down")})

	err := svc.Replay(t.Context(), adminUser, 1)
	if err == nil {
		t.Fatal("audit write failed: want an error")
	}
	if _, ok := errs.As(err); ok {
		t.Errorf("audit failure became a domain error %v, want an internal error", err)
	}
	if len(store.replayed) != 1 {
		t.Errorf("replayed = %v, want the republish to have happened first", store.replayed)
	}
}
