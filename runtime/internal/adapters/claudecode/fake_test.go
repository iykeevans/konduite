package claudecode

import (
	"context"
	"io"
	"sync"
)

// fakeRunner stands in for the claude binary. It records how each process was
// started and replays scripted stdout lines.
type fakeRunner struct {
	mu         sync.Mutex
	lookErr    error
	path       string
	version    string
	versionErr error
	lines      []string
	hang       bool
	ignoreInt  bool
	exitErr    error
	startErr   error
	onInt      []string

	starts int
	args   []string
	dir    string
	stdin  string
	procs  []*fakeProcess
}

func (r *fakeRunner) LookPath(string) (string, error) {
	if r.lookErr != nil {
		return "", r.lookErr
	}
	return r.path, nil
}

func (r *fakeRunner) Version(ctx context.Context, _ string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return r.version, r.versionErr
}

func (r *fakeRunner) Start(_ string, args []string, dir string, stdin io.Reader) (Process, error) {
	if r.startErr != nil {
		return nil, r.startErr
	}
	in, err := io.ReadAll(stdin)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.starts++
	r.args = args
	r.dir = dir
	r.stdin = string(in)
	p := newFakeProcess(r.lines, r.onInt, r.hang, r.ignoreInt, r.exitErr)
	r.procs = append(r.procs, p)
	return p, nil
}

func (r *fakeRunner) startCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.starts
}

func (r *fakeRunner) process(i int) *fakeProcess {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.procs[i]
}

// fakeProcess writes its script to stdout and exits. With hang set it stays
// up until it is interrupted (unless ignoreInt) or killed.
type fakeProcess struct {
	pr        *io.PipeReader
	ignoreInt bool
	exitErr   error
	end       chan struct{}
	endOnce   sync.Once
	exited    chan struct{}

	mu         sync.Mutex
	interrupts int
	kills      int
}

func newFakeProcess(lines, onInt []string, hang, ignoreInt bool, exitErr error) *fakeProcess {
	pr, pw := io.Pipe()
	p := &fakeProcess{pr: pr, ignoreInt: ignoreInt, exitErr: exitErr, end: make(chan struct{}), exited: make(chan struct{})}
	go func() {
		defer close(p.exited)
		defer func() { _ = pw.Close() }()
		for _, l := range lines {
			if _, err := io.WriteString(pw, l+"\n"); err != nil {
				return
			}
		}
		if hang {
			<-p.end
			for _, l := range onInt {
				if _, err := io.WriteString(pw, l+"\n"); err != nil {
					return
				}
			}
		}
	}()
	return p
}

func (p *fakeProcess) Stdout() io.Reader { return p.pr }

func (p *fakeProcess) Wait() error {
	<-p.exited
	return p.exitErr
}

func (p *fakeProcess) Interrupt() error {
	p.mu.Lock()
	p.interrupts++
	p.mu.Unlock()
	if !p.ignoreInt {
		p.finish()
	}
	return nil
}

func (p *fakeProcess) Kill() error {
	p.mu.Lock()
	p.kills++
	p.mu.Unlock()
	p.finish()
	return nil
}

func (p *fakeProcess) finish() { p.endOnce.Do(func() { close(p.end) }) }

func (p *fakeProcess) counts() (interrupts, kills int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.interrupts, p.kills
}
