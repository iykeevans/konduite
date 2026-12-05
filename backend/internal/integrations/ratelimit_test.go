package integrations

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestParseRetryAfter(t *testing.T) {
	tests := map[string]struct {
		header string
		want   time.Duration
	}{
		"seconds":          {header: "7", want: 7 * time.Second},
		"padded seconds":   {header: " 12 ", want: 12 * time.Second},
		"zero retries now": {header: "0", want: 0},
		"missing":          {header: "", want: defaultRetryAfter},
		"negative":         {header: "-3", want: defaultRetryAfter},
		"not a number":     {header: "soon", want: defaultRetryAfter},
		"http date":        {header: "Wed, 21 Oct 2026 07:28:00 GMT", want: defaultRetryAfter},
		"capped":           {header: "99999", want: maxRetryAfter},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := ParseRetryAfter(tt.header); got != tt.want {
				t.Errorf("ParseRetryAfter(%q) = %v, want %v", tt.header, got, tt.want)
			}
		})
	}
}

func TestRateLimiterBlocksOnlyTheWorkspaceInItsWindow(t *testing.T) {
	now := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	l := NewRateLimiter(clock)
	ws1, ws2 := uuid.New(), uuid.New()

	l.Block(ws1, 10*time.Second)
	if got := l.Remaining(ws1); got != 10*time.Second {
		t.Fatalf("ws1 remaining = %v, want 10s", got)
	}
	if got := l.Remaining(ws2); got != 0 {
		t.Errorf("ws2 remaining = %v, want 0 (other workspace must not be blocked)", got)
	}

	now = now.Add(4 * time.Second)
	if got := l.Remaining(ws1); got != 6*time.Second {
		t.Errorf("after 4s remaining = %v, want 6s", got)
	}

	l.Block(ws1, 2*time.Second)
	if got := l.Remaining(ws1); got != 6*time.Second {
		t.Errorf("a shorter block shortened the window: remaining = %v", got)
	}

	now = now.Add(6 * time.Second)
	if got := l.Remaining(ws1); got != 0 {
		t.Errorf("after the window remaining = %v, want 0", got)
	}

	l.Block(ws2, 0)
	if got := l.Remaining(ws2); got != 0 {
		t.Errorf("zero block remaining = %v, want 0", got)
	}
}
