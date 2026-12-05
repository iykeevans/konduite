package sessionreport

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/iykeevans/konduite/packages/contracts"
	"github.com/iykeevans/konduite/runtime/internal/adapters"
	"github.com/iykeevans/konduite/runtime/internal/connection"
	"github.com/iykeevans/konduite/runtime/internal/discovery"
)

var at = time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)

func now() time.Time { return at }

type lister struct {
	sessions []adapters.SessionInfo
	err      error
	block    bool
}

func (l *lister) ListSessions(ctx context.Context) ([]adapters.SessionInfo, error) {
	if l.block {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return l.sessions, l.err
}

// sender records the frames it accepts. fail returns an error for a frame type.
type sender struct {
	mu     sync.Mutex
	frames []contracts.Frame
	fail   error
}

func (s *sender) Send(_ context.Context, f contracts.Frame) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail != nil {
		return s.fail
	}
	s.frames = append(s.frames, f)
	return nil
}

func (s *sender) got(t *testing.T) []contracts.RuntimeSessionDiscovered {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []contracts.RuntimeSessionDiscovered
	for _, f := range s.frames {
		if f.Type != "runtime.session.discovered" {
			t.Fatalf("frame type = %q", f.Type)
		}
		var d contracts.RuntimeSessionDiscovered
		if err := json.Unmarshal(f.Data, &d); err != nil {
			t.Fatal(err)
		}
		out = append(out, d)
	}
	return out
}

type senderFunc func(context.Context, contracts.Frame) error

func (f senderFunc) Send(ctx context.Context, fr contracts.Frame) error { return f(ctx, fr) }

func quietLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func announced(providers ...string) []contracts.AnnouncedAgent {
	out := make([]contracts.AnnouncedAgent, 0, len(providers))
	for _, p := range providers {
		out = append(out, contracts.AnnouncedAgent{Provider: p, Name: p})
	}
	return out
}

func ptr(s string) *string { return &s }

func TestReportSendsOneDiscoveredFramePerSession(t *testing.T) {
	s := &sender{}
	listers := map[string]adapters.SessionLister{
		"claude_code": &lister{sessions: []adapters.SessionInfo{
			{ID: "s1", Title: "first"},
			{ID: "s2"},
		}},
	}
	Report(context.Background(), quietLog(), time.Second, now, announced("claude_code"), listers, s)

	got := s.got(t)
	if len(got) != 2 {
		t.Fatalf("frames = %d, want 2", len(got))
	}
	want := []contracts.RuntimeSessionDiscovered{
		{Provider: "claude_code", AgentName: "claude_code", SessionID: "s1", Status: "idle", ObservedAt: at, Title: ptr("first")},
		{Provider: "claude_code", AgentName: "claude_code", SessionID: "s2", Status: "idle", ObservedAt: at},
	}
	for i := range want {
		g := got[i]
		if g.Provider != want[i].Provider || g.AgentName != want[i].AgentName ||
			g.SessionID != want[i].SessionID || g.Status != want[i].Status || !g.ObservedAt.Equal(want[i].ObservedAt) {
			t.Errorf("frame %d = %+v, want %+v", i, g, want[i])
		}
		if (g.Title == nil) != (want[i].Title == nil) || (g.Title != nil && *g.Title != *want[i].Title) {
			t.Errorf("frame %d title = %v, want %v", i, g.Title, want[i].Title)
		}
	}
}

func TestReportSkipsAgentsThatCannotList(t *testing.T) {
	s := &sender{}
	listers := map[string]adapters.SessionLister{
		"claude_code": &lister{sessions: []adapters.SessionInfo{{ID: "s1"}}},
	}
	Report(context.Background(), quietLog(), time.Second, now, announced("echo", "claude_code"), listers, s)
	if got := s.got(t); len(got) != 1 || got[0].Provider != "claude_code" {
		t.Fatalf("frames = %+v, want one for claude_code", got)
	}
}

func TestReportSendsNothingWhenNoAgentIsAnnounced(t *testing.T) {
	s := &sender{}
	listers := map[string]adapters.SessionLister{
		"claude_code": &lister{sessions: []adapters.SessionInfo{{ID: "s1"}}},
	}
	Report(context.Background(), quietLog(), time.Second, now, nil, listers, s)
	if got := s.got(t); len(got) != 0 {
		t.Fatalf("frames = %d, want 0", len(got))
	}
}

func TestReportListingErrorOrTimeoutSendsNothingAndKeepsGoing(t *testing.T) {
	cases := []struct {
		name   string
		lister adapters.SessionLister
	}{
		{"error", &lister{err: errors.New("boom")}},
		{"timeout", &lister{block: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := &sender{}
			listers := map[string]adapters.SessionLister{
				"claude_code": tc.lister,
				"other":       &lister{sessions: []adapters.SessionInfo{{ID: "o1"}}},
			}
			Report(context.Background(), quietLog(), 10*time.Millisecond, now, announced("claude_code", "other"), listers, s)
			got := s.got(t)
			if len(got) != 1 || got[0].Provider != "other" {
				t.Fatalf("frames = %+v, want only the healthy agent", got)
			}
		})
	}
}

