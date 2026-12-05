package inbox_test

import (
	"path/filepath"
	"testing"

	"github.com/iykeevans/konduite/runtime/internal/inbox"
)

func TestHoldRecordsSurviveReopenAndAreReleasedOnDelete(t *testing.T) {
	path := filepath.Join(t.TempDir(), "inbox.db")
	in, err := inbox.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := in.PutHold("d1", []byte(`{"frame":1}`)); err != nil {
		t.Fatal(err)
	}
	if err := in.PutHold("d2", []byte(`{"frame":2}`)); err != nil {
		t.Fatal(err)
	}
	if err := in.DeleteHold("d2"); err != nil {
		t.Fatal(err)
	}
	if err := in.DeleteHold("never-held"); err != nil {
		t.Fatalf("DeleteHold(unknown) = %v, want nil", err)
	}
	if err := in.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := inbox.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reopened.Close() }()
	got, err := reopened.Holds()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || string(got["d1"]) != `{"frame":1}` {
		t.Fatalf("holds after reopen = %v, want only d1", got)
	}
}

func TestHoldsOnAFreshFileIsEmpty(t *testing.T) {
	in, err := inbox.Open(filepath.Join(t.TempDir(), "inbox.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = in.Close() }()
	got, err := in.Holds()
	if err != nil || len(got) != 0 {
		t.Fatalf("Holds() = %v, %v; want empty, nil", got, err)
	}
}
