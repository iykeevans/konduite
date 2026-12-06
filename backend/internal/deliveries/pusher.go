package deliveries

import (
	"bytes"
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/store"
	"github.com/iykeevans/konduite/packages/contracts"
)

const (
	batchSize        = 200
	defaultRetryWait = 2 * time.Second
)

// sender is the part of a runtime connection the pusher needs. A nil error
// from Send means the frame is queued, not that the runtime has it: only the
// runtime's ack proves that.
type sender interface {
	Send(ctx context.Context, f contracts.Frame) error
}

// pushStore reads a runtime's unacknowledged deliveries and records that they
// were sent.
type pushStore interface {
	ListUnacked(ctx context.Context, runtimeID uuid.UUID, statuses []string, after position, limit int) ([]store.ListUnackedDeliveriesRow, error)
	MarkSent(ctx context.Context, runtimeID uuid.UUID, ids []uuid.UUID, frameID uuid.UUID) error
	ListUnackedDecisions(ctx context.Context, runtimeID uuid.UUID, includeSent bool, after decisionPosition, limit int) ([]store.ExecutionDecision, error)
	MarkDecisionSent(ctx context.Context, runtimeID uuid.UUID, id uuid.UUID) error
	ListUnackedCancels(ctx context.Context, runtimeID uuid.UUID, includeSent bool, after decisionPosition, limit int) ([]store.ExecutionCancel, error)
	MarkCancelSent(ctx context.Context, runtimeID uuid.UUID, id uuid.UUID) error
}

// position is a keyset cursor over (conversation, sequence, delivery id).
type position struct {
	conversation uuid.UUID
	sequence     int64
	id           uuid.UUID
}

// decisionPosition is a keyset cursor over (created, row id) for the execution
// decision and cancel tables.
type decisionPosition struct {
	created time.Time
	id      uuid.UUID
}

func positionOf(r store.ListUnackedDeliveriesRow) position {
	return position{r.ConversationID, r.SequenceNumber, r.ID}
}

// before reports whether p sorts strictly before r.
func (p position) before(r store.ListUnackedDeliveriesRow) bool {
	if c := bytes.Compare(p.conversation[:], r.ConversationID[:]); c != 0 {
		return c < 0
	}
	if p.sequence != r.SequenceNumber {
		return p.sequence < r.SequenceNumber
	}
	return bytes.Compare(p.id[:], r.ID[:]) < 0
}

// Pusher pushes each connected runtime's deliveries over its connection, one
// goroutine per connection. One goroutine per connection is what keeps a
// conversation in order: the connect backlog and every later wake-up go
// through the same loop, so they cannot interleave.
//
// A push is mark sent, then send. The frame id has to be recorded before the
// frame leaves, or a fast ack would find no row and be lost. If the send then
// fails the connection is going down, and the next connection's backlog pass
// includes sent rows, so it resends under the same frame id and the runtime's
// inbox drops the duplicate: at least once, never lost.
type Pusher struct {
	store      pushStore
	logger     *slog.Logger
	retryDelay time.Duration
	metrics    *metrics

	mu       sync.Mutex
	sessions map[sender]*session
}

func newPusher(st pushStore, logger *slog.Logger, opts ...Option) *Pusher {
	if logger == nil {
		logger = slog.Default()
	}
	return &Pusher{store: st, logger: logger, retryDelay: defaultRetryWait, metrics: newMetrics(newOptions(opts...).meterProvider), sessions: map[sender]*session{}}
}

// session is the push loop of one connection.
type session struct {
	p       *Pusher
	runtime uuid.UUID
	conn    sender
	wake    chan struct{}
	done    chan struct{}
}

// attach starts the push loop for conn. Its first pass pushes everything the
// runtime has not acknowledged, including deliveries sent on an earlier
// connection. The loop ends when ctx does.
func (p *Pusher) attach(ctx context.Context, runtimeID uuid.UUID, conn sender) *session {
	s := &session{p: p, runtime: runtimeID, conn: conn, wake: make(chan struct{}, 1), done: make(chan struct{})}
	p.mu.Lock()
	p.sessions[conn] = s
	p.mu.Unlock()
	go func() {
		defer func() {
			p.mu.Lock()
			delete(p.sessions, conn)
			p.mu.Unlock()
			close(s.done)
		}()
		s.run(ctx)
	}()
	return s
}

func (p *Pusher) session(conn sender) *session {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.sessions[conn]
}

// kick asks the loop to push again. It never blocks, and kicks that arrive
// while the loop is busy collapse into one more pass.
func (s *session) kick() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *session) run(ctx context.Context) {
	backlog := true
	for {
		if err := s.drain(ctx, backlog); err != nil {
			if ctx.Err() != nil {
				return
			}
			s.p.logger.WarnContext(ctx, "delivery push failed, will retry",
				"runtime_id", s.runtime, "error", err)
			time.AfterFunc(s.p.retryDelay, s.kick)
		} else {
			backlog = false
		}
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		}
	}
}

