package execution_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/iykeevans/konduite/packages/contracts"
	"github.com/iykeevans/konduite/runtime/internal/adapters"
	"github.com/iykeevans/konduite/runtime/internal/adapters/echo"
	"github.com/iykeevans/konduite/runtime/internal/connection"
	"github.com/iykeevans/konduite/runtime/internal/execution"
	"github.com/iykeevans/konduite/runtime/internal/inbox"
)

// sink collects the frames the dispatcher reports and can refuse them, as a
// dropped connection does.
type sink struct {
	mu     sync.Mutex
	frames []contracts.Frame
	fail   bool
	got    chan contracts.Frame
}

func newSink() *sink { return &sink{got: make(chan contracts.Frame, 32)} }

func (s *sink) send(_ context.Context, f contracts.Frame) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail {
		return errors.New("connection closed")
	}
	s.frames = append(s.frames, f)
	s.got <- f
	return nil
}

func (s *sink) setFail(v bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fail = v
}

// next returns the next status reported and checks it names the m1 run.
func (s *sink) next(t *testing.T) (contracts.ExecutionStatusStatus, contracts.Frame) {
	t.Helper()
	select {
	case f := <-s.got:
		if f.Type != "execution.status" {
			t.Fatalf("reported frame type %q, want execution.status", f.Type)
		}
		var st contracts.ExecutionStatus
		if err := json.Unmarshal(f.Data, &st); err != nil {
			t.Fatal(err)
		}
		if st.MessageID != "m1" || st.AgentID != known.ID {
			t.Fatalf("report names %s/%s, want m1/%s", st.MessageID, st.AgentID, known.ID)
		}
		return st.Status, f
	case <-time.After(wait):
		t.Fatal("no status reported")
		return "", contracts.Frame{}
	}
}

func (s *sink) none(t *testing.T) {
	t.Helper()
	select {
	case f := <-s.got:
		t.Fatalf("unexpected report %s", f.Type)
	case <-time.After(50 * time.Millisecond):
	}
}

