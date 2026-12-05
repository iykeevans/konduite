package cli

import (
	"strings"
	"testing"

	"github.com/iykeevans/konduite/runtime/internal/auth/authtest"
)

func TestSessionsList(t *testing.T) {
	e := newLoginEnv(t)
	if out, err := e.run(t, "login", "--workspace", e.srv.WorkspaceID, "--name", "laptop"); err != nil {
		t.Fatalf("login: %v\n%s", err, out)
	}
	e.srv.AddSession(authtest.Session{
		ID: "sess-1", AgentProvider: "claude_code", AgentName: "claude", ProviderSessionID: "prov-abc",
		Status: "active", Title: "fix the build\x1b[31m", LastActivityAt: "2026-12-05T10:00:00Z",
	})
	e.srv.AddSession(authtest.Session{
		ID: "sess-2", AgentProvider: "codex", AgentName: "codex", ProviderSessionID: "prov-def",
		Status: "ended", LastActivityAt: "2026-12-05T09:00:00Z",
	})

	out, err := e.run(t, "sessions", "list")
	if err != nil {
		t.Fatalf("list: %v\n%s", err, out)
	}
	for _, want := range []string{"claude_code/claude", "prov-abc", "active", "fix the build", "codex/codex", "ended", "2026-12-05T10:00:00Z"} {
		if !strings.Contains(out, want) {
			t.Errorf("list printed %q, want it to mention %q", out, want)
		}
	}
	if strings.Contains(out, "\x1b") {
		t.Errorf("list printed a raw control character from a session title: %q", out)
	}

	authtest.AssertNoSecretsInURLs(t, e.srv.URLs(), append([]string{e.srv.Credential}, e.srv.AccessTokens()...)...)
	for _, secret := range append([]string{e.srv.Credential, "krt_"}, e.srv.AccessTokens()...) {
		if strings.Contains(out, secret) {
			t.Error("sessions printed a secret")
		}
	}
}

func TestSessionsListWithNoSessions(t *testing.T) {
	e := newLoginEnv(t)
	if out, err := e.run(t, "login", "--workspace", e.srv.WorkspaceID, "--name", "laptop"); err != nil {
		t.Fatalf("login: %v\n%s", err, out)
	}
	out, err := e.run(t, "sessions", "list")
	if err != nil || !strings.Contains(out, "no sessions") {
		t.Errorf("list = %q, %v; want it to say there are no sessions", out, err)
	}
}

func TestSessionsListNeedsALogin(t *testing.T) {
	e := newLoginEnv(t)
	_, err := e.run(t, "sessions", "list")
	if err == nil || !strings.Contains(err.Error(), "agenthub login") {
		t.Errorf("err = %v, want a hint to log in", err)
	}
	if len(e.srv.URLs()) != 0 {
		t.Errorf("called the server without a credential: %v", e.srv.URLs())
	}
}

func TestSessionsReportARejectedCredential(t *testing.T) {
	e := newLoginEnv(t)
	if out, err := e.run(t, "login", "--workspace", e.srv.WorkspaceID, "--name", "laptop"); err != nil {
		t.Fatalf("login: %v\n%s", err, out)
	}
	e.srv.RevokeAll()
	_, err := e.run(t, "sessions", "list")
	if err == nil || !strings.Contains(err.Error(), "agenthub login") {
		t.Errorf("err = %v, want the rejected credential reported with what to do", err)
	}
}
