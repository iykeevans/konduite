//go:build integration

package deliveries_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/iykeevans/konduite/backend/internal/conversations"
	"github.com/iykeevans/konduite/backend/internal/deliveries"
	"github.com/iykeevans/konduite/backend/internal/store"
	"github.com/iykeevans/konduite/packages/contracts"
)

var sweepCfg = deliveries.SweepConfig{
	Interval: time.Hour, AckTimeout: 30 * time.Second, MaxAttempts: 5, PendingTTL: 7 * 24 * time.Hour, BatchSize: 200,
}

func (w *world) deliveryTo(msg, recipient uuid.UUID) store.MessageDelivery {
	w.t.Helper()
	for _, d := range w.deliveries(msg) {
		if d.RecipientID == recipient {
			return d
		}
	}
	w.t.Fatalf("no delivery to %s", recipient)
	return store.MessageDelivery{}
}

type aging struct {
	status   string
	attempts int
	sentAgo  string
	madeAgo  string
}

// age rewrites a delivery's state and timestamps on the database clock, so
// no test waits for time to pass.
func (w *world) age(id uuid.UUID, a aging) {
	w.t.Helper()
	var sent any
	if a.sentAgo != "" {
		sent = a.sentAgo
	}
	if _, err := w.pool.Exec(w.t.Context(), `
		UPDATE message_deliveries
		SET status = $2, attempts = $3,
		    last_sent_at = CASE WHEN $4::text IS NULL THEN NULL ELSE now() - $4::interval END,
		    sent_at = CASE WHEN $4::text IS NULL THEN NULL ELSE now() - $4::interval END,
		    frame_id = CASE WHEN $4::text IS NULL THEN NULL ELSE gen_random_uuid() END,
		    created_at = now() - $5::interval
		WHERE id = $1`, id, a.status, a.attempts, sent, a.madeAgo); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) wakeUpSubjects() []string {
	w.t.Helper()
	rows, err := w.pool.Query(w.t.Context(), `SELECT subject FROM outbox_events WHERE event_type = 'runtime.deliver' ORDER BY created_at, id`)
	if err != nil {
		w.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			w.t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

func TestSweepOnceDecisionTable(t *testing.T) {
	tests := []struct {
		name       string
		row        aging
		wantStatus string
		wantReason string
		wantWake   bool
		wantFailed bool
	}{
		{name: "sent 29s ago is left alone", row: aging{"sent", 1, "29 seconds", "1 minute"}, wantStatus: "sent"},
		{name: "sent 31s ago is retried", row: aging{"sent", 1, "31 seconds", "1 minute"}, wantStatus: "pending", wantWake: true},
		{name: "sent at the attempt limit fails", row: aging{"sent", 5, "31 seconds", "1 minute"}, wantStatus: "failed", wantReason: "max_attempts", wantFailed: true},
		{name: "pending for 8 days expires", row: aging{"pending", 0, "", "8 days"}, wantStatus: "failed", wantReason: "expired", wantFailed: true},
		{name: "pending for 6 days waits", row: aging{"pending", 0, "", "6 days"}, wantStatus: "pending"},
		{name: "a requeued row ages from its last push, not its creation", row: aging{"pending", 2, "1 minute", "8 days"}, wantStatus: "pending"},
		{name: "acknowledged is never touched", row: aging{"acknowledged", 1, "1 hour", "8 days"}, wantStatus: "acknowledged"},
		{name: "failed is never touched", row: aging{"failed", 5, "1 hour", "8 days"}, wantStatus: "failed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := setup(t)
			msg := w.routed(conversations.KindUser, w.alice)
			target := w.deliveryTo(msg, w.rt2)
			w.age(target.ID, tt.row)
			wakeBefore, failedBefore := w.wakeUpRows(), w.outboxCount("message.delivery_failed")

			res, err := deliveries.NewSweeper(w.pool, sweepCfg, nil).SweepOnce(t.Context())
			if err != nil {
				t.Fatal(err)
			}

			got := w.deliveryTo(msg, w.rt2)
			if got.Status != tt.wantStatus {
				t.Errorf("status = %s, want %s", got.Status, tt.wantStatus)
			}
			reason := ""
			if got.FailureReason != nil {
				reason = *got.FailureReason
			}
			if tt.wantReason != "" {
				if reason != tt.wantReason || got.FailedAt == nil {
					t.Errorf("failure = %q at %v, want %q with a failed_at", reason, got.FailedAt, tt.wantReason)
				}
			}
			if wakes := w.wakeUpRows() - wakeBefore; (wakes == 1) != tt.wantWake || wakes > 1 {
				t.Errorf("new wake-ups = %d, want %v", wakes, tt.wantWake)
			}
			if tt.wantWake {
				subjects := w.wakeUpSubjects()
				if last := subjects[len(subjects)-1]; last != deliveries.NotifySubject(w.rt2) {
					t.Errorf("wake-up subject = %s, want %s", last, deliveries.NotifySubject(w.rt2))
				}
				if got.FrameID == nil || *got.FrameID == uuid.Nil {
					t.Error("a requeued row lost its frame id")
				}
			}
			if failed := w.outboxCount("message.delivery_failed") - failedBefore; (failed == 1) != tt.wantFailed || failed > 1 {
				t.Errorf("message.delivery_failed rows = %d, want %v", failed, tt.wantFailed)
			}
			if res.Failed != btoi(tt.wantFailed) || res.Requeued != btoi(tt.wantWake) {
				t.Errorf("result = %+v", res)
			}
		})
	}
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

func TestSweepOnceIgnoresUserRows(t *testing.T) {
	w := setup(t)
	msg := w.routed(conversations.KindUser, w.alice)
	user := w.deliveryTo(msg, w.bob)
	if user.RuntimeID != nil {
		t.Fatal("test setup: bob's delivery has a runtime")
	}
	if _, err := w.pool.Exec(t.Context(), `UPDATE message_deliveries SET created_at = now() - interval '30 days' WHERE id = $1`, user.ID); err != nil {
		t.Fatal(err)
	}
	res, err := deliveries.NewSweeper(w.pool, sweepCfg, nil).SweepOnce(t.Context())
	if err != nil || res != (deliveries.SweepResult{}) {
		t.Fatalf("SweepOnce = %+v, %v; want nothing changed", res, err)
	}
	if got := w.deliveryTo(msg, w.bob); got.Status != "pending" {
		t.Errorf("user delivery status = %s, want pending", got.Status)
	}
}

func TestConcurrentSweepsEnqueueOneWakeUpPerRuntimeAndMessage(t *testing.T) {
	w := setup(t)
	msg := w.routed(conversations.KindUser, w.alice)
	for _, d := range w.deliveries(msg) {
		if d.RuntimeID != nil {
			w.age(d.ID, aging{"sent", 1, "31 seconds", "1 minute"})
		}
	}
	before := w.wakeUpRows()

	var wg sync.WaitGroup
	results := make([]deliveries.SweepResult, 4)
	errs := make([]error, 4)
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i], errs[i] = deliveries.NewSweeper(w.pool, sweepCfg, nil).SweepOnce(t.Context())
		}()
	}
	wg.Wait()

	requeued := 0
	for i := range results {
		if errs[i] != nil {
			t.Fatalf("sweep %d: %v", i, errs[i])
		}
		requeued += results[i].Requeued
	}
	if requeued != 3 {
		t.Errorf("rows requeued across sweeps = %d, want 3, each exactly once", requeued)
	}
	if got := w.wakeUpRows() - before; got != 2 {
		t.Errorf("new wake-ups = %d, want 2: one for runtime 1's two agents, one for runtime 2", got)
	}
}

