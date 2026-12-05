package integrations

import (
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// Slack sends Retry-After in seconds. A missing or unreadable value gets the
// conservative default, and a huge one is capped so a bad header cannot park a
// workspace for days.
const (
	defaultRetryAfter = 60 * time.Second
	maxRetryAfter     = time.Hour
)

// RateLimitedError says Slack (or the platform's own backoff window) refused
// a call for now. The send is not lost: the caller returns the error so the
// message is redelivered after RetryAfter.
type RateLimitedError struct {
	RetryAfter time.Duration
}

func (e *RateLimitedError) Error() string {
	return "integrations: slack rate limit, retry after " + e.RetryAfter.String()
}

// ParseRetryAfter reads a Retry-After header value. "0" means retry now.
func ParseRetryAfter(header string) time.Duration {
	secs, err := strconv.Atoi(strings.TrimSpace(header))
	if err != nil || secs < 0 {
		return defaultRetryAfter
	}
	d := time.Duration(secs) * time.Second
	if d > maxRetryAfter {
		return maxRetryAfter
	}
	return d
}

// RateLimiter keeps one backoff window per workspace. It is in-process: each
// worker replica keeps its own windows.
type RateLimiter struct {
	now   func() time.Time
	mu    sync.Mutex
	until map[uuid.UUID]time.Time
}

// NewRateLimiter returns a RateLimiter that reads time from now.
func NewRateLimiter(now func() time.Time) *RateLimiter {
	return &RateLimiter{now: now, until: map[uuid.UUID]time.Time{}}
}

// Block extends workspaceID's window to d from now. A shorter window never
// shortens one already running.
func (l *RateLimiter) Block(workspaceID uuid.UUID, d time.Duration) {
	if d <= 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if t := l.now().Add(d); t.After(l.until[workspaceID]) {
		l.until[workspaceID] = t
	}
}

// Remaining returns how long workspaceID stays blocked, or zero when it is free.
func (l *RateLimiter) Remaining(workspaceID uuid.UUID) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	t, ok := l.until[workspaceID]
	if !ok {
		return 0
	}
	if d := t.Sub(l.now()); d > 0 {
		return d
	}
	delete(l.until, workspaceID)
	return 0
}
