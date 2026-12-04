package gateway_test

import (
	"context"
	"errors"
	"testing"

	"github.com/iykeevans/konduite/backend/internal/gateway"
	"github.com/iykeevans/konduite/packages/contracts"
)

func TestMuxRoutesFramesByType(t *testing.T) {
	var got []string
	mux := gateway.NewMux()
	mux.Handle("a.type", func(_ context.Context, _ *gateway.Conn, f contracts.Frame) error {
		got = append(got, "a:"+f.ID)
		return nil
	})
	mux.Handle("b.type", func(_ context.Context, _ *gateway.Conn, f contracts.Frame) error {
		got = append(got, "b:"+f.ID)
		return nil
	})
	for _, f := range []contracts.Frame{{ID: "1", Type: "b.type"}, {ID: "2", Type: "a.type"}} {
		if err := mux.Receive(t.Context(), &gateway.Conn{}, f); err != nil {
			t.Fatal(err)
		}
	}
	if len(got) != 2 || got[0] != "b:1" || got[1] != "a:2" {
		t.Errorf("got %v", got)
	}
}

func TestMuxIgnoresUnregisteredTypes(t *testing.T) {
	mux := gateway.NewMux()
	if err := mux.Receive(t.Context(), &gateway.Conn{}, contracts.Frame{ID: "1", Type: "runtime.heartbeat"}); err != nil {
		t.Errorf("an unregistered type returned %v, want nil", err)
	}
}

func TestMuxReturnsTheHandlersError(t *testing.T) {
	boom := errors.New("boom")
	mux := gateway.NewMux()
	mux.Handle("a.type", func(context.Context, *gateway.Conn, contracts.Frame) error { return boom })
	if err := mux.Receive(t.Context(), &gateway.Conn{}, contracts.Frame{Type: "a.type"}); !errors.Is(err, boom) {
		t.Errorf("err = %v, want %v", err, boom)
	}
}

func TestMuxRefusesTwoHandlersForOneType(t *testing.T) {
	mux := gateway.NewMux()
	h := func(context.Context, *gateway.Conn, contracts.Frame) error { return nil }
	mux.Handle("a.type", h)
	defer func() {
		if recover() == nil {
			t.Error("a second Handle for the same type did not panic")
		}
	}()
	mux.Handle("a.type", h)
}