func TestLateAckRevivesAMaxAttemptsFailureButNotAnExpiredOne(t *testing.T) {
	w := setup(t)
	msg := w.routed(conversations.KindUser, w.alice)
	late := w.deliveryTo(msg, w.agentA)
	expired := w.deliveryTo(msg, w.rt2)
	w.age(late.ID, aging{"sent", 5, "31 seconds", "1 minute"})
	w.age(expired.ID, aging{"pending", 0, "", "8 days"})
	if _, err := deliveries.NewSweeper(w.pool, sweepCfg, nil).SweepOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := w.deliveryTo(msg, w.agentA); got.Status != "failed" {
		t.Fatalf("setup: status = %s, want failed", got.Status)
	}
	if _, err := w.pool.Exec(t.Context(), `UPDATE message_deliveries SET frame_id = gen_random_uuid() WHERE id = $1`, expired.ID); err != nil {
		t.Fatal(err)
	}

	ack := deliveries.NewAcknowledger(w.pool)
	lateRow, expiredRow := w.deliveryTo(msg, w.agentA), w.deliveryTo(msg, w.rt2)
	if n, err := ack.Acknowledge(t.Context(), w.rt1, *lateRow.FrameID); err != nil || n != 1 {
		t.Fatalf("late ack = %d, %v; want 1, nil", n, err)
	}
	if n, err := ack.Acknowledge(t.Context(), w.rt2, *expiredRow.FrameID); err != nil || n != 0 {
		t.Fatalf("ack of an expired row = %d, %v; want 0, nil", n, err)
	}

	revived := w.deliveryTo(msg, w.agentA)
	if revived.Status != "acknowledged" || revived.AcknowledgedAt == nil || revived.FailedAt != nil || revived.FailureReason != nil {
		t.Errorf("revived row = %+v, want acknowledged with the failure cleared", revived)
	}
	if got := w.deliveryTo(msg, w.rt2); got.Status != "failed" || got.FailureReason == nil || *got.FailureReason != "expired" {
		t.Errorf("expired row = %s, want it to stay failed(expired)", got.Status)
	}
}

