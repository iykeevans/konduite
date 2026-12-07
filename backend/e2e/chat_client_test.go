//go:build integration

package e2e_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/packages/chat"
)

func TestChatClientReceivesATeammatesMessageLive(t *testing.T) {
	s := newStack(t)
	conv := s.conversation()
	rt := s.register("alice-laptop")
	client := &chat.Client{BaseURL: s.srv.URL, Token: func(ctx context.Context) (string, error) {
		tok, err := s.rts.Exchange(ctx, rt.RefreshCredential)
		return tok.Token, err
	}}

	ctx, cancel := context.WithCancel(t.Context())
	ready, got, done := make(chan struct{}, 8), make(chan chat.Incoming, 8), make(chan error, 1)
	go func() {
		done <- client.Subscribe(ctx, chat.SubscribeOptions{Ready: func() { ready <- struct{}{} }},
			func(in chat.Incoming) { got <- in })
	}()
	t.Cleanup(func() { cancel(); <-done })
	await(t, ready, "subscription ready")

	if _, err := client.Send(within(t), conv.String(), "mine"); err != nil {
		t.Fatal(err)
	}
	s.post("bob", conv, uuid.NewString(), "from bob")

	in := await(t, got, "bob's message")
	if in.Message.Content != "from bob" || in.Message.Sender.ID != s.bob.ID.String() || in.Conversation.ID != conv.String() {
		t.Fatalf("incoming = %+v", in)
	}
}
