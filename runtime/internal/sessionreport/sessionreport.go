// Package sessionreport tells the server which provider sessions exist on this
// machine, as runtime.session.discovered frames, once a connection is up.
package sessionreport

import (
	"context"
	"errors"
	"log/slog"
	"time"
	"unicode/utf8"

	"github.com/iykeevans/konduite/packages/contracts"
	"github.com/iykeevans/konduite/runtime/internal/adapters"
	"github.com/iykeevans/konduite/runtime/internal/connection"
	"github.com/iykeevans/konduite/runtime/internal/discovery"
)

// ListTimeout bounds one adapter's ListSessions call. A listing that runs
// longer is skipped for this connection and retried on the next one.
const ListTimeout = 10 * time.Second

// Schema limits for runtime.session.discovered.
const (
	maxSessionIDRunes = 256
	maxTitleRunes     = 200
)

// maxSessionsPerAgent bounds the frames one connection sends per agent. The
// adapter's listing is taken in its own order and the rest are dropped, so a
// machine with thousands of old sessions does not flood the socket on connect.
const maxSessionsPerAgent = 200

// statusIdle is what a listed session reports: a listing carries no state.
const statusIdle = contracts.RuntimeSessionDiscoveredStatusIdle

// Sender is the part of connection.Conn that Report uses.
type Sender interface {
	Send(ctx context.Context, f contracts.Frame) error
}

// Report lists sessions for each announced agent whose adapter is in listers
// and sends one runtime.session.discovered frame per session. An agent that
// is not announced is never reported, so each frame's agent_name matches the
// hello. A listing that errors or runs past timeout sends nothing for that
// agent. Report returns early when the connection closes. Session ids and
// titles are never logged.
func Report(ctx context.Context, log *slog.Logger, timeout time.Duration, now func() time.Time,
	agents []contracts.AnnouncedAgent, listers map[string]adapters.SessionLister, send Sender) {
	for _, a := range agents {
		lister, ok := listers[a.Provider]
		if !ok {
			continue
		}
		sessions, err := list(ctx, lister, timeout)
		if err != nil {
			log.Warn("session listing failed", "provider", a.Provider, "error", err)
			continue
		}
		observed := now().UTC()
		sent := 0
		for _, s := range sessions {
			if sent == maxSessionsPerAgent {
				log.Info("session listing capped", "provider", a.Provider, "limit", maxSessionsPerAgent)
				break
			}
			d, ok := discovered(a, s, observed)
			if !ok {
				log.Warn("session skipped, id outside the schema limits", "provider", a.Provider)
				continue
			}
			f, err := connection.NewFrame("runtime.session.discovered", d)
			if err != nil {
				log.Warn("session frame not built", "provider", a.Provider, "error", err)
				continue
			}
			if err := send.Send(ctx, f); err != nil {
				if errors.Is(err, connection.ErrClosed) {
					return
				}
				log.Warn("session frame not sent", "provider", a.Provider, "error", err)
				continue
			}
			sent++
		}
		log.Info("sessions reported", "provider", a.Provider, "count", sent)
	}
}

// Listers returns the detectors whose adapters list sessions, keyed by
// provider. An adapter is included only when it both implements SessionLister
// and declares SupportsSessionList.
func Listers(detectors []discovery.Detector) map[string]adapters.SessionLister {
	out := make(map[string]adapters.SessionLister)
	for _, d := range detectors {
		l, ok := d.(adapters.SessionLister)
		if !ok || !d.Capabilities().SupportsSessionList {
			continue
		}
		out[d.Provider()] = l
	}
	return out
}

func list(ctx context.Context, l adapters.SessionLister, timeout time.Duration) ([]adapters.SessionInfo, error) {
	lctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return l.ListSessions(lctx)
}

// discovered builds the frame body for one session. It reports false when the
// id is empty or too long for the schema; a title is cut to the limit rather
// than dropping the session.
func discovered(a contracts.AnnouncedAgent, s adapters.SessionInfo, observed time.Time) (contracts.RuntimeSessionDiscovered, bool) {
	if s.ID == "" || utf8.RuneCountInString(s.ID) > maxSessionIDRunes {
		return contracts.RuntimeSessionDiscovered{}, false
	}
	d := contracts.RuntimeSessionDiscovered{
		Provider:   a.Provider,
		AgentName:  a.Name,
		SessionID:  s.ID,
		Status:     statusIdle,
		ObservedAt: observed,
	}
	if title := truncateRunes(s.Title, maxTitleRunes); title != "" {
		d.Title = &title
	}
	return d, true
}

func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	i := 0
	for pos := range s {
		if i == n {
			return s[:pos]
		}
		i++
	}
	return s
}
