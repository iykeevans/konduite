package runtimetest

import (
	"context"
	"path/filepath"
	"testing"
)

func TestNewRequiresItsInputs(t *testing.T) {
	inbox := filepath.Join(t.TempDir(), "inbox.db")
	token := func(context.Context) (string, error) { return "tok", nil }
	agents := func(context.Context) ([]Agent, error) { return nil, nil }

	tests := []struct {
		name string
		opts Options
		ok   bool
	}{
		{"complete", Options{ServerURL: "http://x", Token: token, Agents: agents, InboxPath: inbox}, true},
		{"no server", Options{Token: token, Agents: agents, InboxPath: inbox}, false},
		{"no token", Options{ServerURL: "http://x", Agents: agents, InboxPath: inbox}, false},
		{"no agents", Options{ServerURL: "http://x", Token: token, InboxPath: inbox}, false},
		{"no inbox", Options{ServerURL: "http://x", Token: token, Agents: agents}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r, err := New(tc.opts)
			if (err == nil) != tc.ok {
				t.Fatalf("New() error = %v, want ok=%v", err, tc.ok)
			}
			if r != nil {
				if err := r.Close(); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
