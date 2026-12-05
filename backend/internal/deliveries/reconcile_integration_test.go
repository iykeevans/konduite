//go:build integration

package deliveries_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/conversations"
	"github.com/iykeevans/konduite/backend/internal/deliveries"
	"github.com/iykeevans/konduite/packages/contracts"
)

func TestReconcileAcksOnlyTheRuntimesOwnInFlightFrames(t *testing.T) {
	w := setup(t)
	msg := w.routed(conversations.KindUser, w.alice)

	rt1, rt2 := chanConn{make(chan contracts.Frame, 4)}, chanConn{make(chan contracts.Frame, 4)}
	p := deliveries.NewPusher(w.pool, nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	deliveries.Attach(ctx, p, w.rt1, rt1)
	deliveries.Attach(ctx, p, w.rt2, rt2)
	id1 := uuid.MustParse(w.frameFor(rt1).ID)
	_ = w.frameFor(rt2)

	rec := deliveries.NewAcknowledger(w.pool)

	if n, err := rec.ReconcileInFlight(t.Context(), w.rt2, []uuid.UUID{id1}); err != nil || n != 0 {
		t.Fatalf("runtime 2 reconciling runtime 1's frame = %d, %v; want 0, nil", n, err)
	}
	unknown := uuid.New()
	if n, err := rec.ReconcileInFlight(t.Context(), w.rt1, []uuid.UUID{id1, unknown}); err != nil || n != 2 {
		t.Fatalf("ReconcileInFlight = %d, %v; want 2 (both deliveries of frame 1), nil", n, err)
	}
	if n, err := rec.ReconcileInFlight(t.Context(), w.rt1, []uuid.UUID{id1}); err != nil || n != 0 {
		t.Fatalf("repeat ReconcileInFlight = %d, %v; want 0, nil", n, err)
	}
	if got := w.outboxCount("message.acknowledged"); got != 2 {
		t.Fatalf("message.acknowledged rows = %d, want 2, one per changed delivery", got)
	}

	for _, r := range w.deliveries(msg) {
		switch {
		case r.RuntimeID == nil:
			if r.Status != "pending" {
				t.Errorf("user delivery status = %s, want pending", r.Status)
			}
		case *r.RuntimeID == w.rt1 && r.Status != "acknowledged":
			t.Errorf("runtime 1 delivery %s = %s, want acknowledged", r.ID, r.Status)
		case *r.RuntimeID == w.rt2 && r.Status != "sent":
			t.Errorf("runtime 2 delivery %s = %s, want still sent, its frame was never reported", r.ID, r.Status)
		}
	}
}
