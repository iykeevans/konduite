// Package inbox is the runtime's durable record of the events the server has
// pushed to it (ADR-006, ADR-008). It writes each event to a bbolt file before
// acknowledging it, so a runtime.event_ack means "recorded", never "executed",
// and it drops duplicates by frame id so a re-sent event is re-acked but not
// dispatched twice.
//
// A Handler runs inside connection.Conn.Run, and an error from it closes the
// connection. The dispatch function must therefore hand long work off and
// return quickly.
package inbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	bolt "go.etcd.io/bbolt"
	boltErrors "go.etcd.io/bbolt/errors"

	"github.com/iykeevans/konduite/packages/contracts"
	"github.com/iykeevans/konduite/runtime/internal/connection"
)

const ackType = "runtime.event_ack"

// retention keeps done records past the server's default pending TTL (7 days).
// A resend of a delivery that was never acked can arrive up to that long after
// its last push, and a pruned record would run it again. Operators who raise
// DELIVERY_PENDING_TTL above this, this constant must grow with it.
const retention = 14 * 24 * time.Hour

var (
	bucket      = []byte("events")
	lockTimeout = time.Second
	now         = func() time.Time { return time.Now().UTC() }
)

type state string

const (
	stateReceived    state = "received"
	stateDispatching state = "dispatching"
	stateDone        state = "done"
)

type record struct {
	State      state           `json:"state"`
	Frame      contracts.Frame `json:"frame"`
	ReceivedAt time.Time       `json:"received_at"`
	DoneAt     *time.Time      `json:"done_at,omitempty"`
}

// Inbox is the state file. Only one process can have it open: bbolt locks the
// file.
type Inbox struct {
	db *bolt.DB
}

// Open opens or creates the state file at path and drops finished records
// older than a week. A second opener gets an error once the lock wait ends.
func Open(path string) (*Inbox, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("inbox: %w", err)
	}
	db, err := bolt.Open(path, 0o600, &bolt.Options{Timeout: lockTimeout})
	if errors.Is(err, boltErrors.ErrTimeout) {
		return nil, fmt.Errorf("inbox: state file %s is in use by another agenthub process", path)
	}
	if err != nil {
		return nil, fmt.Errorf("inbox: open %s: %w", path, err)
	}
	in := &Inbox{db: db}
	if err := in.prune(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return in, nil
}

// Close releases the state file.
func (in *Inbox) Close() error { return in.db.Close() }

