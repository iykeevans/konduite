package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == "codex" {
		fmt.Println("codex 0.0.0-test")
		os.Exit(0)
	}
	os.Exit(m.Run())
}
