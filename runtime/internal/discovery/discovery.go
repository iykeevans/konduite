// Package discovery runs each adapter's Detect at startup and turns the
// installed providers into the agents the runtime announces in runtime.hello.
package discovery

import (
	"context"
	"log/slog"
	"regexp"
	"time"

	"github.com/iykeevans/konduite/packages/contracts"
	"github.com/iykeevans/konduite/runtime/internal/adapters"
)

// DefaultTimeout bounds the whole detection pass. The server closes a socket
// whose hello arrives late, so a slow adapter is skipped rather than waited on.
const DefaultTimeout = 5 * time.Second

// maxAgents is the runtime.hello schema limit on the agents array.
const maxAgents = 64

// maxField is the schema limit on provider and version strings.
const maxField = 64

var providerPattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// Detector is the part of an adapter discovery needs. adapters.AgentAdapter
// satisfies it; tests pass fakes.
type Detector interface {
	Provider() string
	Detect(ctx context.Context) (adapters.Detection, error)
	Capabilities() adapters.Capabilities
}

// Run calls Detect on every detector concurrently and returns the installed
// ones as announced agents, in input order. Each agent is named after its
// provider. An adapter that errors, reports not installed, times out or has a
// provider the schema rejects is left out and logged. The result is never nil,
// so it marshals as an empty array.
//
// Detection results carry a local path. It is kept out of the announcement and
// out of logs.
func Run(ctx context.Context, log *slog.Logger, timeout time.Duration, detectors []Detector) []contracts.AnnouncedAgent {
	dctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	type result struct {
		idx int
		det adapters.Detection
		err error
	}
	// Buffered to len, so a Detect that outlives the deadline never blocks on send.
	ch := make(chan result, len(detectors))
	for i, d := range detectors {
		go func() {
			det, err := d.Detect(dctx)
			ch <- result{idx: i, det: det, err: err}
		}()
	}

	results := make([]*result, len(detectors))
collect:
	for range detectors {
		select {
		case r := <-ch:
			results[r.idx] = &r
		case <-dctx.Done():
			break collect
		}
	}

	out := make([]contracts.AnnouncedAgent, 0, len(detectors))
	seen := make(map[string]bool, len(detectors))
	for i, d := range detectors {
		provider := d.Provider()
		r := results[i]
		switch {
		case r == nil:
			log.Warn("agent detection timed out", "provider", provider)
			continue
		case r.err != nil:
			log.Warn("agent detection failed", "provider", provider, "error", r.err)
			continue
		case !r.det.Installed:
			log.Debug("agent not installed", "provider", provider)
			continue
		case !providerPattern.MatchString(provider) || len(provider) > maxField:
			log.Warn("agent provider rejected, not announced", "provider", provider)
			continue
		case d.Capabilities().Validate() != nil:
			// The server rejects the whole hello for one bad field, so a bad adapter is dropped here.
			log.Warn("agent capabilities rejected, not announced", "provider", provider)
			continue
		case seen[provider]:
			log.Warn("duplicate agent provider, not announced twice", "provider", provider)
			continue
		case len(out) == maxAgents:
			log.Warn("too many agents, not announced", "provider", provider)
			continue
		}
		seen[provider] = true
		out = append(out, announce(d, r.det))
	}
	log.Info("agent discovery finished", "announced", len(out))
	return out
}

func announce(d Detector, det adapters.Detection) contracts.AnnouncedAgent {
	a := contracts.AnnouncedAgent{
		Provider:     d.Provider(),
		Name:         d.Provider(),
		Capabilities: d.Capabilities().Announced(),
	}
	if v := det.Version; v != "" && len(v) <= maxField {
		a.Version = &v
	}
	return a
}
