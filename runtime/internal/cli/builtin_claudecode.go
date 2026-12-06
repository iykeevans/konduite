package cli

import (
	"log/slog"
	"os"

	"github.com/iykeevans/konduite/runtime/internal/adapters/claudecode"
)

// newClaudeCodeAdapter runs claude in the directory agenthub start was
// launched from, since a delivery carries no project path. If the working
// directory cannot be read, the CLI inherits the process directory.
func newClaudeCodeAdapter(log *slog.Logger) *claudecode.Adapter {
	a := claudecode.NewSystem().WithLogger(log)
	if wd, err := os.Getwd(); err == nil {
		a.WithWorkDir(wd)
	}
	return a
}
