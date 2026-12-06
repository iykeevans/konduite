package audit_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/audit"
	"github.com/iykeevans/konduite/backend/internal/store"
)

type fakeInserter struct {
	got []store.InsertAuditLogParams
	err error
}

func (f *fakeInserter) InsertAuditLog(_ context.Context, p store.InsertAuditLogParams) error {
	f.got = append(f.got, p)
	return f.err
}

func TestWrite(t *testing.T) {
	ws, actor, res := uuid.New(), uuid.New(), uuid.New()
	valid := audit.Entry{
		WorkspaceID: ws,
		Actor:       audit.Actor{Type: audit.ActorUser, ID: actor},
		Action:      audit.ProjectCreated,
		Resource:    audit.Resource{Type: "project", ID: res},
		Metadata:    map[string]any{"name": "Apex"},
	}
	with := func(f func(*audit.Entry)) audit.Entry {
		e := valid
		f(&e)
		return e
	}
	tests := []struct {
		name    string
		entry   audit.Entry
		wantErr error
	}{
		{"valid", valid, nil},
		{"nil metadata", with(func(e *audit.Entry) { e.Metadata = nil }), nil},
		{"unknown action", with(func(e *audit.Entry) { e.Action = "project.exploded" }), audit.ErrUnknownAction},
		{"bad actor type", with(func(e *audit.Entry) { e.Actor.Type = "alien" }), audit.ErrBadActor},
		{"missing resource type", with(func(e *audit.Entry) { e.Resource.Type = "" }), audit.ErrBadResource},
		{"missing workspace", with(func(e *audit.Entry) { e.WorkspaceID = uuid.Nil }), audit.ErrBadWorkspace},
		{"denied top-level key", with(func(e *audit.Entry) { e.Metadata = map[string]any{"token": "x"} }), audit.ErrSensitiveMetadata},
		{"denied key any case", with(func(e *audit.Entry) { e.Metadata = map[string]any{"Api_Key": "x"} }), audit.ErrSensitiveMetadata},
		{"denied nested key", with(func(e *audit.Entry) {
			e.Metadata = map[string]any{"changes": map[string]any{"body": map[string]string{"from": "a"}}}
		}), audit.ErrSensitiveMetadata},
		{"denied key inside slice", with(func(e *audit.Entry) {
			e.Metadata = map[string]any{"items": []any{map[string]any{"content": "x"}}}
		}), audit.ErrSensitiveMetadata},
		{"denied key in struct", with(func(e *audit.Entry) {
			e.Metadata = struct {
				Secret string `json:"secret"`
			}{"x"}
		}), audit.ErrSensitiveMetadata},
		{"allowed ids and fields", with(func(e *audit.Entry) {
			e.Metadata = map[string]any{"user_id": actor, "fields": []string{"status", "assignee"}}
		}), nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeInserter{}
			err := audit.Write(t.Context(), f, tt.entry)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if (tt.wantErr == nil) != (len(f.got) == 1) {
				t.Fatalf("rows written = %d, wantErr %v", len(f.got), tt.wantErr)
			}
		})
	}
}

func TestWriteMapsEntryToRow(t *testing.T) {
	ws, actor, res := uuid.New(), uuid.New(), uuid.New()
	f := &fakeInserter{}
	err := audit.Write(t.Context(), f, audit.Entry{
		WorkspaceID: ws, Actor: audit.Actor{Type: audit.ActorAgent, ID: actor},
		Action: audit.AgentCreated, Resource: audit.Resource{Type: "agent", ID: res},
		Metadata: map[string]string{"provider": "claude"},
	})
	if err != nil {
		t.Fatal(err)
	}
	p := f.got[0]
	if *p.WorkspaceID != ws || p.ActorType != "agent" || *p.ActorID != actor || p.Action != "agent.created" ||
		p.ResourceType != "agent" || *p.ResourceID != res {
		t.Fatalf("row = %+v", p)
	}
	var m map[string]string
	if err := json.Unmarshal(p.Metadata, &m); err != nil || m["provider"] != "claude" {
		t.Fatalf("metadata = %s (%v)", p.Metadata, err)
	}
}

func TestWritePassesInsertErrorThrough(t *testing.T) {
	boom := errors.New("boom")
	err := audit.Write(t.Context(), &fakeInserter{err: boom}, audit.Entry{
		WorkspaceID: uuid.New(), Actor: audit.Actor{Type: audit.ActorUser, ID: uuid.New()},
		Action: audit.ProjectCreated, Resource: audit.Resource{Type: "project", ID: uuid.New()},
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
}

func TestEmptyMetadataStoresEmptyObject(t *testing.T) {
	f := &fakeInserter{}
	err := audit.Write(t.Context(), f, audit.Entry{
		WorkspaceID: uuid.New(), Actor: audit.Actor{Type: audit.ActorUser, ID: uuid.New()},
		Action: audit.ProjectCreated, Resource: audit.Resource{Type: "project", ID: uuid.New()},
	})
	if err != nil || string(f.got[0].Metadata) != "{}" {
		t.Fatalf("metadata = %s (%v)", f.got[0].Metadata, err)
	}
}

func TestWritePlatform(t *testing.T) {
	valid := audit.Entry{
		Actor:    audit.Actor{Type: audit.ActorUser, ID: uuid.New()},
		Action:   audit.DeadLetterReplayed,
		Resource: audit.Resource{Type: "dead_letter"},
		Metadata: map[string]any{"seq": 7, "subject": "agenthub.x"},
	}
	with := func(f func(*audit.Entry)) audit.Entry {
		e := valid
		f(&e)
		return e
	}
	tests := []struct {
		name    string
		entry   audit.Entry
		wantErr error
	}{
		{"valid", valid, nil},
		{"workspace id set", with(func(e *audit.Entry) { e.WorkspaceID = uuid.New() }), audit.ErrNotPlatform},
		{"unknown action", with(func(e *audit.Entry) { e.Action = "nope" }), audit.ErrUnknownAction},
		{"sensitive metadata", with(func(e *audit.Entry) { e.Metadata = map[string]any{"payload_body": "x"} }), audit.ErrSensitiveMetadata},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeInserter{}
			err := audit.WritePlatform(t.Context(), f, tt.entry)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr == nil && (len(f.got) != 1 || f.got[0].WorkspaceID != nil) {
				t.Fatalf("inserted %+v, want one row with a nil workspace", f.got)
			}
			if tt.wantErr != nil && len(f.got) != 0 {
				t.Fatal("a rejected entry reached the database")
			}
		})
	}
}

func TestWriteStillRejectsNilWorkspaceForPlatformActions(t *testing.T) {
	err := audit.Write(t.Context(), &fakeInserter{}, audit.Entry{
		Actor: audit.Actor{Type: audit.ActorUser}, Action: audit.DeadLetterReplayed, Resource: audit.Resource{Type: "dead_letter"},
	})
	if !errors.Is(err, audit.ErrBadWorkspace) {
		t.Fatalf("err = %v, want ErrBadWorkspace", err)
	}
}
