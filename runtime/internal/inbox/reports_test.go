package inbox_test

import (
	"path/filepath"
	"testing"

	"github.com/iykeevans/konduite/runtime/internal/inbox"
)

func TestReportRecordsSurviveReopenAndAreDroppedOnDelete(t *testing.T) {
	path := filepath.Join(t.TempDir(), "inbox.db")
	in, err := inbox.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if recs, err := in.Reports(); err != nil || len(recs) != 0 {
		t.Fatalf("Reports on a fresh file = %v, %v; want none", recs, err)
	}
	if err := in.PutReport("r1", []byte(`{"n":1}`)); err != nil {
		t.Fatal(err)
	}
	if err := in.PutReport("r2", []byte(`{"n":2}`)); err != nil {
		t.Fatal(err)
	}
	if err := in.DeleteReport("r2"); err != nil {
		t.Fatal(err)
	}
	if err := in.DeleteReport("never-reported"); err != nil {
		t.Fatalf("DeleteReport(unknown) = %v, want nil", err)
	}
	if err := in.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := inbox.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reopened.Close() }()
	got, err := reopened.Reports()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || string(got["r1"]) != `{"n":1}` {
		t.Fatalf("reports after reopen = %v, want only r1", got)
	}
}
