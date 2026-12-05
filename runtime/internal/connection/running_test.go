package connection_test

import (
	"fmt"
	"testing"

	"github.com/iykeevans/konduite/packages/contracts"
)

func runs(n int) []contracts.RuntimeReconcileRunningElem {
	out := make([]contracts.RuntimeReconcileRunningElem, n)
	for i := range out {
		out[i] = contracts.RuntimeReconcileRunningElem{
			MessageID: fmt.Sprintf("00000000-0000-4000-8000-%012d", i),
			AgentID:   "11111111-1111-4111-8111-111111111111",
		}
	}
	return out
}

func TestDialReportsTheRunningSetAndSaysWhenItIsComplete(t *testing.T) {
	tests := []struct {
		name         string
		running      func() ([]contracts.RuntimeReconcileRunningElem, bool)
		wantComplete bool
		wantRuns     int
	}{
		{"a few runs", func() ([]contracts.RuntimeReconcileRunningElem, bool) { return runs(3), true }, true, 3},
		{"no runs is a complete, empty set", func() ([]contracts.RuntimeReconcileRunningElem, bool) { return nil, true }, true, 0},
		{"the cap itself fits", func() ([]contracts.RuntimeReconcileRunningElem, bool) { return runs(200), true }, true, 200},
		{"one over the cap cannot be listed, so nothing is claimed", func() ([]contracts.RuntimeReconcileRunningElem, bool) { return runs(201), true }, false, 0},
		{"a set the runtime could not read claims nothing", func() ([]contracts.RuntimeReconcileRunningElem, bool) { return runs(2), false }, false, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := newServer(t, "rat.secret")
			o := opts(s, "rat.secret")
			o.Running = tc.running
			dial(t, o)
			rec := readReconcile(t, s.accept(t))
			if got := rec.RunningComplete != nil && *rec.RunningComplete; got != tc.wantComplete {
				t.Fatalf("running_complete = %v, want %v", got, tc.wantComplete)
			}
			if len(rec.Running) != tc.wantRuns {
				t.Fatalf("running has %d runs, want %d", len(rec.Running), tc.wantRuns)
			}
			if rec.InFlight == nil {
				t.Fatal("in_flight must still be an empty list")
			}
		})
	}
}

func TestDialSendsNoRunningSetWithoutTheOption(t *testing.T) {
	s := newServer(t, "rat.secret")
	o := opts(s, "rat.secret")
	o.InFlight = func() []string { return nil }
	dial(t, o)
	rec := readReconcile(t, s.accept(t))
	if rec.RunningComplete != nil || rec.Running != nil {
		t.Fatalf("reconcile = %+v, want no running set from a caller that gave none", rec)
	}
}