// drain pushes the runtime's unacknowledged deliveries, then its unacknowledged
// execution decisions, then its cancels. Deliveries go first in each pass, so a
// decision or cancel never reaches the runtime ahead of the run it concerns.
func (s *session) drain(ctx context.Context, backlog bool) error {
	if err := s.drainDeliveries(ctx, backlog); err != nil {
		return err
	}
	if err := s.drainDecisions(ctx, backlog); err != nil {
		return err
	}
	return s.drainCancels(ctx, backlog)
}

// drainCancels pushes unacknowledged cancels, oldest first, with the same
// semantics as drainDecisions.
func (s *session) drainCancels(ctx context.Context, backlog bool) error {
	after := decisionPosition{created: time.Unix(0, 0).UTC()}
	for {
		rows, err := s.p.store.ListUnackedCancels(ctx, s.runtime, backlog, after, batchSize)
		if err != nil {
			s.p.metrics.fail(ctx, stageList)
			return err
		}
		for _, r := range rows {
			frame, err := CancelFrame(r)
			if err != nil {
				s.p.metrics.fail(ctx, stageFrame)
				return err
			}
			if err := s.p.store.MarkCancelSent(ctx, s.runtime, r.ID); err != nil {
				s.p.metrics.fail(ctx, stageMarkSent)
				return err
			}
			if err := s.conn.Send(ctx, frame); err != nil {
				s.p.metrics.fail(ctx, stageSend)
				return err
			}
		}
		if len(rows) < batchSize {
			return nil
		}
		last := rows[len(rows)-1]
		after = decisionPosition{created: last.CreatedAt, id: last.ID}
	}
}

// drainDecisions pushes unacknowledged decisions, oldest first. With backlog
// set it includes decisions already sent, which a new connection never got.
func (s *session) drainDecisions(ctx context.Context, backlog bool) error {
	after := decisionPosition{created: time.Unix(0, 0).UTC()}
	for {
		rows, err := s.p.store.ListUnackedDecisions(ctx, s.runtime, backlog, after, batchSize)
		if err != nil {
			s.p.metrics.fail(ctx, stageList)
			return err
		}
		for _, r := range rows {
			frame, err := DecisionFrame(r)
			if err != nil {
				s.p.metrics.fail(ctx, stageFrame)
				return err
			}
			if err := s.p.store.MarkDecisionSent(ctx, s.runtime, r.ID); err != nil {
				s.p.metrics.fail(ctx, stageMarkSent)
				return err
			}
			if err := s.conn.Send(ctx, frame); err != nil {
				s.p.metrics.fail(ctx, stageSend)
				return err
			}
		}
		if len(rows) < batchSize {
			return nil
		}
		last := rows[len(rows)-1]
		after = decisionPosition{created: last.CreatedAt, id: last.ID}
	}
}

// drainDeliveries pushes every unacknowledged delivery in (conversation,
// sequence) order. With backlog set it includes deliveries already marked
// sent, which a new connection never received.
func (s *session) drainDeliveries(ctx context.Context, backlog bool) error {
	statuses := []string{"pending"}
	if backlog {
		statuses = append(statuses, "sent")
	}
	var after position
	for {
		rows, err := s.p.store.ListUnacked(ctx, s.runtime, statuses, after, batchSize)
		if err != nil {
			s.p.metrics.fail(ctx, stageList)
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		groups := groupFrames(rows)
		full := len(rows) == batchSize
		if full && len(groups) > 1 {
			// The batch may have cut the last frame's rows in two. Leave that
			// frame for the next page.
			rows = rows[:len(rows)-len(groups[len(groups)-1])]
			groups = groups[:len(groups)-1]
		}
		for _, g := range groups {
			frame, ids, err := DeliverFrame(s.runtime, g)
			if err != nil {
				s.p.metrics.fail(ctx, stageFrame)
				return err
			}
			if err := s.p.store.MarkSent(ctx, s.runtime, ids, uuid.MustParse(frame.ID)); err != nil {
				s.p.metrics.fail(ctx, stageMarkSent)
				return err
			}
			if err := s.conn.Send(ctx, frame); err != nil {
				s.p.metrics.fail(ctx, stageSend)
				return err
			}
		}
		if !full {
			return nil
		}
		after = positionOf(rows[len(rows)-1])
	}
}

// groupFrames splits rows, already in order, into the runs that make one
// frame: the same message and the same recorded frame id (or none).
func groupFrames(rows []store.ListUnackedDeliveriesRow) [][]store.ListUnackedDeliveriesRow {
	var out [][]store.ListUnackedDeliveriesRow
	for _, r := range rows {
		if n := len(out); n > 0 {
			last := out[n-1][0]
			if last.MessageID == r.MessageID && sameFrame(last.FrameID, r.FrameID) {
				out[n-1] = append(out[n-1], r)
				continue
			}
		}
		out = append(out, []store.ListUnackedDeliveriesRow{r})
	}
	return out
}