func TestEachPushCountsAnAttemptAndRecordsItsTime(t *testing.T) {
	w := setup(t)
	msg := w.routed(conversations.KindUser, w.alice)
	p := deliveries.NewPusher(w.pool, nil)

	ctx1, cancel1 := context.WithCancel(t.Context())
	first := chanConn{make(chan contracts.Frame, 4)}
	deliveries.Attach(ctx1, p, w.rt2, first)
	w.frameFor(first)
	cancel1()
	row := w.deliveryTo(msg, w.rt2)
	if row.Attempts != 1 || row.LastSentAt == nil {
		t.Fatalf("after one push attempts = %d, last_sent_at = %v; want 1 and a time", row.Attempts, row.LastSentAt)
	}

	ctx2, cancel2 := context.WithCancel(t.Context())
	defer cancel2()
	second := chanConn{make(chan contracts.Frame, 4)}
	deliveries.Attach(ctx2, p, w.rt2, second)
	w.frameFor(second)
	if got := w.deliveryTo(msg, w.rt2); got.Attempts != 2 {
		t.Errorf("after a resend attempts = %d, want 2", got.Attempts)
	}
	if got := w.deliveryTo(msg, w.agentA); got.Attempts != 0 {
		t.Errorf("a row never pushed has attempts = %d, want 0", got.Attempts)
	}
}

func TestRunSweepsOnEachTick(t *testing.T) {
	w := setup(t)
	msg := w.routed(conversations.KindUser, w.alice)
	target := w.deliveryTo(msg, w.rt2)
	w.age(target.ID, aging{"sent", 5, "31 seconds", "1 minute"})

	ticks := make(chan time.Time)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- deliveries.NewSweeper(w.pool, sweepCfg, nil).Run(ctx, ticks) }()
	ticks <- time.Time{}
	ticks <- time.Time{}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run = %v", err)
	}
	if got := w.deliveryTo(msg, w.rt2); got.Status != "failed" {
		t.Errorf("status = %s, want failed after a tick", got.Status)
	}
	if got := w.outboxCount("message.delivery_failed"); got != 1 {
		t.Errorf("message.delivery_failed rows = %d, want 1 across two ticks", got)
	}
}

func TestSweepCountsRedeliveredAndFailedByReason(t *testing.T) {
	w := setup(t)
	msg := w.routed(conversations.KindUser, w.alice)
	w.age(w.deliveryTo(msg, w.agentA).ID, aging{"sent", 1, "31 seconds", "1 minute"})
	w.age(w.deliveryTo(msg, w.agentB).ID, aging{"sent", 5, "31 seconds", "1 minute"})
	w.age(w.deliveryTo(msg, w.rt2).ID, aging{"pending", 0, "", "8 days"})

	reader := sdkmetric.NewManualReader()
	sw := deliveries.NewSweeper(w.pool, sweepCfg, nil, deliveries.WithMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))))
	if _, err := sw.SweepOnce(t.Context()); err != nil {
		t.Fatal(err)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &rm); err != nil {
		t.Fatal(err)
	}
	var redelivered int64
	failed := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				switch m.Name {
				case "konduite.delivery.redelivered":
					redelivered += dp.Value
				case "konduite.delivery.failed":
					v, _ := dp.Attributes.Value(attribute.Key("reason"))
					failed[v.AsString()] += dp.Value
				}
			}
		}
	}
	if redelivered != 1 || failed["max_attempts"] != 1 || failed["expired"] != 1 {
		t.Errorf("redelivered = %d, failed = %v; want 1, and one each of max_attempts and expired", redelivered, failed)
	}
}
