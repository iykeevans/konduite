package notifications_test

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/notifications"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
)

type fakeRepo struct {
	mu    sync.Mutex
	rows  []notifications.Notification
	clock time.Time
}

func (f *fakeRepo) add(ws, user uuid.UUID) notifications.Notification {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clock = f.clock.Add(time.Second)
	n := notifications.Notification{ID: uuid.New(), WorkspaceID: ws, UserID: user, EventID: uuid.New(),
		Kind: "message", CreatedAt: f.clock}
	f.rows = append(f.rows, n)
	return n
}

func (f *fakeRepo) List(_ context.Context, q notifications.ListFilter) ([]notifications.Notification, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []notifications.Notification
	for _, n := range slices.Backward(f.rows) {
		if n.UserID != q.UserID || n.WorkspaceID != q.WorkspaceID || (q.UnreadOnly && n.ReadAt != nil) {
			continue
		}
		if q.After != nil && !n.CreatedAt.Before(q.After.CreatedAt) {
			continue
		}
		out = append(out, n)
		if len(out) == q.Limit {
			break
		}
	}
	return out, nil
}

func (f *fakeRepo) Get(_ context.Context, user, id uuid.UUID) (notifications.Notification, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, n := range f.rows {
		if n.ID == id && n.UserID == user {
			return n, nil
		}
	}
	return notifications.Notification{}, notifications.ErrNotFound
}

func (f *fakeRepo) MarkRead(_ context.Context, user, id uuid.UUID) (notifications.Notification, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, n := range f.rows {
		if n.ID == id && n.UserID == user {
			if n.ReadAt == nil {
				now := f.clock.Add(time.Hour)
				f.rows[i].ReadAt = &now
			}
			return f.rows[i], nil
		}
	}
	return notifications.Notification{}, notifications.ErrNotFound
}

func (f *fakeRepo) MarkAllRead(_ context.Context, user, ws uuid.UUID) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var count int64
	for i, n := range f.rows {
		if n.UserID == user && n.WorkspaceID == ws && n.ReadAt == nil {
			now := f.clock
			f.rows[i].ReadAt = &now
			count++
		}
	}
	return count, nil
}

type fakeMemberships map[[2]uuid.UUID]authz.Role

func (f fakeMemberships) Role(_ context.Context, ws, user uuid.UUID) (authz.Role, error) {
	r, ok := f[[2]uuid.UUID{ws, user}]
	if !ok {
		return "", authz.ErrNotMember
	}
	return r, nil
}

type fixture struct {
	svc       *notifications.Service
	repo      *fakeRepo
	alice     auth.Principal
	bob       auth.Principal
	stranger  auth.Principal
	workspace uuid.UUID
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	user := func() auth.Principal { return auth.Principal{Kind: auth.KindUser, ID: uuid.New()} }
	f := fixture{repo: &fakeRepo{clock: time.Unix(1_700_000_000, 0)}, alice: user(), bob: user(), stranger: user(), workspace: uuid.New()}
	m := fakeMemberships{
		{f.workspace, f.alice.ID}: authz.RoleDeveloper,
		{f.workspace, f.bob.ID}:   authz.RoleProjectManager,
	}
	f.svc = notifications.NewService(f.repo, authz.New(m))
	return f
}

func isKind(err error, kind errs.Kind) bool {
	e, ok := errs.As(err)
	return ok && e.Kind == kind
}

