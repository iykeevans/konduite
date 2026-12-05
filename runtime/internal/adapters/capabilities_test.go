package adapters_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/iykeevans/konduite/runtime/internal/adapters"
)

func TestAnnounced(t *testing.T) {
	tests := []struct {
		name string
		in   adapters.Capabilities
		want string
	}{
		{name: "zero value announces explicit false flags and no scope", in: adapters.Capabilities{}, want: `{"supports_cancel":false,"supports_resume":false,"supports_streaming":false}`},
		{
			name: "declared flags and scope are sent",
			in:   adapters.Capabilities{SupportsResume: true, SupportsCancel: true, SupportsStreaming: true, SessionScope: "project"},
			want: `{"session_scope":"project","supports_cancel":true,"supports_resume":true,"supports_streaming":true}`,
		},
		{
			name: "session listing is local only and is not announced",
			in:   adapters.Capabilities{SupportsSessionList: true},
			want: `{"supports_cancel":false,"supports_resume":false,"supports_streaming":false}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := json.Marshal(tt.in.Announced())
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tt.want {
				t.Errorf("Announced() = %s, want %s", got, tt.want)
			}
		})
	}
}

func TestCapabilitiesValidate(t *testing.T) {
	tests := []struct {
		name    string
		scope   string
		wantErr bool
	}{
		{name: "empty scope is valid", scope: ""},
		{name: "64 characters is the limit", scope: strings.Repeat("x", 64)},
		{name: "64 runes is valid even with more bytes", scope: strings.Repeat("é", 64)},
		{name: "65 characters is too long", scope: strings.Repeat("x", 65), wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := adapters.Capabilities{SessionScope: tt.scope}.Validate()
			if (err != nil) != tt.wantErr {
				t.Fatalf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
			if err != nil && !errors.Is(err, adapters.ErrInvalidCapabilities) {
				t.Errorf("Validate() error = %v, want ErrInvalidCapabilities", err)
			}
		})
	}
}
