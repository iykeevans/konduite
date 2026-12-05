package cli

import (
	"errors"
	"fmt"

	"github.com/iykeevans/konduite/runtime/internal/adapters"
	"github.com/iykeevans/konduite/runtime/internal/adapters/echo"
	"github.com/iykeevans/konduite/runtime/internal/adapters/subprocess"
	"github.com/iykeevans/konduite/runtime/internal/config"
)

// ErrDuplicateProvider is returned when two adapters announce the same provider,
// or a custom adapter reuses a built-in one. The dispatcher keys adapters by
// provider, so a silent overwrite would send work to the wrong agent.
var ErrDuplicateProvider = errors.New("custom adapter provider is already registered")

// customAdapters builds the adapters declared under adapters: in the config
// file. A bad entry stops agenthub start, so nothing runs half-configured.
func customAdapters(specs []config.CustomAdapter) ([]*subprocess.Adapter, error) {
	seen := map[string]bool{echo.Provider: true}
	out := make([]*subprocess.Adapter, 0, len(specs))
	for _, s := range specs {
		a, err := subprocess.New(subprocess.Spec{
			Provider: s.Provider,
			Command:  s.Command,
			Args:     s.Args,
			EnvAllow: s.EnvAllow,
			Capabilities: adapters.Capabilities{
				SupportsResume:    s.Capabilities.SupportsResume,
				SupportsCancel:    s.Capabilities.SupportsCancel,
				SupportsStreaming: s.Capabilities.SupportsStreaming,
				SessionScope:      s.Capabilities.SessionScope,
			},
		})
		if err != nil {
			return nil, err
		}
		if seen[s.Provider] {
			return nil, fmt.Errorf("%w: %q", ErrDuplicateProvider, s.Provider)
		}
		seen[s.Provider] = true
		out = append(out, a)
	}
	return out, nil
}