func TestListShowsOnlyTheCallersOwnNotifications(t *testing.T) {
	f := newFixture(t)
	mine := f.repo.add(f.workspace, f.alice.ID)
	f.repo.add(f.workspace, f.bob.ID)

	page, err := f.svc.List(t.Context(), f.alice, notifications.ListInput{WorkspaceID: f.workspace, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].ID != mine.ID {
		t.Fatalf("items = %+v, want only %s", page.Items, mine.ID)
	}
}

func TestListPaginatesNewestFirst(t *testing.T) {
	f := newFixture(t)
	oldest := f.repo.add(f.workspace, f.alice.ID)
	mid := f.repo.add(f.workspace, f.alice.ID)
	newest := f.repo.add(f.workspace, f.alice.ID)

	first, err := f.svc.List(t.Context(), f.alice, notifications.ListInput{WorkspaceID: f.workspace, Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Items) != 2 || first.Items[0].ID != newest.ID || first.Items[1].ID != mid.ID || first.Next == nil {
		t.Fatalf("first page = %+v", first)
	}
	second, err := f.svc.List(t.Context(), f.alice, notifications.ListInput{WorkspaceID: f.workspace, Limit: 2, After: first.Next})
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Items) != 1 || second.Items[0].ID != oldest.ID || second.Next != nil {
		t.Fatalf("second page = %+v", second)
	}
}

func TestListUnreadOnly(t *testing.T) {
	f := newFixture(t)
	read := f.repo.add(f.workspace, f.alice.ID)
	unread := f.repo.add(f.workspace, f.alice.ID)
	if _, err := f.svc.MarkRead(t.Context(), f.alice, read.ID); err != nil {
		t.Fatal(err)
	}
	page, err := f.svc.List(t.Context(), f.alice, notifications.ListInput{WorkspaceID: f.workspace, UnreadOnly: true, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].ID != unread.ID {
		t.Fatalf("items = %+v, want only the unread one", page.Items)
	}
}

func TestListRequiresWorkspaceMembership(t *testing.T) {
	f := newFixture(t)
	if _, err := f.svc.List(t.Context(), f.stranger, notifications.ListInput{WorkspaceID: f.workspace, Limit: 10}); !isKind(err, errs.KindNotFound) {
		t.Fatalf("err = %v, want not found", err)
	}
	if _, err := f.svc.List(t.Context(), f.alice, notifications.ListInput{Limit: 10}); !isKind(err, errs.KindInvalid) {
		t.Fatalf("err = %v, want invalid", err)
	}
}

func TestMarkReadIsIdempotentAndKeepsTheFirstTime(t *testing.T) {
	f := newFixture(t)
	n := f.repo.add(f.workspace, f.alice.ID)
	first, err := f.svc.MarkRead(t.Context(), f.alice, n.ID)
	if err != nil || first.ReadAt == nil {
		t.Fatalf("first = %+v, %v", first, err)
	}
	second, err := f.svc.MarkRead(t.Context(), f.alice, n.ID)
	if err != nil || second.ReadAt == nil || !second.ReadAt.Equal(*first.ReadAt) {
		t.Fatalf("second = %+v, %v; want read_at %v kept", second, err, first.ReadAt)
	}
}

func TestMarkReadOfSomeoneElsesNotificationIsNotFound(t *testing.T) {
	f := newFixture(t)
	n := f.repo.add(f.workspace, f.bob.ID)
	if _, err := f.svc.MarkRead(t.Context(), f.alice, n.ID); !isKind(err, errs.KindNotFound) {
		t.Fatalf("err = %v, want not found", err)
	}
	if f.repo.rows[0].ReadAt != nil {
		t.Fatal("bob's notification was marked read")
	}
}

func TestMarkReadAfterLeavingTheWorkspaceIsNotFound(t *testing.T) {
	f := newFixture(t)
	n := f.repo.add(f.workspace, f.stranger.ID)
	if _, err := f.svc.MarkRead(t.Context(), f.stranger, n.ID); !isKind(err, errs.KindNotFound) {
		t.Fatalf("err = %v, want not found", err)
	}
}

func TestMarkAllReadTouchesOnlyTheCallersWorkspaceRows(t *testing.T) {
	f := newFixture(t)
	f.repo.add(f.workspace, f.alice.ID)
	f.repo.add(f.workspace, f.alice.ID)
	bobs := f.repo.add(f.workspace, f.bob.ID)

	count, err := f.svc.MarkAllRead(t.Context(), f.alice, f.workspace)
	if err != nil || count != 2 {
		t.Fatalf("count = %d, %v; want 2", count, err)
	}
	for _, n := range f.repo.rows {
		if n.ID == bobs.ID && n.ReadAt != nil {
			t.Fatal("bob's notification was marked read")
		}
	}
	if _, err := f.svc.MarkAllRead(t.Context(), f.stranger, f.workspace); !isKind(err, errs.KindNotFound) {
		t.Fatalf("stranger err = %v, want not found", err)
	}
}

func TestNonUserPrincipalsAreRefused(t *testing.T) {
	f := newFixture(t)
	rt := auth.Principal{Kind: auth.Kind("runtime"), ID: f.alice.ID}
	if _, err := f.svc.List(t.Context(), rt, notifications.ListInput{WorkspaceID: f.workspace, Limit: 10}); err == nil {
		t.Fatal("runtime principal listed notifications")
	}
}
