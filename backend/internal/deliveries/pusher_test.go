package deliveries

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/store"
	"github.com/iykeevans/konduite/packages/contracts"
)

const waitFor = 5 * time.Second

type listCall struct {
	statuses []string
}

type fakeStore struct {
	mu           sync.Mutex
	rows         []store.ListUnackedDeliveriesRow // ordered by (conversation, seq, id)
	status       map[uuid.UUID]string
	frames       map[uuid.UUID]uuid.UUID // delivery id -> frame id
	lists        []listCall
	failMarkOnce bool
	marked       chan []uuid.UUID
	decisions    []store.ExecutionDecision
	cancels      []store.ExecutionCancel
}

func (f *fakeStore) ListUnackedCancels(_ context.Context, _ uuid.UUID, includeSent bool, _ decisionPosition, _ int) ([]store.ExecutionCancel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []store.ExecutionCancel
	for _, c := range f.cancels {
		if c.AckedAt != nil || (c.SentAt != nil && !includeSent) {
			continue
		}
		out = append(out, c)
	}
	return out, nil
}

func (f *fakeStore) MarkCancelSent(_ context.Context, _ uuid.UUID, id uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.cancels {
		if f.cancels[i].ID == id && f.cancels[i].SentAt == nil {
			now := time.Now()
			f.cancels[i].SentAt = &now
		}
	}
	return nil
}

func newFakeStore(rows ...store.ListUnackedDeliveriesRow) *fakeStore {
	f := &fakeStore{rows: rows, status: map[uuid.UUID]string{}, frames: map[uuid.UUID]uuid.UUID{}, marked: make(chan []uuid.UUID, 16)}
	for _, r := range rows {
		f.status[r.ID] = "pending"
	}
	return f
}

func (f *fakeStore) ListUnacked(_ context.Context, _ uuid.UUID, statuses []string, after position, limit int) ([]store.ListUnackedDeliveriesRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lists = append(f.lists, listCall{statuses})
	var out []store.ListUnackedDeliveriesRow
	for _, r := range f.rows {
		if !slices.Contains(statuses, f.status[r.ID]) || !after.before(r) {
			continue
		}
		if fid, ok := f.frames[r.ID]; ok {
			r.FrameID = &fid
		}
		out = append(out, r)
		if len(out) == limit {
			break
		}
	}
	return out, nil
}

func (f *fakeStore) ListUnackedDecisions(_ context.Context, _ uuid.UUID, includeSent bool, _ decisionPosition, _ int) ([]store.ExecutionDecision, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []store.ExecutionDecision
	for _, d := range f.decisions {
		if d.AckedAt != nil || (d.SentAt != nil && !includeSent) {
			continue
		}
		out = append(out, d)
	}
	return out, nil
}

func (f *fakeStore) MarkDecisionSent(_ context.Context, _ uuid.UUID, id uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.decisions {
		if f.decisions[i].ID == id && f.decisions[i].SentAt == nil {
			now := time.Now()
			f.decisions[i].SentAt = &now
		}
	}
	return nil
}

func (f *fakeStore) MarkSent(_ context.Context, _ uuid.UUID, ids []uuid.UUID, frameID uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failMarkOnce {
		f.failMarkOnce = false
		return errors.New("database unavailable")
	}
	for _, id := range ids {
		f.status[id] = "sent"
		f.frames[id] = frameID
	}
	f.marked <- ids
	return nil
}

type fakeConn struct {
	mu      sync.Mutex
	sent    chan contracts.Frame
	failing bool
	// atSend, when set, runs as each frame is sent, before it is queued.
	atSend func(contracts.Frame)
}

func (c *fakeConn) Send(_ context.Context, f contracts.Frame) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.failing {
		return errors.New("connection closed")
	}
	if c.atSend != nil {
		c.atSend(f)
	}
	c.sent <- f
	return nil
}

func (c *fakeConn) setFailing(v bool) {
	c.mu.Lock()
	c.failing = v
	c.mu.Unlock()
}

var conv = uuid.MustParse("00000000-0000-0000-0000-0000000000c1")

func msgRows(seq int64, recipients ...string) []store.ListUnackedDeliveriesRow {
	msg := uuid.New()
	var out []store.ListUnackedDeliveriesRow
	for _, rc := range recipients {
		out = append(out, store.ListUnackedDeliveriesRow{
			ID: uuid.New(), MessageID: msg, ConversationID: conv, SequenceNumber: seq,
			RecipientType: rc, RecipientID: uuid.New(), SenderType: "user", SenderID: uuid.New(),
			MessageType: "text", Content: "m", Metadata: json.RawMessage(`{}`),
		})
	}
	return out
}

