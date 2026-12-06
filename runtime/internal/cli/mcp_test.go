package cli

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/iykeevans/konduite/runtime/internal/auth/authtest"
	"github.com/iykeevans/konduite/runtime/internal/version"
)

// rpc drives `agenthub mcp` over pipes as an MCP client would over stdio.
type rpc struct {
	t   *testing.T
	in  *io.PipeWriter
	out *bufio.Reader
	err chan error
	log *strings.Builder
}

func (e *loginEnv) startMCP(t *testing.T, args ...string) *rpc {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	stderr := &strings.Builder{}
	cmd := New(Options{Version: version.Info{Version: "1.2.3"}, Getenv: func(string) string { return "" }, OpenBrowser: e.open})
	cmd.SetIn(inR)
	cmd.SetOut(outW)
	cmd.SetErr(stderr)
	cmd.SetArgs(append([]string{"--config", e.path, "mcp"}, args...))
	r := &rpc{t: t, in: inW, out: bufio.NewReader(outR), err: make(chan error, 1), log: stderr}
	go func() {
		err := cmd.Execute()
		_ = outW.Close()
		r.err <- err
	}()
	t.Cleanup(func() { _ = inW.Close() })
	return r
}

func (r *rpc) send(line string) {
	r.t.Helper()
	if _, err := io.WriteString(r.in, line+"\n"); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rpc) recv() map[string]any {
	r.t.Helper()
	line, err := r.out.ReadBytes('\n')
	if err != nil {
		r.t.Fatalf("read response: %v (stderr: %s)", err, r.log)
	}
	var m map[string]any
	if err := json.Unmarshal(line, &m); err != nil {
		r.t.Fatalf("stdout carried a non-JSON line %q: stdout is the protocol channel", line)
	}
	return m
}

func (r *rpc) stop() error {
	r.t.Helper()
	_ = r.in.Close()
	select {
	case err := <-r.err:
		return err
	case <-time.After(10 * time.Second):
		r.t.Fatal("agenthub mcp did not stop when stdin closed")
		return nil
	}
}

func (r *rpc) initialize() {
	r.t.Helper()
	r.send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}`)
	r.recv()
	r.send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
}

func TestMCPServesToolsAsTheAgent(t *testing.T) {
	e := newLoginEnv(t)
	if out, err := e.run(t, "login", "--workspace", e.srv.WorkspaceID, "--name", "laptop"); err != nil {
		t.Fatalf("login: %v\n%s", err, out)
	}
	if out, err := e.run(t, "agents", "register", "--provider", "claude_code", "--name", "claude"); err != nil {
		t.Fatalf("register: %v\n%s", err, out)
	}
	agentID := e.srv.Agents()[0].ID

	const project = "0b1c3a52-6c52-4f6e-9a54-4d3a1d7f3b11"
	var mu sync.Mutex
	var got http.Header
	e.srv.HandleFunc("GET /v1/runtime/projects/{id}/tasks", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got = r.Header.Clone()
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":[{"id":"t1","title":"from the server"}]}`)
	})

	for _, ref := range []string{agentID, "claude_code/claude"} {
		t.Run(ref, func(t *testing.T) {
			r := e.startMCP(t, "--agent", ref)
			r.initialize()
			r.send(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_tasks","arguments":{"project_id":"` + project + `"}}}`)
			res := r.recv()
			content, _ := res["result"].(map[string]any)["content"].([]any)
			if len(content) != 1 || !strings.Contains(content[0].(map[string]any)["text"].(string), "from the server") {
				t.Fatalf("tools/call = %v", res)
			}
			if err := r.stop(); err != nil {
				t.Errorf("exit error: %v", err)
			}
			if logs := r.log.String(); !strings.Contains(logs, "tool=list_tasks") || !strings.Contains(logs, "outcome=ok") {
				t.Errorf("stderr should log the tool call, got %q", logs)
			}
			for _, tok := range append([]string{e.srv.Credential}, e.srv.AccessTokens()...) {
				if strings.Contains(r.log.String(), tok) {
					t.Error("stderr leaks a credential")
				}
			}

			mu.Lock()
			defer mu.Unlock()
			if got.Get("X-Agent-ID") != agentID {
				t.Errorf("X-Agent-ID = %q, want %q", got.Get("X-Agent-ID"), agentID)
			}
			if tok := strings.TrimPrefix(got.Get("Authorization"), "Bearer "); tok == "" || !contains(e.srv.AccessTokens(), tok) {
				t.Errorf("Authorization did not carry a runtime access token")
			}
		})
	}

	authtest.AssertNoSecretsInURLs(t, e.srv.URLs(), append([]string{e.srv.Credential}, e.srv.AccessTokens()...)...)
}

func TestMCPRefusesWithoutLoginOrAgent(t *testing.T) {
	e := newLoginEnv(t)

	r := e.startMCP(t, "--agent", "claude_code/claude")
	if err := r.stop(); err == nil || !strings.Contains(err.Error(), "agenthub login") {
		t.Errorf("not logged in: err = %v, want it to say to run agenthub login", err)
	}

	if out, err := e.run(t, "login", "--workspace", e.srv.WorkspaceID, "--name", "laptop"); err != nil {
		t.Fatalf("login: %v\n%s", err, out)
	}
	r = e.startMCP(t, "--agent", "claude_code/ghost")
	if err := r.stop(); err == nil || !strings.Contains(err.Error(), "no agent") {
		t.Errorf("unknown agent: err = %v, want no agent", err)
	}

	r = e.startMCP(t)
	if err := r.stop(); err == nil {
		t.Error("missing --agent should fail")
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
