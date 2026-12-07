package webpush

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
)

type fakeOutbox struct {
	note    Notification
	subs    []Subscription
	dropped []uuid.UUID
}

func (f *fakeOutbox) Notification(context.Context, uuid.UUID) (Notification, error) {
	return f.note, nil
}

func (f *fakeOutbox) Subscriptions(context.Context, uuid.UUID) ([]Subscription, error) {
	return f.subs, nil
}

func (f *fakeOutbox) Drop(_ context.Context, id uuid.UUID) error {
	f.dropped = append(f.dropped, id)
	return nil
}

type fakeAuthz struct{ err error }

func (f fakeAuthz) Can(context.Context, auth.Principal, authz.Action, authz.Resource) error {
	return f.err
}

func note() Notification {
	return Notification{
		WorkspaceID: uuid.New(), UserID: uuid.New(), ConversationID: uuid.New(),
		Title: "Launch", Content: "ship it?", CreatedAt: time.Now(),
	}
}

func TestSendPushesAPreviewThatOpensTheConversation(t *testing.T) {
	n := note()
	n.Content = "first line\nsecond " + strings.Repeat("é", 200)
	store := &fakeOutbox{note: n, subs: []Subscription{{ID: uuid.New()}}}
	var got []byte
	s := NewSender(store, fakeAuthz{}, func(_ context.Context, _ Subscription, payload []byte) (Result, error) {
		got = payload
		return Result{Status: http.StatusCreated}, nil
	}, nil)
	id := uuid.New()

	if err := s.Send(t.Context(), id); err != nil {
		t.Fatal(err)
	}

	var p struct{ Title, Body, URL, Tag string }
	if err := json.Unmarshal(got, &p); err != nil {
		t.Fatal(err)
	}
	wantURL := "/workspaces/" + n.WorkspaceID.String() + "/conversations/" + n.ConversationID.String()
	if p.Title != "New message in Launch" || p.URL != wantURL || p.Tag != id.String() {
		t.Errorf("payload = %+v", p)
	}
	if utf8.RuneCountInString(p.Body) > 120 || strings.Contains(p.Body, "\n") || !strings.HasPrefix(p.Body, "first line second") {
		t.Errorf("body = %q", p.Body)
	}
}

func TestSendSkipsWhatShouldNotBePushed(t *testing.T) {
	read := time.Now()
	tests := []struct {
		name   string
		change func(*Notification)
		authz  error
	}{
		{"already read", func(n *Notification) { n.ReadAt = &read }, nil},
		{"older than an hour, as when push is first switched on", func(n *Notification) { n.CreatedAt = time.Now().Add(-2 * time.Hour) }, nil},
		{"recipient can no longer see the conversation", func(*Notification) {}, errs.NotFound("workspace not found")},
		{"not a message", func(n *Notification) { n.ConversationID = uuid.Nil }, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			n := note()
			tt.change(&n)
			s := NewSender(&fakeOutbox{note: n, subs: []Subscription{{ID: uuid.New()}}}, fakeAuthz{tt.authz},
				func(context.Context, Subscription, []byte) (Result, error) {
					t.Error("pushed")
					return Result{}, nil
				}, nil)

			if err := s.Send(t.Context(), uuid.New()); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSendHandlesThePushServicesAnswer(t *testing.T) {
	tests := []struct {
		name           string
		result         Result
		err            error
		drops, retries bool
	}{
		{"accepted", Result{Status: 201}, nil, false, false},
		{"gone", Result{Status: 410}, nil, true, false},
		{"unknown", Result{Status: 404}, nil, true, false},
		{"rate limited", Result{Status: 429, RetryAfter: time.Minute}, nil, false, true},
		{"server error", Result{Status: 503}, nil, false, true},
		{"network error", Result{}, errors.New("dial"), false, true},
		{"rejected payload is not retried", Result{Status: 400}, nil, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sub := Subscription{ID: uuid.New()}
			store := &fakeOutbox{note: note(), subs: []Subscription{sub}}
			s := NewSender(store, fakeAuthz{}, func(context.Context, Subscription, []byte) (Result, error) {
				return tt.result, tt.err
			}, nil)

			err := s.Send(t.Context(), uuid.New())

			if (err != nil) != tt.retries {
				t.Errorf("err = %v, want retry %v", err, tt.retries)
			}
			if (len(store.dropped) == 1) != tt.drops {
				t.Errorf("dropped = %v, want %v", store.dropped, tt.drops)
			}
		})
	}
}