func TestSessionFramesFollowSchemaLimits(t *testing.T) {
	long := strings.Repeat("é", 201)
	cases := []struct {
		name      string
		info      adapters.SessionInfo
		wantSent  bool
		wantTitle string
	}{
		{"empty id is skipped", adapters.SessionInfo{ID: ""}, false, ""},
		{"id of 256 characters is kept", adapters.SessionInfo{ID: strings.Repeat("a", 256)}, true, ""},
		{"id of 257 characters is skipped", adapters.SessionInfo{ID: strings.Repeat("a", 257)}, false, ""},
		{"title is cut to 200 characters, not bytes", adapters.SessionInfo{ID: "s", Title: long}, true, strings.Repeat("é", 200)},
		{"empty title is omitted", adapters.SessionInfo{ID: "s", Title: ""}, true, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := &sender{}
			listers := map[string]adapters.SessionLister{"claude_code": &lister{sessions: []adapters.SessionInfo{tc.info}}}
			Report(context.Background(), quietLog(), time.Second, now, announced("claude_code"), listers, s)
			got := s.got(t)
			if !tc.wantSent {
				if len(got) != 0 {
					t.Fatalf("sent %d frames, want none", len(got))
				}
				return
			}
			if len(got) != 1 {
				t.Fatalf("sent %d frames, want 1", len(got))
			}
			if tc.wantTitle == "" {
				if got[0].Title != nil {
					t.Errorf("title = %q, want omitted", *got[0].Title)
				}
			} else if got[0].Title == nil || *got[0].Title != tc.wantTitle {
				t.Errorf("title mismatch, want %d characters", len([]rune(tc.wantTitle)))
			}
		})
	}
}

func TestReportCapsSessionsPerAgent(t *testing.T) {
	infos := make([]adapters.SessionInfo, maxSessionsPerAgent+5)
	for i := range infos {
		infos[i] = adapters.SessionInfo{ID: "s" + strconv.Itoa(i)}
	}
	s := &sender{}
	listers := map[string]adapters.SessionLister{"claude_code": &lister{sessions: infos}}
	Report(context.Background(), quietLog(), time.Second, now, announced("claude_code"), listers, s)
	if got := len(s.got(t)); got != maxSessionsPerAgent {
		t.Fatalf("sent %d frames, want %d", got, maxSessionsPerAgent)
	}
}

func TestReportStopsWhenConnectionClosed(t *testing.T) {
	calls := 0
	send := senderFunc(func(context.Context, contracts.Frame) error {
		calls++
		return connection.ErrClosed
	})
	listers := map[string]adapters.SessionLister{"claude_code": &lister{sessions: []adapters.SessionInfo{{ID: "s1"}, {ID: "s2"}}}}
	Report(context.Background(), quietLog(), time.Second, now, announced("claude_code", "other"), listers, send)
	if calls != 1 {
		t.Fatalf("Send called %d times after close, want 1", calls)
	}
}

func TestReportKeepsGoingAfterAFrameIsRefused(t *testing.T) {
	s := &sender{}
	calls := 0
	send := senderFunc(func(ctx context.Context, f contracts.Frame) error {
		calls++
		if calls == 1 {
			return errors.New("refused")
		}
		return s.Send(ctx, f)
	})
	listers := map[string]adapters.SessionLister{"claude_code": &lister{sessions: []adapters.SessionInfo{{ID: "s1"}, {ID: "s2"}}}}
	Report(context.Background(), quietLog(), time.Second, now, announced("claude_code"), listers, send)
	if calls != 2 || len(s.got(t)) != 1 {
		t.Fatalf("calls = %d, sent = %d, want 2 and 1", calls, len(s.got(t)))
	}
}

type detector struct {
	provider string
	caps     adapters.Capabilities
	lister   bool
}

func (d *detector) Provider() string                    { return d.provider }
func (d *detector) Capabilities() adapters.Capabilities { return d.caps }
func (d *detector) Detect(context.Context) (adapters.Detection, error) {
	return adapters.Detection{Installed: true}, nil
}

type listingDetector struct{ *detector }

func (listingDetector) ListSessions(context.Context) ([]adapters.SessionInfo, error) { return nil, nil }

func TestListersKeepsOnlyAdaptersThatDeclareSessionListing(t *testing.T) {
	listing := adapters.Capabilities{SupportsSessionList: true}
	ds := []discovery.Detector{
		listingDetector{&detector{provider: "claude_code", caps: listing}},
		listingDetector{&detector{provider: "undeclared", caps: adapters.Capabilities{}}},
		&detector{provider: "echo", caps: listing},
	}
	got := Listers(ds)
	if len(got) != 1 || got["claude_code"] == nil {
		t.Fatalf("listers = %v, want only claude_code", got)
	}
}
