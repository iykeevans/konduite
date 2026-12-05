package inbox

import (
	"fmt"

	bolt "go.etcd.io/bbolt"
)

// holdsBucket keeps executions held for approval, keyed by delivery id. It is
// separate from the events bucket because a held frame is already marked done
// there: the record must survive that, and only an approval or denial removes it.
var holdsBucket = []byte("holds")

// PutHold stores a held delivery's record, replacing any earlier one for the id.
func (in *Inbox) PutHold(deliveryID string, record []byte) error {
	err := in.db.Update(func(tx *bolt.Tx) error {
		b, err := tx.CreateBucketIfNotExists(holdsBucket)
		if err != nil {
			return err
		}
		return b.Put([]byte(deliveryID), record)
	})
	if err != nil {
		return fmt.Errorf("inbox: hold %s: %w", deliveryID, err)
	}
	return nil
}

// DeleteHold removes a held delivery's record. An unknown id is not an error.
func (in *Inbox) DeleteHold(deliveryID string) error {
	err := in.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(holdsBucket)
		if b == nil {
			return nil
		}
		return b.Delete([]byte(deliveryID))
	})
	if err != nil {
		return fmt.Errorf("inbox: release hold %s: %w", deliveryID, err)
	}
	return nil
}

// Holds returns every stored held-delivery record by delivery id. The values
// are copies, valid after the call.
func (in *Inbox) Holds() (map[string][]byte, error) {
	out := map[string][]byte{}
	err := in.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket(holdsBucket)
		if b == nil {
			return nil
		}
		return b.ForEach(func(k, v []byte) error {
			out[string(k)] = append([]byte(nil), v...)
			return nil
		})
	})
	if err != nil {
		return nil, fmt.Errorf("inbox: list holds: %w", err)
	}
	return out, nil
}
