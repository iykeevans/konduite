package trust_test

import (
	"testing"

	"github.com/iykeevans/konduite/backend/internal/trust"
)

func TestOnlyThePlatformIsTrusted(t *testing.T) {
	cases := []struct {
		origin    trust.Origin
		untrusted bool
	}{
		{trust.Platform, false},
		{trust.User, true},
		{trust.Agent, true},
		{trust.Runtime, true},
		{trust.Slack, true},
		{"", true},
		{"admin", true},
	}
	for _, tc := range cases {
		if got := tc.origin.Untrusted(); got != tc.untrusted {
			t.Errorf("Origin %q Untrusted() = %v, want %v", tc.origin, got, tc.untrusted)
		}
	}
}
