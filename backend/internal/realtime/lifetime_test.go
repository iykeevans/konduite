package realtime_test

import (
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/realtime"
)

func TestScopedSocketsAreClosedSoTheCredentialIsCheckedAgain(t *testing.T) {
	e := setup(t, func(c *realtime.Config) { c.ScopedLifetime = 50 * time.Millisecond })
	e.user.WorkspaceScope = e.ws

	c := e.connect(t)

	expectClose(t, c, websocket.StatusTryAgainLater)
}

func TestUnscopedSocketsHaveNoLifetime(t *testing.T) {
	e := setup(t, func(c *realtime.Config) { c.ScopedLifetime = time.Nanosecond })
	c := e.connect(t)

	e.bus.publish(eventMsg("message.created", uuid.UUID(e.ws), nil))

	if f := read(t, c); f.Type != "event" {
		t.Fatalf("frame = %+v, want the event", f)
	}
}
