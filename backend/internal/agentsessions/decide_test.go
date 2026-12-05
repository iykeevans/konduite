package agentsessions_test

import (
	"strings"
	"testing"
	"time"

	"github.com/iykeevans/konduite/backend/internal/agentsessions"
)

func ptr[T any](v T) *T { return &v }

func TestDecide(t *testing.T) {
	t0 := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	older, newer := t0.Add(-time.Minute), t0.Add(time.Minute)
	stored := func(status agentsessions.Status, title *string) *agentsessions.Session {
		s := &agentsessions.Session{Status: status, Title: title, LastActivityAt: t0}
		if status == agentsessions.StatusEnded {
			s.EndedAt = &t0
		}
		return s
	}
	obs := func(status agentsessions.Status, title *string, at time.Time) agentsessions.Observation {
		return agentsessions.Observation{Status: status, Title: title, ObservedAt: at}
	}

	tests := []struct {
		name       string
		cur        *agentsessions.Session
		obs        agentsessions.Observation
		want       agentsessions.Action
		wantStatus agentsessions.Status
		wantTitle  *string
		wantAt     time.Time
		wantEvent  bool
	}{
		{name: "new session", cur: nil, obs: obs("active", ptr("t"), t0),
			want: agentsessions.ActionInsert, wantStatus: "active", wantTitle: ptr("t"), wantAt: t0, wantEvent: true},
		{name: "new session already ended", cur: nil, obs: obs("ended", nil, t0),
			want: agentsessions.ActionInsert, wantStatus: "ended", wantAt: t0, wantEvent: true},

		{name: "newer status change", cur: stored("active", ptr("t")), obs: obs("idle", nil, newer),
			want: agentsessions.ActionUpdate, wantStatus: "idle", wantTitle: ptr("t"), wantAt: newer, wantEvent: true},
		{name: "same instant status change", cur: stored("active", nil), obs: obs("idle", nil, t0),
			want: agentsessions.ActionUpdate, wantStatus: "idle", wantAt: t0, wantEvent: true},
		{name: "older status change is stale", cur: stored("active", nil), obs: obs("idle", nil, older),
			want: agentsessions.ActionNone},
		{name: "newer observation of same state only touches activity", cur: stored("active", ptr("t")), obs: obs("active", ptr("t"), newer),
			want: agentsessions.ActionUpdate, wantStatus: "active", wantTitle: ptr("t"), wantAt: newer},
		{name: "exact repeat writes nothing", cur: stored("active", ptr("t")), obs: obs("active", ptr("t"), t0),
			want: agentsessions.ActionNone},
		{name: "repeat without title writes nothing", cur: stored("idle", ptr("t")), obs: obs("idle", nil, t0),
			want: agentsessions.ActionNone},
		{name: "title change", cur: stored("active", ptr("a")), obs: obs("active", ptr("b"), t0),
			want: agentsessions.ActionUpdate, wantStatus: "active", wantTitle: ptr("b"), wantAt: t0},
		{name: "title first set", cur: stored("active", nil), obs: obs("active", ptr("b"), t0),
			want: agentsessions.ActionUpdate, wantStatus: "active", wantTitle: ptr("b"), wantAt: t0},
		{name: "older title change is stale", cur: stored("active", ptr("a")), obs: obs("active", ptr("b"), older),
			want: agentsessions.ActionNone},
		{name: "ending", cur: stored("idle", nil), obs: obs("ended", nil, newer),
			want: agentsessions.ActionUpdate, wantStatus: "ended", wantAt: newer, wantEvent: true},

		{name: "ended never reopens to active", cur: stored("ended", nil), obs: obs("active", nil, newer),
			want: agentsessions.ActionNone},
		{name: "ended never reopens to idle", cur: stored("ended", nil), obs: obs("idle", nil, newer),
			want: agentsessions.ActionNone},
		{name: "ended repeat writes nothing", cur: stored("ended", nil), obs: obs("ended", nil, newer),
			want: agentsessions.ActionNone},
		{name: "ended ignores a new title", cur: stored("ended", ptr("a")), obs: obs("ended", ptr("b"), newer),
			want: agentsessions.ActionNone},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := agentsessions.Decide(tt.cur, tt.obs)
			if got.Action != tt.want {
				t.Fatalf("action = %v, want %v", got.Action, tt.want)
			}
			if tt.want == agentsessions.ActionNone {
				return
			}
			if got.Status != tt.wantStatus || got.ActivityAt != tt.wantAt || got.StatusChanged != tt.wantEvent {
				t.Errorf("got status %q at %v changed %v; want %q at %v changed %v",
					got.Status, got.ActivityAt, got.StatusChanged, tt.wantStatus, tt.wantAt, tt.wantEvent)
			}
			if (got.Title == nil) != (tt.wantTitle == nil) || (got.Title != nil && *got.Title != *tt.wantTitle) {
				t.Errorf("title = %v, want %v", got.Title, tt.wantTitle)
			}
		})
	}
}

func TestNormalizeTitle(t *testing.T) {
	long := strings.Repeat("é", 250)
	tests := []struct {
		name string
		in   *string
		want *string
	}{
		{name: "nil", in: nil, want: nil},
		{name: "empty is no title", in: ptr(""), want: nil},
		{name: "blank is no title", in: ptr("  \n"), want: nil},
		{name: "kept as is", in: ptr("fix the build"), want: ptr("fix the build")},
		{name: "capped at 200 characters not bytes", in: &long, want: ptr(strings.Repeat("é", 200))},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := agentsessions.NormalizeTitle(tt.in)
			if (got == nil) != (tt.want == nil) || (got != nil && *got != *tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestClampObserved(t *testing.T) {
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	tests := []struct {
		name string
		at   time.Time
		want time.Time
	}{
		{name: "past is kept", at: now.Add(-time.Hour), want: now.Add(-time.Hour)},
		{name: "small skew is kept", at: now.Add(30 * time.Second), want: now.Add(30 * time.Second)},
		{name: "far future is pulled to now", at: now.Add(24 * time.Hour), want: now},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := agentsessions.ClampObserved(tt.at, now); !got.Equal(tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}
