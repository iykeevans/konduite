package inbox

import (
	"fmt"

	bolt "go.etcd.io/bbolt"
)

// reportsBucket keeps the status reports a runtime has not yet had acked,
// keyed by frame id. A report is written before it is sent and removed when
// the server's execution.status_ack names it, so a connection that drops
// between the two loses nothing: the next connect resends what is left.
var reportsBucket = []byte("reports")

// PutReport stores a status report's frame, replacing any earlier one for the id.
func (in *Inbox) PutReport(frameID string, record []byte) error {
	err := in.db.Update(func(tx *bolt.Tx) error {
		b, err := tx.CreateBucketIfNotExists(reportsBucket)
		if err != nil {
			return err
		}
		return b.Put([]byte(frameID), record)
	})
	if err != nil {
		return fmt.Errorf("inbox: report %s: %w", frameID, err)
	}
	return nil
}

// DeleteReport removes an acked report. An unknown id is not an error.
func (in *Inbox) DeleteReport(frameID string) error {
	err := in.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(reportsBucket)
		if b == nil {
			return nil
		}
		return b.Delete([]byte(frameID))
	})
	if err != nil {
		return fmt.Errorf("inbox: drop report %s: %w", frameID, err)
	}
	return nil
}

// Reports returns every unacked report by frame id. The values are copies.
func (in *Inbox) Reports() (map[string][]byte, error) {
	out := map[string][]byte{}
	err := in.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket(reportsBucket)
		if b == nil {
			return nil
		}
		return b.ForEach(func(k, v []byte) error {
			out[string(k)] = append([]byte(nil), v...)
			return nil
		})
	})
	if err != nil {
		return nil, fmt.Errorf("inbox: list reports: %w", err)
	}
	return out, nil
}
