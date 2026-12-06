package claudecode

import (
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestOSRunnerStartsInDir(t *testing.T) {
	pwd, err := exec.LookPath("pwd")
	if err != nil {
		t.Skip("pwd not on PATH")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p, err := osRunner{}.Start(pwd, nil, dir, strings.NewReader(""))
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	out, err := io.ReadAll(p.Stdout())
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Wait(); err != nil {
		t.Fatalf("Wait() error = %v", err)
	}
	if got := strings.TrimSpace(string(out)); got != dir {
		t.Errorf("process dir = %q, want %q", got, dir)
	}
}
