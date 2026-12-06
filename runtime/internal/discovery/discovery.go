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

// Status is what discovery concluded about one detector.
type Status string

// The values a Result can carry. StatusNoAdapter means installed on this
// machine but nothing is registered to run it.
const (
	StatusAnnounced    Status = "announced"
	StatusNotInstalled Status = "not_installed"
	StatusNoAdapter    Status = "no_adapter"
	StatusError        Status = "error"
	StatusTimeout      Status = "timeout"
	StatusRejected     Status = "rejected"
)

// Result is one detector's outcome. Agent is set only for StatusAnnounced.
type Result struct {
	Provider string
	Status   Status
	Agent    contracts.AnnouncedAgent
}

type detectOnly struct{ Detector }

// DetectOnly marks a detector whose provider has no registered adapter. An
// installed one is reported as StatusNoAdapter and never announced, because an
// announced agent that cannot run would accept work it drops.
func DetectOnly(d Detector) Detector { return detectOnly{d} }

// Run returns the agents Scan announces. The result is never nil, so it
// marshals as an empty array.
func Run(ctx context.Context, log *slog.Logger, timeout time.Duration, detectors []Detector) []contracts.AnnouncedAgent {
	return Announced(Scan(ctx, log, timeout, detectors))
}

// Announced returns the agents of the announced results, in order.
func Announced(results []Result) []contracts.AnnouncedAgent {
	out := make([]contracts.AnnouncedAgent, 0, len(results))
	for _, r := range results {
		if r.Status == StatusAnnounced {
			out = append(out, r.Agent)
		}
	}
	return out
}

// Scan calls Detect on every detector concurrently and returns one result per
// detector, in input order. Each announced agent is named after its provider.
// An adapter that errors, reports not installed, times out, has no registered
// adapter or has a provider the schema rejects is not announced and is logged.
//
// Detection results carry a local path. It is kept out of the announcement and
// out of logs.
func Scan(ctx context.Context, log *slog.Logger, timeout time.Duration, detectors []Detector) []Result {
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

	out := make([]Result, 0, len(detectors))
	seen := make(map[string]bool, len(detectors))
	announced := 0
	for i, d := range detectors {
		provider := d.Provider()
		r := results[i]
		_, noAdapter := d.(detectOnly)
		status := StatusAnnounced
		switch {
		case r == nil:
			log.Warn("agent detection timed out", "provider", provider)
			status = StatusTimeout
		case r.err != nil:
			log.Warn("agent detection failed", "provider", provider, "error", r.err)
			status = StatusError
		case !r.det.Installed:
			log.Debug("agent not installed", "provider", provider)
			status = StatusNotInstalled
		case noAdapter:
			log.Warn("agent installed but no adapter registered, not announced", "provider", provider)
			status = StatusNoAdapter
		case !providerPattern.MatchString(provider) || len(provider) > maxField:
			log.Warn("agent provider rejected, not announced", "provider", provider)
			status = StatusRejected
		case d.Capabilities().Validate() != nil:
			// The server rejects the whole hello for one bad field, so a bad adapter is dropped here.
			log.Warn("agent capabilities rejected, not announced", "provider", provider)
			status = StatusRejected
		case seen[provider]:
			log.Warn("duplicate agent provider, not announced twice", "provider", provider)
			status = StatusRejected
		case announced == maxAgents:
			log.Warn("too many agents, not announced", "provider", provider)
			status = StatusRejected
		}
		res := Result{Provider: provider, Status: status}
		if status == StatusAnnounced {
			seen[provider] = true
			announced++
			res.Agent = announce(d, r.det)
		}
		out = append(out, res)
	}
	log.Info("agent discovery finished", "announced", announced)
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