type reportRig struct {
	d    *execution.Dispatcher
	in   *inbox.Inbox
	out  *sink
	echo *echo.Adapter
	now  *clock
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func newReportRig(t *testing.T, mode execution.Mode, ttl time.Duration, ad adapters.AgentAdapter) *reportRig {
	t.Helper()
	return newReportRigWith(t, mode, ttl, ad, 0)
}

func newReportRigWith(t *testing.T, mode execution.Mode, ttl time.Duration, ad adapters.AgentAdapter, stopTimeout time.Duration) *reportRig {
	t.Helper()
	in, err := inbox.Open(filepath.Join(t.TempDir(), "inbox.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = in.Close() })
	e := echo.New()
	if ad == nil {
		ad = e
	}
	r := &reportRig{in: in, out: newSink(), echo: e, now: &clock{t: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}}
	runCtx, stop := context.WithCancel(context.Background())
	r.d = execution.New(execution.Options{
		Resolver:    resolver(known),
		Adapters:    map[execution.Key]adapters.AgentAdapter{{Provider: echo.Provider}: ad},
		Mode:        mode,
		Run:         runCtx,
		Logger:      discard,
		Holds:       in,
		Reports:     in,
		Runs:        in,
		Report:      r.out.send,
		HoldTTL:     ttl,
		StopTimeout: stopTimeout,
		Now:         r.now.Now,
	})
	t.Cleanup(func() { stop(); r.d.Wait() })
	return r
}

func TestAutoRunReportsRunningThenSucceeded(t *testing.T) {
	r := newReportRig(t, execution.ModeAuto, 0, nil)
	if err := r.d.Dispatch(context.Background(), deliver(t, "f1", known.ID)); err != nil {
		t.Fatal(err)
	}
	first, f1 := r.out.next(t)
	second, f2 := r.out.next(t)
	if first != contracts.ExecutionStatusStatusRunning || second != contracts.ExecutionStatusStatusSucceeded {
		t.Fatalf("reported %s then %s, want running then succeeded", first, second)
	}
	if f1.ID == f2.ID || f1.ID == "" {
		t.Fatalf("frame ids %q and %q must be set and differ per status", f1.ID, f2.ID)
	}
	if string(f1.Data) == "" || len(f1.Data) > 200 {
		t.Fatalf("report data %s: ids and status only", f1.Data)
	}
}

func TestReportFrameIDIsStableAcrossRuns(t *testing.T) {
	ids := func() string {
		r := newReportRig(t, execution.ModeAuto, 0, nil)
		if err := r.d.Dispatch(context.Background(), deliver(t, "f1", known.ID)); err != nil {
			t.Fatal(err)
		}
		_, f := r.out.next(t)
		return f.ID
	}
	if a, b := ids(), ids(); a != b {
		t.Fatalf("the same delivery and status gave frame ids %s and %s; a resend must reuse the id", a, b)
	}
}

type failingAdapter struct{}

func (failingAdapter) Provider() string { return "echo" }
func (failingAdapter) Detect(context.Context) (adapters.Detection, error) {
	return adapters.Detection{}, nil
}
func (failingAdapter) Capabilities() adapters.Capabilities { return adapters.Capabilities{} }
func (failingAdapter) Start(context.Context, adapters.AgentInput) (adapters.ExecutionHandle, error) {
	return nil, errors.New("cannot start")
}

func TestFailedStartReportsFailed(t *testing.T) {
	r := newReportRig(t, execution.ModeAuto, 0, failingAdapter{})
	if err := r.d.Dispatch(context.Background(), deliver(t, "f1", known.ID)); err == nil {
		t.Fatal("Dispatch succeeded, want the start error")
	}
	if got, _ := r.out.next(t); got != contracts.ExecutionStatusStatusFailed {
		t.Fatalf("reported %s, want failed", got)
	}
}

func TestApprovedRunReportsAndDeniedRunReportsNothing(t *testing.T) {
	approved := newReportRig(t, execution.ModeRequired, 0, nil)
	if err := approved.d.Dispatch(context.Background(), requiredDeliver(t)); err != nil {
		t.Fatal(err)
	}
	approved.out.none(t)
	if err := approved.d.Dispatch(context.Background(), decision(t, "m1", known.ID, contracts.ExecutionDecisionDecisionApproved)); err != nil {
		t.Fatal(err)
	}
	if got, _ := approved.out.next(t); got != contracts.ExecutionStatusStatusRunning {
		t.Fatalf("reported %s, want running", got)
	}
	if got, _ := approved.out.next(t); got != contracts.ExecutionStatusStatusSucceeded {
		t.Fatalf("reported %s, want succeeded", got)
	}

	denied := newReportRig(t, execution.ModeRequired, 0, nil)
	if err := denied.d.Dispatch(context.Background(), requiredDeliver(t)); err != nil {
		t.Fatal(err)
	}
	if err := denied.d.Dispatch(context.Background(), decision(t, "m1", known.ID, contracts.ExecutionDecisionDecisionDenied)); err != nil {
		t.Fatal(err)
	}
	denied.out.none(t)
}

// requiredDeliver is a delivery stamped required, so a runtime holds it
// whatever its own mode.
func requiredDeliver(t *testing.T) contracts.Frame {
	t.Helper()
	f := deliver(t, "f1", known.ID)
	var msg contracts.MessageDeliver
	if err := json.Unmarshal(f.Data, &msg); err != nil {
		t.Fatal(err)
	}
	req := contracts.MessageDeliverDeliveriesElemApprovalRequired
	msg.Deliveries[0].Approval = &req
	raw, err := json.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	f.Data = raw
	return f
}

func statusAck(t *testing.T, eventID string) contracts.Frame {
	t.Helper()
	f, err := connection.NewFrame("execution.status_ack", contracts.ExecutionStatusAck{EventID: eventID})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestReportsStayPersistedUntilTheServerAcksThemAndAreResentOnConnect(t *testing.T) {
	r := newReportRig(t, execution.ModeAuto, 0, nil)
	r.out.setFail(true)
	if err := r.d.Dispatch(context.Background(), deliver(t, "f1", known.ID)); err != nil {
		t.Fatalf("a failed report send must not fail the dispatch: %v", err)
	}
	r.d.Wait()
	if recs, err := r.in.Reports(); err != nil || len(recs) != 2 {
		t.Fatalf("persisted reports = %d, %v; want running and succeeded", len(recs), err)
	}

	r.out.setFail(false)
	if err := r.d.ResendReports(context.Background()); err != nil {
		t.Fatalf("ResendReports = %v", err)
	}
	var ids []string
	seen := map[contracts.ExecutionStatusStatus]bool{}
	for range 2 {
		st, f := r.out.next(t)
		seen[st] = true
		ids = append(ids, f.ID)
	}
	if !seen[contracts.ExecutionStatusStatusRunning] || !seen[contracts.ExecutionStatusStatusSucceeded] {
		t.Fatalf("resent %v, want running and succeeded", seen)
	}

	for _, id := range ids {
		if err := r.d.Dispatch(context.Background(), statusAck(t, id)); err != nil {
			t.Fatal(err)
		}
	}
	if recs, err := r.in.Reports(); err != nil || len(recs) != 0 {
		t.Fatalf("persisted reports after the acks = %d, %v; want none", len(recs), err)
	}
	if err := r.d.ResendReports(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.out.none(t)
}

func TestHeldRunExpiresAfterTheTTLAndIsReportedCancelled(t *testing.T) {
	r := newReportRig(t, execution.ModeRequired, time.Hour, nil)
	if err := r.d.Dispatch(context.Background(), requiredDeliver(t)); err != nil {
		t.Fatal(err)
	}
	if n := r.d.ExpireHolds(); n != 0 || len(r.d.Held()) != 1 {
		t.Fatalf("expired %d, held %d right after holding; want 0 and 1", n, len(r.d.Held()))
	}
	r.now.advance(59 * time.Minute)
	if n := r.d.ExpireHolds(); n != 0 {
		t.Fatalf("expired %d before the ttl", n)
	}
	r.now.advance(2 * time.Minute)
	if n := r.d.ExpireHolds(); n != 1 {
		t.Fatalf("expired %d after the ttl, want 1", n)
	}
	if len(r.d.Held()) != 0 || len(r.d.InFlight()) != 0 {
		t.Fatalf("held = %v, in flight = %v after expiry", r.d.Held(), r.d.InFlight())
	}
	if recs, err := r.in.Holds(); err != nil || len(recs) != 0 {
		t.Fatalf("hold records after expiry = %d, %v; want none", len(recs), err)
	}
	if got, _ := r.out.next(t); got != contracts.ExecutionStatusStatusCancelled {
		t.Fatalf("reported %s, want cancelled so the server drops the run", got)
	}
	if err := r.d.Dispatch(context.Background(), decision(t, "m1", known.ID, contracts.ExecutionDecisionDecisionApproved)); err != nil {
		t.Fatalf("a late approval must be ignored, got %v", err)
	}
	if r.echo.TotalInvocations() != 0 {
		t.Fatal("an expired hold ran after a late approval")
	}
}

func TestRestoreExpiresStaleHoldsAndDatesOldRecords(t *testing.T) {
	r := newReportRig(t, execution.ModeRequired, time.Hour, nil)
	if err := r.d.Dispatch(context.Background(), requiredDeliver(t)); err != nil {
		t.Fatal(err)
	}
	// A record from before hold_ttl existed has no held_at: it is dated on
	// restore rather than dropped or kept forever.
	legacy, err := connection.NewFrame("message.deliver", contracts.MessageDeliver{
		MessageID: "m2", ConversationID: "conv-1", MessageType: contracts.MessageDeliverMessageTypeText, Content: "x",
		Deliveries: []contracts.DeliveryTarget{{
			DeliveryID: "m2-d0", RecipientID: known.ID, RecipientType: contracts.MessageDeliverDeliveriesElemRecipientTypeAgent,
		}},
		Sender:         contracts.DeliveredMessageSender{ID: "user-1", Type: contracts.MessageDeliverSenderTypeUser},
		SequenceNumber: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	legacy.ID = "f2"
	raw, err := json.Marshal(map[string]any{"frame": legacy, "provider": echo.Provider, "name": "scribe"})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.in.PutHold("m2-d0", raw); err != nil {
		t.Fatal(err)
	}

	r.now.advance(3 * time.Hour)
	second := execution.New(execution.Options{
		Resolver: resolver(known),
		Adapters: map[execution.Key]adapters.AgentAdapter{{Provider: echo.Provider}: echo.New()},
		Mode:     execution.ModeRequired,
		Run:      context.Background(),
		Logger:   discard,
		Holds:    r.in,
		Reports:  r.in,
		HoldTTL:  time.Hour,
		Now:      r.now.Now,
	})
	if err := second.Restore(); err != nil {
		t.Fatal(err)
	}
	held := second.Held()
	if len(held) != 1 || held[0].MessageID != "m2" {
		t.Fatalf("held after restore = %+v, want only the dated legacy m2 run", held)
	}
	recs, err := r.in.Holds()
	if err != nil || len(recs) != 1 {
		t.Fatalf("hold records after restore = %d, %v; want the legacy one only", len(recs), err)
	}
}
