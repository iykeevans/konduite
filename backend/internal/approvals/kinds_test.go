package approvals

import (
	"strings"
	"testing"

	"github.com/iykeevans/konduite/backend/internal/authz"
)

func TestLookupKinds(t *testing.T) {
	for _, name := range []string{"external_action", "data_export"} {
		k, ok := Lookup(name)
		if !ok {
			t.Fatalf("Lookup(%q) not registered", name)
		}
		if k.Approver != authz.ActionDecideApproval {
			t.Fatalf("Lookup(%q).Approver = %q, want decide approval", name, k.Approver)
		}
	}
	if _, ok := Lookup("delete_everything"); ok {
		t.Fatal("unknown kind must not be registered")
	}
}

func TestValidatePayload(t *testing.T) {
	long := strings.Repeat("x", 256)
	tooLong := strings.Repeat("x", 257)
	sixteen := map[string]string{}
	for i := range 16 {
		sixteen["k"+string(rune('a'+i))] = "v"
	}
	seventeen := map[string]string{}
	for i := range 17 {
		seventeen["k"+string(rune('a'+i))] = "v"
	}
	big := map[string]string{}
	for i := range 16 {
		big["k"+string(rune('a'+i))] = long
	}
	tests := []struct {
		name    string
		payload map[string]string
		wantErr bool
	}{
		{"nil payload is fine", nil, false},
		{"flat strings are fine", map[string]string{"target": "slack", "channel_ref": "c1"}, false},
		{"value at the byte limit", map[string]string{"note": long}, false},
		{"value over the byte limit", map[string]string{"note": tooLong}, true},
		{"uppercase key", map[string]string{"Target": "x"}, true},
		{"key starting with digit", map[string]string{"1target": "x"}, true},
		{"key with a dash", map[string]string{"target-name": "x"}, true},
		{"seventeen fields", seventeen, true},
		{"sixteen short fields fit", sixteen, false},
		{"sixteen long fields exceed the size limit", big, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fields := ValidatePayload(tt.payload)
			if (len(fields) > 0) != tt.wantErr {
				t.Fatalf("ValidatePayload() = %v, wantErr %v", fields, tt.wantErr)
			}
		})
	}
}
