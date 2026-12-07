package config_test

import (
	"testing"

	"github.com/iykeevans/konduite/backend/internal/platform/config"
)

func TestWebPushSettingsAreAllOrNothing(t *testing.T) {
	base := map[string]string{"DATABASE_URL": "postgres://x/y", "NATS_URL": "nats://x", "SUPABASE_URL": "http://x"}
	full := map[string]string{"WEB_PUSH_VAPID_PUBLIC_KEY": "pub", "WEB_PUSH_VAPID_PRIVATE_KEY": "priv", "WEB_PUSH_SUBJECT": "mailto:ops@example.com"}
	tests := []struct {
		name    string
		unset   []string
		set     bool
		enabled bool
		ok      bool
	}{
		{"none", nil, false, false, true},
		{"all", nil, true, true, true},
		{"missing private key", []string{"WEB_PUSH_VAPID_PRIVATE_KEY"}, true, false, false},
		{"missing subject", []string{"WEB_PUSH_SUBJECT"}, true, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := map[string]string{}
			for k, v := range base {
				env[k] = v
			}
			if tt.set {
				for k, v := range full {
					env[k] = v
				}
			}
			for _, k := range tt.unset {
				delete(env, k)
			}
			c, err := config.Load(func(k string) string { return env[k] })
			if (err == nil) != tt.ok {
				t.Fatalf("err = %v, want ok %v", err, tt.ok)
			}
			if tt.ok && c.WebPush.Enabled() != tt.enabled {
				t.Errorf("enabled = %v", c.WebPush.Enabled())
			}
		})
	}
}
