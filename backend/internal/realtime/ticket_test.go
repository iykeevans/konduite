package realtime

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
)

func TestTicketsRedeemOnceForTheUserItWasIssuedTo(t *testing.T) {
	now := time.Unix(1000, 0)
	tk := NewTickets(30 * time.Second)
	tk.now = func() time.Time { return now }
	user := auth.Principal{Kind: auth.KindUser, ID: uuid.New()}

	ticket, ttl := tk.Issue(user)
	if ttl != 30*time.Second || len(ticket) < 40 {
		t.Fatalf("ttl %v, ticket length %d", ttl, len(ticket))
	}
	got, ok := tk.Redeem(ticket)
	if !ok || got.ID != user.ID {
		t.Fatalf("Redeem = %v, %v", got, ok)
	}
	if _, ok := tk.Redeem(ticket); ok {
		t.Fatal("a ticket redeemed twice")
	}
}

func TestTicketsRefuseUnknownAndExpired(t *testing.T) {
	now := time.Unix(1000, 0)
	tk := NewTickets(30 * time.Second)
	tk.now = func() time.Time { return now }
	ticket, _ := tk.Issue(auth.Principal{Kind: auth.KindUser, ID: uuid.New()})

	if _, ok := tk.Redeem("nope"); ok {
		t.Fatal("unknown ticket accepted")
	}
	now = now.Add(31 * time.Second)
	if _, ok := tk.Redeem(ticket); ok {
		t.Fatal("expired ticket accepted")
	}
}

func TestTicketsSweepExpiredOnIssue(t *testing.T) {
	now := time.Unix(1000, 0)
	tk := NewTickets(time.Second)
	tk.now = func() time.Time { return now }
	for range 5 {
		tk.Issue(auth.Principal{Kind: auth.KindUser, ID: uuid.New()})
	}
	now = now.Add(10 * time.Second)
	tk.Issue(auth.Principal{Kind: auth.KindUser, ID: uuid.New()})
	if n := len(tk.byHash); n != 1 {
		t.Fatalf("%d tickets kept, want 1", n)
	}
}
