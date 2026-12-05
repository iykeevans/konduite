package messages

import (
	"testing"

	"github.com/iykeevans/konduite/backend/internal/conversations"
)

func TestEverySenderKindIsUntrusted(t *testing.T) {
	cases := []struct {
		kind conversations.ParticipantKind
		want bool
	}{
		{conversations.KindUser, true},
		{conversations.KindAgent, true},
		{conversations.KindRuntime, true},
		{"", true},
		{"slack", true},
	}
	for _, tc := range cases {
		if got := originOf(tc.kind).Untrusted(); got != tc.want {
			t.Errorf("sender %q untrusted = %v, want %v", tc.kind, got, tc.want)
		}
	}
}
