package inbox_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/iykeevans/konduite/runtime/internal/inbox"
)

func TestSessionsSurviveReopenAndStayScopedToConversationAndAgent(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "inbox.db")
	in, err := inbox.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := in.Session(ctx, "c1", "a1"); ok || err != nil {
		t.Fatalf("Session on a fresh file = %v, %v; want none", ok, err)
	}
	for _, s := range []struct{ conv, agent, sess string }{
		{"c1", "a1", "old"}, {"c1", "a1", "s1"}, {"c1", "a2", "s2"}, {"c2", "a1", "s3"},
	} {
		if err := in.SetSession(ctx, s.conv, s.agent, s.sess); err != nil {
			t.Fatal(err)
		}
	}
	if err := in.Close(); err != nil {
		t.Fatal(err)
	}

	re, err := inbox.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = re.Close() }()
	for _, w := range []struct{ conv, agent, want string }{
		{"c1", "a1", "s1"}, {"c1", "a2", "s2"}, {"c2", "a1", "s3"},
	} {
		got, ok, err := re.Session(ctx, w.conv, w.agent)
		if err != nil || !ok || got != w.want {
			t.Fatalf("Session(%s,%s) = %q, %v, %v; want %q", w.conv, w.agent, got, ok, err, w.want)
		}
	}
	if _, ok, _ := re.Session(ctx, "c2", "a2"); ok {
		t.Fatal("Session(c2,a2) found, want none")
	}
}
