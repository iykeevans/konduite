package activity_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/activity"
	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
)

var t0 = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

type fakeSource struct {
	name  string
	items []activity.Item
	err   error
	calls int
}

func (f *fakeSource) Name() string { return f.name }

func (f *fakeSource) List(_ context.Context, _ uuid.UUID, before activity.Position, limit int) ([]activity.Item, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	var out []activity.Item
	for _, it := range f.items {
		if before.IsZero() || it.Position().Before(before) {
			out = append(out, it)
		}
	}
	slices.SortFunc(out, func(a, b activity.Item) int { return -a.Position().Compare(b.Position()) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func item(kind string, secs int) activity.Item {
	return activity.Item{ID: uuid.New(), Kind: kind, OccurredAt: t0.Add(time.Duration(secs) * time.Second)}
}

type stubAuthz struct {
	err    error
	action authz.Action
	res    authz.Resource
}

func (s *stubAuthz) Can(_ context.Context, _ auth.Principal, a authz.Action, r authz.Resource) error {
	s.action, s.res = a, r
	return s.err
}

var caller = auth.Principal{ID: uuid.New(), Kind: auth.KindUser}

func TestListMergesSourcesNewestFirst(t *testing.T) {
	a := &fakeSource{name: "a", items: []activity.Item{item("a.x", 5), item("a.x", 1)}}
	b := &fakeSource{name: "b", items: []activity.Item{item("b.x", 4), item("b.x", 2)}}
	svc := activity.NewService(&stubAuthz{}, a, b)

	page, err := svc.List(t.Context(), caller, uuid.New(), activity.Position{}, 10)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, it := range page.Items {
		got = append(got, it.Kind)
	}
	want := []string{"a.x", "b.x", "b.x", "a.x"}
	if !slices.Equal(got, want) || page.Next != nil {
		t.Fatalf("kinds = %v next = %v, want %v and no next", got, page.Next, want)
	}
}

func TestListPagesWithoutGapsOrRepeats(t *testing.T) {
	a := &fakeSource{name: "a"}
	b := &fakeSource{name: "b"}
	// Equal timestamps across sources exercise the id tie-break.
	for i := range 7 {
		a.items = append(a.items, item("a.x", i/2))
		b.items = append(b.items, item("b.x", i/2))
	}
	svc := activity.NewService(&stubAuthz{}, a, b)

	seen := map[uuid.UUID]bool{}
	var pos activity.Position
	for pages := 0; ; pages++ {
		if pages > 10 {
			t.Fatal("did not terminate")
		}
		page, err := svc.List(t.Context(), caller, uuid.New(), pos, 3)
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range page.Items {
			if seen[it.ID] {
				t.Fatalf("item %v returned twice", it.ID)
			}
			seen[it.ID] = true
		}
		if page.Next == nil {
			break
		}
		if len(page.Items) != 3 {
			t.Fatalf("non-final page has %d items", len(page.Items))
		}
		pos = *page.Next
	}
	if len(seen) != 14 {
		t.Fatalf("saw %d items, want 14", len(seen))
	}
}

func TestListRejectsLimitBelowOne(t *testing.T) {
	svc := activity.NewService(&stubAuthz{})
	_, err := svc.List(t.Context(), caller, uuid.New(), activity.Position{}, 0)
	if e, ok := errs.As(err); !ok || e.Kind != errs.KindInvalid {
		t.Fatalf("err = %v, want invalid", err)
	}
}

func TestListAuthorizesProjectViewBeforeReadingSources(t *testing.T) {
	project := uuid.New()
	az := &stubAuthz{}
	svc := activity.NewService(az, &fakeSource{name: "a"})
	if _, err := svc.List(t.Context(), caller, project, activity.Position{}, 5); err != nil {
		t.Fatal(err)
	}
	if az.action != authz.ActionViewProject || az.res.ProjectID != project {
		t.Fatalf("checked %v on %+v", az.action, az.res)
	}

	tests := []struct {
		name string
		err  error
	}{
		{"forbidden hides the project", errs.Forbidden("no")},
		{"not found stays 404", errs.NotFound("project not found")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			src := &fakeSource{name: "a"}
			svc := activity.NewService(&stubAuthz{err: tc.err}, src)
			_, err := svc.List(t.Context(), caller, project, activity.Position{}, 5)
			if e, ok := errs.As(err); !ok || e.Kind != errs.KindNotFound {
				t.Fatalf("err = %v, want not found", err)
			}
			if src.calls != 0 {
				t.Fatal("source read before authorization")
			}
		})
	}
}

func TestListFailsWhenASourceFails(t *testing.T) {
	boom := errors.New("boom")
	svc := activity.NewService(&stubAuthz{}, &fakeSource{name: "a"}, &fakeSource{name: "b", err: boom})
	if _, err := svc.List(t.Context(), caller, uuid.New(), activity.Position{}, 5); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want boom", err)
	}
}