func recvFrame(t *testing.T, c *fakeConn) contracts.Frame {
	t.Helper()
	select {
	case f := <-c.sent:
		return f
	case <-time.After(waitFor):
		t.Fatal("timed out waiting for a frame")
		return contracts.Frame{}
	}
}

func recvMarked(t *testing.T, s *fakeStore) []uuid.UUID {
	t.Helper()
	select {
	case ids := <-s.marked:
		return ids
	case <-time.After(waitFor):
		t.Fatal("timed out waiting for MarkSent")
		return nil
	}
}

func seqOf(t *testing.T, f contracts.Frame) int {
	t.Helper()
	var d contracts.MessageDeliver
	if err := json.Unmarshal(f.Data, &d); err != nil {
		t.Fatal(err)
	}
	return d.SequenceNumber
}

func TestConnectedPushesTheBacklogInOrderAndMarksEachFrameSent(t *testing.T) {
	rt := uuid.New()
	first, second := msgRows(1, "agent", "runtime"), msgRows(2, "agent")
	st := newFakeStore(append(first, second...)...)
	for _, r := range second[:1] {
		st.status[r.ID] = "sent" // pushed on an earlier connection, never acked
	}
	conn := &fakeConn{sent: make(chan contracts.Frame, 8)}
	p := newPusher(st, nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p.attach(ctx, rt, conn)

	f1, f2 := recvFrame(t, conn), recvFrame(t, conn)
	if seqOf(t, f1) != 1 || seqOf(t, f2) != 2 {
		t.Errorf("frames out of order: %d then %d", seqOf(t, f1), seqOf(t, f2))
	}
	if f1.ID != FrameID(rt, []uuid.UUID{first[0].ID, first[1].ID}).String() || f2.ID != FrameID(rt, []uuid.UUID{second[0].ID}).String() {
		t.Error("frame ids are not the derived ones")
	}
	var d contracts.MessageDeliver
	_ = json.Unmarshal(f1.Data, &d)
	if len(d.Deliveries) != 2 {
		t.Errorf("first frame has %d deliveries, want both rows of its message", len(d.Deliveries))
	}
	if got := recvMarked(t, st); len(got) != 2 {
		t.Errorf("marked %d rows for the first frame, want 2", len(got))
	}
	if len(st.lists) == 0 || !slices.Equal(slices.Sorted(slices.Values(st.lists[0].statuses)), []string{"pending", "sent"}) {
		t.Errorf("the connect drain listed %v, want pending and sent", st.lists)
	}
}

func TestANotifyPushesOnlyPendingRows(t *testing.T) {
	rt := uuid.New()
	st := newFakeStore()
	conn := &fakeConn{sent: make(chan contracts.Frame, 8)}
	p := newPusher(st, nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := p.attach(ctx, rt, conn)

	// Wait for the (empty) connect drain, then add a row and wake the pusher.
	waitForLists(t, st, 1)
	late := msgRows(5, "agent")
	st.mu.Lock()
	st.rows = late
	st.status[late[0].ID] = "pending"
	st.mu.Unlock()
	s.kick()

	if got := seqOf(t, recvFrame(t, conn)); got != 5 {
		t.Errorf("pushed sequence %d, want 5", got)
	}
	st.mu.Lock()
	last := st.lists[len(st.lists)-1].statuses
	st.mu.Unlock()
	if !slices.Equal(last, []string{"pending"}) {
		t.Errorf("a wake-up listed %v, want pending only", last)
	}
}

func waitForLists(t *testing.T, st *fakeStore, n int) {
	t.Helper()
	deadline := time.After(waitFor)
	for {
		st.mu.Lock()
		got := len(st.lists)
		st.mu.Unlock()
		if got >= n {
			return
		}
		select {
		case <-deadline:
			t.Fatalf("timed out waiting for %d list calls, have %d", n, got)
		case <-time.After(time.Millisecond):
		}
	}
}

func TestASendFailureMarksNothingAndALaterKickResendsTheSameFrame(t *testing.T) {
	rt := uuid.New()
	rows := msgRows(1, "agent")
	st := newFakeStore(rows...)
	conn := &fakeConn{sent: make(chan contracts.Frame, 8), failing: true}
	p := newPusher(st, nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := p.attach(ctx, rt, conn)

	waitForLists(t, st, 1)
	conn.setFailing(false)
	s.kick()
	f := recvFrame(t, conn)
	if f.ID != FrameID(rt, []uuid.UUID{rows[0].ID}).String() {
		t.Errorf("resent frame id %s is not the derived one", f.ID)
	}
	recvMarked(t, st)
}

func TestAFailedMarkSendsNothingAndIsRetried(t *testing.T) {
	rt := uuid.New()
	rows := msgRows(1, "agent")
	st := newFakeStore(rows...)
	st.failMarkOnce = true
	conn := &fakeConn{sent: make(chan contracts.Frame, 8)}
	p := newPusher(st, nil)
	p.retryDelay = time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p.attach(ctx, rt, conn)

	f := recvFrame(t, conn)
	if f.ID != FrameID(rt, []uuid.UUID{rows[0].ID}).String() {
		t.Errorf("frame id %s is not the derived one", f.ID)
	}
	recvMarked(t, st)
	select {
	case extra := <-conn.sent:
		t.Errorf("a second frame %s was sent after the retry", extra.ID)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestTheFrameIdIsRecordedBeforeTheFrameIsSent(t *testing.T) {
	rt := uuid.New()
	rows := msgRows(1, "agent")
	st := newFakeStore(rows...)
	conn := &fakeConn{sent: make(chan contracts.Frame, 8)}
	var recorded atomic.Bool
	conn.atSend = func(f contracts.Frame) {
		st.mu.Lock()
		defer st.mu.Unlock()
		recorded.Store(st.status[rows[0].ID] == "sent" && st.frames[rows[0].ID].String() == f.ID)
	}
	p := newPusher(st, nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p.attach(ctx, rt, conn)

	recvFrame(t, conn)
	if !recorded.Load() {
		t.Error("the frame left before its id was recorded, so a fast ack would find no row")
	}
}

func TestARowAddedLaterGetsItsOwnFrameAndTheSentRowsKeepTheirs(t *testing.T) {
	rt := uuid.New()
	rows := msgRows(1, "agent")
	st := newFakeStore(rows...)
	conn := &fakeConn{sent: make(chan contracts.Frame, 8)}
	p := newPusher(st, nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := p.attach(ctx, rt, conn)
	original := recvFrame(t, conn)
	recvMarked(t, st)

	// A participant joined before a dead-letter replay: a second row for the
	// same message appears while the first is sent but unacknowledged.
	late := rows[0]
	late.ID, late.RecipientID, late.RecipientType = uuid.New(), uuid.New(), "runtime"
	st.mu.Lock()
	st.rows = append(st.rows, late)
	st.status[late.ID] = "pending"
	st.mu.Unlock()
	s.kick()

	extra := recvFrame(t, conn)
	if extra.ID == original.ID {
		t.Fatal("the late row was pushed under the first frame's id, so the runtime would drop it as a duplicate")
	}
	if extra.ID != FrameID(rt, []uuid.UUID{late.ID}).String() {
		t.Errorf("late frame id = %s, want the id derived from its own delivery", extra.ID)
	}
	var d contracts.MessageDeliver
	_ = json.Unmarshal(extra.Data, &d)
	if len(d.Deliveries) != 1 || d.Deliveries[0].DeliveryID != late.ID.String() {
		t.Errorf("late frame deliveries = %+v", d.Deliveries)
	}
}

func TestManyKicksDeliverEachRowOnce(t *testing.T) {
	rt := uuid.New()
	var all []store.ListUnackedDeliveriesRow
	for i := int64(1); i <= 5; i++ {
		all = append(all, msgRows(i, "agent")...)
	}
	st := newFakeStore(all...)
	conn := &fakeConn{sent: make(chan contracts.Frame, 32)}
	p := newPusher(st, nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := p.attach(ctx, rt, conn)
	for range 20 {
		s.kick()
	}
	seen := map[string]int{}
	for range 5 {
		seen[recvFrame(t, conn).ID]++
	}
	for id, n := range seen {
		if n != 1 {
			t.Errorf("frame %s sent %d times", id, n)
		}
	}
	select {
	case f := <-conn.sent:
		t.Errorf("an extra frame %s was sent", f.ID)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestTheSessionEndsWithItsContext(t *testing.T) {
	st := newFakeStore()
	conn := &fakeConn{sent: make(chan contracts.Frame, 1)}
	p := newPusher(st, nil)
	ctx, cancel := context.WithCancel(t.Context())
	s := p.attach(ctx, uuid.New(), conn)
	cancel()
	select {
	case <-s.done:
	case <-time.After(waitFor):
		t.Fatal("the session did not end after its context was cancelled")
	}
}