func (in *Inbox) prune() error {
	cutoff := now().Add(-retention)
	err := in.db.Update(func(tx *bolt.Tx) error {
		b, err := tx.CreateBucketIfNotExists(bucket)
		if err != nil {
			return err
		}
		c := b.Cursor()
		for k, v := c.First(); k != nil; k, v = c.Next() {
			var r record
			if err := json.Unmarshal(v, &r); err != nil {
				return err
			}
			if r.State == stateDone && r.DoneAt != nil && r.DoneAt.Before(cutoff) {
				if err := c.Delete(); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("inbox: prune: %w", err)
	}
	return nil
}

// Pending returns the frames that were recorded but never finished, oldest
// first. Frames whose dispatch started are included: they may already have had
// their side effect, so they are for reconciliation, not for re-dispatching.
func (in *Inbox) Pending(ctx context.Context) ([]contracts.Frame, error) {
	var recs []record
	err := in.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket(bucket)
		if b == nil {
			return nil
		}
		return b.ForEach(func(_, v []byte) error {
			var r record
			if err := json.Unmarshal(v, &r); err != nil {
				return err
			}
			if r.State != stateDone {
				recs = append(recs, r)
			}
			return nil
		})
	})
	if err != nil {
		return nil, fmt.Errorf("inbox: pending: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	slices.SortFunc(recs, func(a, b record) int {
		if c := a.ReceivedAt.Compare(b.ReceivedAt); c != 0 {
			return c
		}
		return bytes.Compare([]byte(a.Frame.ID), []byte(b.Frame.ID))
	})
	out := make([]contracts.Frame, len(recs))
	for i, r := range recs {
		out[i] = r.Frame
	}
	return out, nil
}

// Handler returns the connection handler for the server's frames. A frame whose
// type is in ackable is recorded, acknowledged with send, and handed to
// dispatch once; any other frame goes straight to dispatch.
//
// A failed dispatch is not retried. Its record stays in the dispatching state,
// because the work may have started, and a re-sent frame is only re-acked.
// That keeps execution to at most once per event; Pending exposes the leftovers.
func (in *Inbox) Handler(ackable map[string]bool, send, dispatch func(context.Context, contracts.Frame) error) connection.Handler {
	return func(ctx context.Context, f contracts.Frame) error {
		if !ackable[f.Type] {
			return dispatch(ctx, f)
		}
		prior, err := in.record(f)
		if err != nil {
			return err
		}
		ack, err := connection.NewFrame(ackType, contracts.RuntimeEventAck{EventID: f.ID})
		if err != nil {
			return err
		}
		if err := send(ctx, ack); err != nil {
			return err
		}
		if prior == stateDispatching || prior == stateDone {
			return nil
		}
		if err := in.set(f.ID, stateDispatching); err != nil {
			return err
		}
		if err := dispatch(ctx, f); err != nil {
			return err
		}
		return in.set(f.ID, stateDone)
	}
}

// AckAfter handles frames whose ack must mean "applied", not "recorded". A
// frame whose type is in types is recorded and handed to run with a done
// callback; the handler returns at once, so a slow run never blocks the read
// loop. done marks the record finished and then acks it. A frame that is not
// finished is run again when it is re-sent, so the work is at least once:
// run must be idempotent and must call done once it has applied the frame, even
// when there was nothing to apply. A finished frame is only re-acked. Other
// frames go to next.
//
// done marks the record before it sends, so a dropped connection cannot make a
// finished frame run again. A failed ack send is logged by the caller's send
// and the server's resend gets the re-ack.
func (in *Inbox) AckAfter(types map[string]bool, send func(context.Context, contracts.Frame) error, run func(context.Context, contracts.Frame, func()) error, next connection.Handler) connection.Handler {
	return func(ctx context.Context, f contracts.Frame) error {
		if !types[f.Type] {
			return next(ctx, f)
		}
		prior, err := in.record(f)
		if err != nil {
			return err
		}
		ack, err := connection.NewFrame(ackType, contracts.RuntimeEventAck{EventID: f.ID})
		if err != nil {
			return err
		}
		if prior == stateDone {
			return send(ctx, ack)
		}
		var once sync.Once
		done := func() {
			once.Do(func() {
				if err := in.set(f.ID, stateDone); err != nil {
					return
				}
				_ = send(context.WithoutCancel(ctx), ack)
			})
		}
		return run(ctx, f, done)
	}
}

// record stores f as received unless it is already known, and returns the
// state it found, or "" for a new frame.
func (in *Inbox) record(f contracts.Frame) (state, error) {
	var prior state
	err := in.db.Update(func(tx *bolt.Tx) error {
		b, err := tx.CreateBucketIfNotExists(bucket)
		if err != nil {
			return err
		}
		if v := b.Get([]byte(f.ID)); v != nil {
			var r record
			if err := json.Unmarshal(v, &r); err != nil {
				return err
			}
			prior = r.State
			return nil
		}
		return put(b, record{State: stateReceived, Frame: f, ReceivedAt: now()})
	})
	if err != nil {
		return "", fmt.Errorf("inbox: record %s: %w", f.ID, err)
	}
	return prior, nil
}

func (in *Inbox) set(id string, s state) error {
	err := in.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(bucket)
		if b == nil {
			return errors.New("no such record")
		}
		v := b.Get([]byte(id))
		if v == nil {
			return errors.New("no such record")
		}
		var r record
		if err := json.Unmarshal(v, &r); err != nil {
			return err
		}
		r.State = s
		if s == stateDone {
			t := now()
			r.DoneAt = &t
		}
		return put(b, r)
	})
	if err != nil {
		return fmt.Errorf("inbox: mark %s %s: %w", id, s, err)
	}
	return nil
}

func put(b *bolt.Bucket, r record) error {
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return b.Put([]byte(r.Frame.ID), raw)
}
