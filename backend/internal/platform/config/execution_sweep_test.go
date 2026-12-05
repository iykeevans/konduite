package config_test

import (
	"strings"
	"testing"
	"time"

	"github.com/iykeevans/konduite/backend/internal/platform/config"
)

func TestLoadExecutionSweepDefaultsOverridesAndProblems(t *testing.T) {
	c, err := config.Load(sweepEnv(nil))
	if err != nil {
		t.Fatal(err)
	}
	want := config.ExecutionSweep{Interval: 30 * time.Second, RuntimeLostTTL: 15 * time.Minute, BatchSize: 200}
	if c.ExecutionSweep != want {
		t.Errorf("ExecutionSweep = %+v, want %+v", c.ExecutionSweep, want)
	}

	c, err = config.Load(sweepEnv(map[string]string{"EXECUTION_SWEEP_INTERVAL": "5s", "EXECUTION_RUNTIME_LOST_TTL": "1h"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.ExecutionSweep.Interval != 5*time.Second || c.ExecutionSweep.RuntimeLostTTL != time.Hour {
		t.Errorf("ExecutionSweep = %+v", c.ExecutionSweep)
	}

	_, err = config.Load(sweepEnv(map[string]string{"EXECUTION_SWEEP_INTERVAL": "soon", "EXECUTION_RUNTIME_LOST_TTL": "0s"}))
	if err == nil {
		t.Fatal("bad values must be rejected")
	}
	for _, name := range []string{"EXECUTION_SWEEP_INTERVAL", "EXECUTION_RUNTIME_LOST_TTL"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("error %q does not name %s", err, name)
		}
	}
}
