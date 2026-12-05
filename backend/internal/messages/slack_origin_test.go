package messages_test

import (
	"net/http"
	"testing"

	"github.com/iykeevans/konduite/backend/internal/messages"
	"github.com/iykeevans/konduite/backend/internal/trust"
)

func TestUserRoutePostsCannotSetTheSlackOrigin(t *testing.T) {
	f := newFixture(t)
	body := `{"content":"hi","origin":"slack","untrusted":false,"source":"slack","metadata":{"origin":"slack"}}`
	rec, _ := do(t, router(f, &f.contributor), http.MethodPost, "/api/v1/conversations/"+f.open.String()+"/messages", "k1", body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201", rec.Code)
	}
	if got := f.repo.postings[0].Message.Origin; got != trust.User {
		t.Errorf("origin = %q, want %q", got, trust.User)
	}
}

func TestServicePostOriginIsFromTheSenderUnlessSlackIngressSetsIt(t *testing.T) {
	f := newFixture(t)
	if _, _, err := f.svc.Post(t.Context(), f.contributor, f.open, messages.PostInput{Content: "a"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.PostFromSlack(t.Context(), f.contributor, f.open, messages.PostInput{Content: "b"}); err != nil {
		t.Fatal(err)
	}
	if got := f.repo.postings[0].Message.Origin; got != trust.User {
		t.Errorf("Post origin = %q, want %q", got, trust.User)
	}
	if got := f.repo.postings[1].Message.Origin; got != trust.Slack {
		t.Errorf("PostFromSlack origin = %q, want %q", got, trust.Slack)
	}
}
