package inbox_test

import (
	"path/filepath"
	"testing"

	"github.com/iykeevans/konduite/runtime/internal/inbox"
)

func TestRunRecordsSurviveReopenAndAreDroppedOnDelete(t *testing.T) {
	path := filepath.Join(t.TempDir(), "inbox.db")
	in, err := inbox.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if recs, err := in.Runs(); err != nil || len(recs) != 0 {
		t.Fatalf("Runs on a fresh file = %v, %v; want none", recs, err)
	}
	if err := in.PutRun("d1", []byte(`{"n":1}`)); err != nil {
		t.Fatal(err)
	}
	if err := in.PutRun("d2", []byte(`{"n":2}`)); err != nil {
		t.Fatal(err)
	}
	if err := in.DeleteRun("d2"); err != nil {
		t.Fatal(err)
	}
	if err := in.DeleteRun("never-ran"); err != nil {
		t.Fatalf("DeleteRun(unknown) = %v, want nil", err)
	}
	if err := in.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := inbox.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reopened.Close() }()
	got, err := reopened.Runs()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || string(got["d1"]) != `{"n":1}` {
		t.Fatalf("runs after reopen = %v, want only d1", got)
	}
}
