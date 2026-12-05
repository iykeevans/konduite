package inbox

import (
	"fmt"

	bolt "go.etcd.io/bbolt"
)

// runsBucket keeps the executions this runtime has started and not finished,
// keyed by delivery id. A record is written before the adapter starts and
// removed after the run's final status report is stored, so one that is still
// here at startup belongs to a run the previous process lost.
var runsBucket = []byte("runs")

// PutRun stores a started execution's record, replacing any earlier one for the id.
func (in *Inbox) PutRun(deliveryID string, record []byte) error {
	err := in.db.Update(func(tx *bolt.Tx) error {
		b, err := tx.CreateBucketIfNotExists(runsBucket)
		if err != nil {
			return err
		}
		return b.Put([]byte(deliveryID), record)
	})
	if err != nil {
		return fmt.Errorf("inbox: run %s: %w", deliveryID, err)
	}
	return nil
}

// DeleteRun removes a finished execution's record. An unknown id is not an error.
func (in *Inbox) DeleteRun(deliveryID string) error {
	err := in.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(runsBucket)
		if b == nil {
			return nil
		}
		return b.Delete([]byte(deliveryID))
	})
	if err != nil {
		return fmt.Errorf("inbox: drop run %s: %w", deliveryID, err)
	}
	return nil
}

// Runs returns every stored run record by delivery id. The values are copies.
func (in *Inbox) Runs() (map[string][]byte, error) {
	out := map[string][]byte{}
	err := in.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket(runsBucket)
		if b == nil {
			return nil
		}
		return b.ForEach(func(k, v []byte) error {
			out[string(k)] = append([]byte(nil), v...)
			return nil
		})
	})
	if err != nil {
		return nil, fmt.Errorf("inbox: list runs: %w", err)
	}
	return out, nil
}
