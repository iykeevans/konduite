package claudecode

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/iykeevans/konduite/runtime/internal/adapters"
)

func writeSession(t *testing.T, dir, id, body string, mtime time.Time) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, id+".jsonl")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, mtime, mtime); err != nil {
		t.Fatal(err)
	}
}

func newListing(t *testing.T, workDir string) (*Adapter, string) {
	t.Helper()
	root := t.TempDir()
	a, _ := newFake()
	a.SetSessionStore(root, workDir)
	return a, filepath.Join(root, projectDirName(workDir))
}

func TestProjectDirName(t *testing.T) {
	tests := map[string]string{
		"/Users/me/Documents/projects/konduite": "-Users-me-Documents-projects-konduite",
		"/Users/me/p/.claude/worktrees/x":       "-Users-me-p--claude-worktrees-x",
	}
	for in, want := range tests {
		if got := projectDirName(in); got != want {
			t.Errorf("projectDirName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestListSessions(t *testing.T) {
	now := time.Now()
	a, dir := newListing(t, "/work/proj")
	writeSession(t, dir, "old", `{"type":"mode","mode":"normal"}`+"\n"+`{"type":"ai-title","aiTitle":"First title","sessionId":"old"}`+"\n"+`{"type":"ai-title","aiTitle":"Final title","sessionId":"old"}`+"\n", now.Add(-2*time.Hour))
	writeSession(t, dir, "new", `{"type":"user","message":{"role":"user","content":"hi"}}`+"\n", now.Add(-time.Minute))
	writeSession(t, dir, "broken", "not json\n"+`{"type":"ai-title","aiTitle":"Kept","sessionId":"broken"}`+"\n", now.Add(-time.Hour))
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "dir.jsonl"), 0o700); err != nil {
		t.Fatal(err)
	}

	got, err := a.ListSessions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []adapters.SessionInfo{{ID: "new"}, {ID: "broken", Title: "Kept"}, {ID: "old", Title: "Final title"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ListSessions() = %+v, want %+v", got, want)
	}
}

func TestListSessionsMissingDir(t *testing.T) {
	a, _ := newListing(t, "/work/none")
	got, err := a.ListSessions(context.Background())
	if err != nil || len(got) != 0 {
		t.Errorf("ListSessions() = %v, %v; want empty, nil", got, err)
	}
}

func TestListSessionsOtherProjectIgnored(t *testing.T) {
	a, dir := newListing(t, "/work/a")
	writeSession(t, filepath.Join(filepath.Dir(dir), projectDirName("/work/b")), "other", "{}\n", time.Now())
	got, err := a.ListSessions(context.Background())
	if err != nil || len(got) != 0 {
		t.Errorf("ListSessions() = %v, %v; want empty, nil", got, err)
	}
}

func TestListSessionsCapped(t *testing.T) {
	a, dir := newListing(t, "/work/many")
	base := time.Now().Add(-time.Hour)
	for i := 0; i < maxListedSessions+5; i++ {
		writeSession(t, dir, fmt.Sprintf("s%04d", i), "{}\n", base.Add(time.Duration(i)*time.Second))
	}
	got, err := a.ListSessions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != maxListedSessions {
		t.Fatalf("len = %d, want %d", len(got), maxListedSessions)
	}
	if got[0].ID != fmt.Sprintf("s%04d", maxListedSessions+4) {
		t.Errorf("first = %q, want the newest", got[0].ID)
	}
}

func TestListSessionsCanceled(t *testing.T) {
	a, dir := newListing(t, "/work/c")
	writeSession(t, dir, "s", "{}\n", time.Now())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := a.ListSessions(ctx); err == nil {
		t.Error("ListSessions() with canceled ctx returned nil error")
	}
}

func TestListSessionsLongLine(t *testing.T) {
	a, dir := newListing(t, "/work/long")
	body := `{"type":"assistant","text":"` + strings.Repeat("a", 3<<20) + `"}` + "\n" + `{"type":"ai-title","aiTitle":"After big line"}` + "\n"
	writeSession(t, dir, "big", body, time.Now())
	got, err := a.ListSessions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Title != "After big line" {
		t.Errorf("ListSessions() = %+v", got)
	}
}

func TestCapabilitiesSessionList(t *testing.T) {
	a, _ := newFake()
	if !a.Capabilities().SupportsSessionList {
		t.Error("SupportsSessionList = false")
	}
	var _ adapters.SessionLister = a
}
