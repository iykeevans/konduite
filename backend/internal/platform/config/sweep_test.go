package config_test

import (
	"strings"
	"testing"
	"time"

	"github.com/iykeevans/konduite/backend/internal/platform/config"
)

func sweepEnv(extra map[string]string) func(string) string {
	m := map[string]string{"DATABASE_URL": dbURL, "SUPABASE_URL": supabaseURL}
	for k, v := range extra {
		m[k] = v
	}
	return env(m)
}

func TestLoadDeliverySweepDefaults(t *testing.T) {
	c, err := config.Load(sweepEnv(nil))
	if err != nil {
		t.Fatal(err)
	}
	want := config.DeliverySweep{Interval: 10 * time.Second, AckTimeout: 30 * time.Second, MaxAttempts: 5, PendingTTL: 7 * 24 * time.Hour, BatchSize: 200}
	if c.DeliverySweep != want {
		t.Errorf("DeliverySweep = %+v, want %+v", c.DeliverySweep, want)
	}
}

func TestLoadDeliverySweepOverridesAndProblems(t *testing.T) {
	c, err := config.Load(sweepEnv(map[string]string{
		"DELIVERY_SWEEP_INTERVAL": "1s", "DELIVERY_ACK_TIMEOUT": "2m", "DELIVERY_MAX_ATTEMPTS": "3", "DELIVERY_PENDING_TTL": "24h",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if c.DeliverySweep.Interval != time.Second || c.DeliverySweep.AckTimeout != 2*time.Minute || c.DeliverySweep.MaxAttempts != 3 || c.DeliverySweep.PendingTTL != 24*time.Hour {
		t.Errorf("DeliverySweep = %+v", c.DeliverySweep)
	}

	_, err = config.Load(sweepEnv(map[string]string{
		"DELIVERY_SWEEP_INTERVAL": "soon", "DELIVERY_ACK_TIMEOUT": "0s", "DELIVERY_MAX_ATTEMPTS": "0", "DELIVERY_PENDING_TTL": "-1h",
	}))
	if err == nil {
		t.Fatal("want an error")
	}
	for _, name := range []string{"DELIVERY_SWEEP_INTERVAL", "DELIVERY_ACK_TIMEOUT", "DELIVERY_MAX_ATTEMPTS", "DELIVERY_PENDING_TTL"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("error %q does not mention %s", err, name)
		}
	}
}
