package validate_test

import (
	"strings"
	"testing"

	"github.com/iykeevans/konduite/packages/contracts/validate"
)

func TestSessionFrames(t *testing.T) {
	const base = `"provider":"claude_code","agent_name":"claude","session_id":"s-1","status":"active","observed_at":"2026-12-05T10:00:00Z"`
	tests := []struct {
		name    string
		data    string
		wantErr bool
	}{
		{name: "minimal", data: `{` + base + `}`},
		{name: "with title", data: `{` + base + `,"title":"fix the build"}`},
		{name: "ended", data: strings.Replace(`{`+base+`}`, `"active"`, `"ended"`, 1)},
		{name: "title at the cap", data: `{` + base + `,"title":"` + strings.Repeat("a", 200) + `"}`},
		{name: "title over the cap", data: `{` + base + `,"title":"` + strings.Repeat("a", 201) + `"}`, wantErr: true},
		{name: "session id over the cap", data: strings.Replace(`{`+base+`}`, `"s-1"`, `"`+strings.Repeat("a", 257)+`"`, 1), wantErr: true},
		{name: "empty session id", data: strings.Replace(`{`+base+`}`, `"s-1"`, `""`, 1), wantErr: true},
		{name: "unknown status", data: strings.Replace(`{`+base+`}`, `"active"`, `"paused"`, 1), wantErr: true},
		{name: "bad provider", data: strings.Replace(`{`+base+`}`, `claude_code`, `Claude Code`, 1), wantErr: true},
		{name: "bad observed_at", data: strings.Replace(`{`+base+`}`, `2026-12-05T10:00:00Z`, `now`, 1), wantErr: true},
		{name: "missing status", data: `{"provider":"claude_code","agent_name":"claude","session_id":"s-1","observed_at":"2026-12-05T10:00:00Z"}`, wantErr: true},
		{name: "extra field", data: `{` + base + `,"cwd":"/home"}`, wantErr: true},
		{name: "workspace id", data: `{` + base + `,"workspace_id":"` + wsID + `"}`, wantErr: true},
		{name: "runtime id", data: `{` + base + `,"runtime_id":"` + rtID + `"}`, wantErr: true},
		{name: "project id", data: `{` + base + `,"project_id":"` + rtID + `"}`, wantErr: true},
		{name: "conversation id", data: `{` + base + `,"conversation_id":"` + rtID + `"}`, wantErr: true},
	}
	for _, typ := range []string{"runtime.session.discovered", "runtime.session.updated"} {
		for _, tt := range tests {
			t.Run(typ+"/"+tt.name, func(t *testing.T) {
				_, err := validate.Frame([]byte(frame(typ, 1, tt.data)))
				if (err != nil) != tt.wantErr {
					t.Errorf("err = %v, wantErr %v", err, tt.wantErr)
				}
			})
		}
	}
}

func TestAgentSessionEvents(t *testing.T) {
	const ids = `"session_id":"` + eventID + `","agent_id":"` + frameID + `","runtime_id":"` + rtID + `"`
	tests := []struct {
		name    string
		data    string
		wantErr bool
	}{
		{name: "ids and status", data: `{` + ids + `,"status":"idle"}`},
		{name: "title is not allowed", data: `{` + ids + `,"status":"idle","title":"x"}`, wantErr: true},
		{name: "provider session id is not allowed", data: `{` + ids + `,"status":"idle","provider_session_id":"x"}`, wantErr: true},
		{name: "missing status", data: `{` + ids + `}`, wantErr: true},
		{name: "unknown status", data: `{` + ids + `,"status":"paused"}`, wantErr: true},
	}
	for _, typ := range []string{"agent_session.created", "agent_session.updated"} {
		for _, tt := range tests {
			t.Run(typ+"/"+tt.name, func(t *testing.T) {
				_, err := validate.Event([]byte(event(typ, 1, tt.data)))
				if (err != nil) != tt.wantErr {
					t.Errorf("err = %v, wantErr %v", err, tt.wantErr)
				}
			})
		}
	}
}
