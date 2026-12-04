package notifications

import (
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/conversations"
	"github.com/iykeevans/konduite/backend/internal/events"
	"github.com/iykeevans/konduite/backend/internal/platform/nats"
)

func TestMessageRecipientsAreTheOtherUsers(t *testing.T) {
	sender, other, third, agent := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	participants := []participant{
		{Kind: conversations.KindUser, ID: sender},
		{Kind: conversations.KindUser, ID: other},
		{Kind: conversations.KindAgent, ID: agent},
		{Kind: conversations.KindUser, ID: third},
		{Kind: conversations.KindRuntime, ID: sender},
	}
	got := messageRecipients(conversations.KindUser, sender, participants)
	if want := []uuid.UUID{other, third}; !slices.Equal(got, want) {
		t.Fatalf("recipients = %v, want %v", got, want)
	}
}

func TestAnAgentSenderNotifiesEveryUserIncludingTheOneWithTheSameID(t *testing.T) {
	user, agent := uuid.New(), uuid.New()
	participants := []participant{{Kind: conversations.KindUser, ID: user}, {Kind: conversations.KindAgent, ID: agent}}
	got := messageRecipients(conversations.KindAgent, agent, participants)
	if want := []uuid.UUID{user}; !slices.Equal(got, want) {
		t.Fatalf("recipients = %v, want %v", got, want)
	}
}

func TestEveryRuleIsWellFormedAndSubscribed(t *testing.T) {
	spec := ConsumerSpec(nil)
	for eventType, rule := range rules {
		if rule.Resolve == nil {
			t.Errorf("rule %s has no Resolve", eventType)
		}
		if !slices.Contains(spec.FilterSubjects, events.Subject(eventType)) {
			t.Errorf("consumer does not subscribe to %s", eventType)
		}
	}
	if len(spec.FilterSubjects) != len(rules) {
		t.Errorf("filter subjects = %v for %d rules", spec.FilterSubjects, len(rules))
	}
}

func TestHandleDeadLettersEventsItCannotUse(t *testing.T) {
	c := NewConsumer(nil, nil)
	for name, data := range map[string][]byte{
		"not json":       []byte("nope"),
		"schema failure": []byte(`{"type":"message.created"}`),
	} {
		err := c.Handle(t.Context(), nats.Delivery{Data: data})
		if !nats.IsPermanent(err) {
			t.Errorf("%s: err = %v, want permanent", name, err)
		}
	}
}
