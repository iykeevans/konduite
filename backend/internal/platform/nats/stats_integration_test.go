//go:build integration

package nats_test

import (
	"context"
	"testing"

	"github.com/nats-io/nats.go/jetstream"

	"github.com/iykeevans/konduite/backend/internal/platform/nats"
)

func TestStatsReportBacklogAndDLQDepth(t *testing.T) {
	srv := ensured(t)
	// A consumer whose handler never runs leaves the event pending.
	if _, err := srv.Client.Consumer(t.Context(), jetstream.ConsumerConfig{Durable: "lagging", FilterSubjects: []string{"agenthub.message.>"}}); err != nil {
		t.Fatal(err)
	}
	if err := srv.Client.Publish(t.Context(), "agenthub.message.created", "evt-lag", []byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := srv.Client.Publish(t.Context(), "dlq.agenthub.message.created", "dlq-1", []byte("x")); err != nil {
		t.Fatal(err)
	}

	stats, err := srv.Client.ConsumerStats(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, s := range stats {
		if s.Consumer == "lagging" {
			found = true
			if s.Stream != nats.Stream || s.NumPending != 1 {
				t.Errorf("lagging = %+v, want 1 pending on %s", s, nats.Stream)
			}
		}
	}
	if !found {
		t.Fatalf("lagging consumer missing from %+v", stats)
	}
	if n, err := srv.Client.DLQDepth(context.Background()); err != nil || n != 1 {
		t.Errorf("DLQDepth = %d, %v, want 1", n, err)
	}
}
