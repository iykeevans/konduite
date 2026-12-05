package claudecode

import (
	"context"
	"io"
	"os"
	"os/exec"
)

// osRunner runs the real CLI. Stderr is discarded so provider output never
// reaches the runtime's logs.
type osRunner struct{}

func (osRunner) LookPath(name string) (string, error) {
	return exec.LookPath(name)
}

func (osRunner) Version(ctx context.Context, path string) (string, error) {
	out, err := exec.CommandContext(ctx, path, "--version").Output()
	return string(out), err
}

func (osRunner) Start(path string, args []string, dir string, stdin io.Reader) (Process, error) {
	// Not tied to the run's context: CommandContext would SIGKILL at once, and
	// the adapter stops the process itself, SIGINT first.
	cmd := exec.CommandContext(context.Background(), path, args...) //nolint:gosec // path comes from LookPath and args are fixed in claudecode.go
	cmd.Dir = dir
	cmd.Stdin = stdin
	cmd.Stderr = io.Discard
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &osProcess{cmd: cmd, stdout: stdout}, nil
}

type osProcess struct {
	cmd    *exec.Cmd
	stdout io.ReadCloser
}

func (p *osProcess) Stdout() io.Reader { return p.stdout }

func (p *osProcess) Wait() error { return p.cmd.Wait() }

func (p *osProcess) Interrupt() error { return p.cmd.Process.Signal(os.Interrupt) }

func (p *osProcess) Kill() error { return p.cmd.Process.Kill() }
