package realtime

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"sync"
	"time"

	"github.com/iykeevans/konduite/backend/internal/auth"
)

type ticket struct {
	principal auth.Principal
	expires   time.Time
}

// Tickets issues short-lived, single-use credentials for opening the
// dashboard socket. A browser cannot set an Authorization header on a
// WebSocket and the JWT must stay out of URLs, so the signed-in user trades
// the JWT for a ticket over normal HTTP and sends the ticket as the socket's
// first frame.
//
// Tickets live in this process's memory, keyed by hash: a ticket works only
// against the API instance that issued it, so more than one instance needs
// sticky routing for /api/v1/ws/tickets and /api/v1/ws.
type Tickets struct {
	ttl time.Duration
	now func() time.Time

	mu        sync.Mutex
	byHash    map[[32]byte]ticket
	lastSweep time.Time
}

// NewTickets returns a store whose tickets live for ttl.
func NewTickets(ttl time.Duration) *Tickets {
	return &Tickets{ttl: ttl, now: time.Now, byHash: map[[32]byte]ticket{}}
}

// Issue returns a new ticket for p and how long it stays valid.
func (t *Tickets) Issue(p auth.Principal) (string, time.Duration) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		panic("realtime: no randomness: " + err.Error())
	}
	value := base64.RawURLEncoding.EncodeToString(raw)
	now := t.now()

	t.mu.Lock()
	defer t.mu.Unlock()
	if now.Sub(t.lastSweep) >= time.Second {
		for h, tk := range t.byHash {
			if !now.Before(tk.expires) {
				delete(t.byHash, h)
			}
		}
		t.lastSweep = now
	}
	t.byHash[sha256.Sum256([]byte(value))] = ticket{principal: p, expires: now.Add(t.ttl)}
	return value, t.ttl
}

// Redeem consumes value and returns the principal it was issued to. A ticket
// that is unknown, expired or already used reports false.
func (t *Tickets) Redeem(value string) (auth.Principal, bool) {
	h := sha256.Sum256([]byte(value))
	t.mu.Lock()
	defer t.mu.Unlock()
	tk, ok := t.byHash[h]
	if !ok {
		return auth.Principal{}, false
	}
	delete(t.byHash, h)
	if !t.now().Before(tk.expires) {
		return auth.Principal{}, false
	}
	return tk.principal, true
}
