package integrations

import (
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)

func TestHealthStatus(t *testing.T) {
	tests := []struct {
		name   string
		health Health
		want   Status
	}{
		{name: "clean install is healthy", health: Health{}, want: StatusHealthy},
		{name: "an event alone is healthy", health: Health{LastEventAt: &t0}, want: StatusHealthy},
		{name: "a failed forward is degraded", health: Health{LastErrorAt: &t0, LastErrorCode: ErrCodePostFailed}, want: StatusDegraded},
		{name: "a revoked token is revoked", health: Health{RevokedAt: &t0}, want: StatusRevoked},
		{
			name:   "revoked wins over a failure",
			health: Health{RevokedAt: &t0, LastErrorAt: &t0, LastErrorCode: ErrCodePostFailed},
			want:   StatusRevoked,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.health.Status(); got != tt.want {
				t.Fatalf("Status() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestHealthRecording(t *testing.T) {
	later := t0.Add(time.Minute)
	tests := []struct {
		name   string
		start  Health
		apply  func(*Health)
		want   Health
		status Status
	}{
		{
			name:  "accepted event sets the last event time",
			apply: func(h *Health) { h.RecordEvent(t0, "message") },
			want:  Health{LastEventAt: &t0},
		},
		{
			name:   "tokens_revoked revokes",
			apply:  func(h *Health) { h.RecordEvent(t0, "tokens_revoked") },
			want:   Health{LastEventAt: &t0, RevokedAt: &t0},
			status: StatusRevoked,
		},
		{
			name:   "app_uninstalled revokes",
			apply:  func(h *Health) { h.RecordEvent(t0, "app_uninstalled") },
			want:   Health{LastEventAt: &t0, RevokedAt: &t0},
			status: StatusRevoked,
		},
		{
			name:   "a failure degrades and keeps the code",
			apply:  func(h *Health) { h.RecordFailure(t0, ErrCodePostFailed) },
			want:   Health{LastErrorAt: &t0, LastErrorCode: ErrCodePostFailed},
			status: StatusDegraded,
		},
		{
			name:   "a later success clears the error",
			start:  Health{LastErrorAt: &t0, LastErrorCode: ErrCodePostFailed},
			apply:  func(h *Health) { h.RecordSuccess() },
			want:   Health{},
			status: StatusHealthy,
		},
		{
			name:   "a success does not clear a revocation",
			start:  Health{RevokedAt: &t0},
			apply:  func(h *Health) { h.RecordSuccess() },
			want:   Health{RevokedAt: &t0},
			status: StatusRevoked,
		},
		{
			name:  "an event keeps the newest time",
			start: Health{LastEventAt: &t0},
			apply: func(h *Health) { h.RecordEvent(later, "message") },
			want:  Health{LastEventAt: &later},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := tt.start
			tt.apply(&h)
			if !sameHealth(h, tt.want) {
				t.Fatalf("health = %+v, want %+v", h, tt.want)
			}
			if tt.status != "" && h.Status() != tt.status {
				t.Fatalf("status = %q, want %q", h.Status(), tt.status)
			}
		})
	}
}

func sameHealth(a, b Health) bool {
	return sameTime(a.RevokedAt, b.RevokedAt) && sameTime(a.LastEventAt, b.LastEventAt) &&
		sameTime(a.LastErrorAt, b.LastErrorAt) && a.LastErrorCode == b.LastErrorCode
}

func sameTime(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}
