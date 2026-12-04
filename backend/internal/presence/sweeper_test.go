package presence

import (
	"context"
	"errors"
	"testing"
	"time"
)

type fakeSweeper struct {
	calls chan struct{}
	errs  []error
}

func (f *fakeSweeper) Sweep(context.Context) (int, error) {
	i := len(f.calls)
	f.calls <- struct{}{}
	if i < len(f.errs) {
		return 0, f.errs[i]
	}
	return 0, nil
}

func TestRunSweeperKeepsSweepingAfterAFailure(t *testing.T) {
	f := &fakeSweeper{calls: make(chan struct{}, 8), errs: []error{errors.New("db down")}}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- RunSweeper(ctx, f, time.Millisecond, nil) }()

	for i := range 3 {
		select {
		case <-f.calls:
		case <-time.After(5 * time.Second):
			t.Fatalf("sweep %d never ran", i+1)
		}
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("RunSweeper = %v, want nil on shutdown", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("RunSweeper did not stop")
	}
}
