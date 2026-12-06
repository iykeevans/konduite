package inbox

import (
	"context"
	"fmt"

	bolt "go.etcd.io/bbolt"
)

// sessionsBucket maps a conversation and agent to the provider session the
// agent last ran in there. The value is a provider session id, which can hold
// prompt text: it stays in this file and is never logged.
var sessionsBucket = []byte("sessions")

func sessionKey(conversationID, agentID string) []byte {
	return []byte(conversationID + "\x00" + agentID)
}

// Session returns the stored provider session for the pair, if any.
func (in *Inbox) Session(_ context.Context, conversationID, agentID string) (string, bool, error) {
	var out string
	var found bool
	err := in.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket(sessionsBucket)
		if b == nil {
			return nil
		}
		if v := b.Get(sessionKey(conversationID, agentID)); v != nil {
			out, found = string(v), true
		}
		return nil
	})
	if err != nil {
		return "", false, fmt.Errorf("inbox: read session: %w", err)
	}
	return out, found, nil
}

// SetSession replaces the stored provider session for the pair.
func (in *Inbox) SetSession(_ context.Context, conversationID, agentID, sessionID string) error {
	err := in.db.Update(func(tx *bolt.Tx) error {
		b, err := tx.CreateBucketIfNotExists(sessionsBucket)
		if err != nil {
			return err
		}
		return b.Put(sessionKey(conversationID, agentID), []byte(sessionID))
	})
	if err != nil {
		return fmt.Errorf("inbox: store session: %w", err)
	}
	return nil
}
