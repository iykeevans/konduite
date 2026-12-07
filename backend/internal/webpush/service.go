// Package webpush sends a browser notification for each notification row, to
// the browsers its user asked to be notified on.
package webpush

import (
	"context"
	"net/url"
	"strings"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
)

// Subscription is a browser's push subscription.
type Subscription struct {
	ID       uuid.UUID
	Endpoint string
	P256dh   string
	Auth     string
}

// Subscriptions stores a user's own subscriptions.
type Subscriptions interface {
	Upsert(ctx context.Context, userID uuid.UUID, s Subscription) (uuid.UUID, error)
	DeleteOwn(ctx context.Context, userID, id uuid.UUID) (bool, error)
}

// Service manages subscriptions. They belong to a person, not a workspace, so
// there is no authz.Can resource: every query is limited to the caller's own
// rows.
type Service struct{ store Subscriptions }

// NewService returns a Service over store.
func NewService(store Subscriptions) *Service { return &Service{store: store} }

// The worker POSTs to the endpoint a user registers, so only the browsers'
// push services are accepted. Anything else would let a user aim the worker at
// an internal address.
var (
	pushHosts        = []string{"fcm.googleapis.com", "web.push.apple.com", "updates.push.services.mozilla.com"}
	pushHostSuffixes = []string{".push.apple.com", ".push.services.mozilla.com", ".notify.windows.com"}
)

func pushEndpoint(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || (u.Port() != "" && u.Port() != "443") || len(raw) > 2048 {
		return false
	}
	host := strings.ToLower(u.Hostname())
	for _, h := range pushHosts {
		if host == h {
			return true
		}
	}
	for _, suffix := range pushHostSuffixes {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	return false
}

func owner(p auth.Principal) error {
	if p.Kind != auth.KindUser || p.ID == uuid.Nil || p.WorkspaceScope != uuid.Nil {
		return errs.Unauthenticated("a signed-in user is required")
	}
	return nil
}

// Register stores the caller's browser subscription and returns its id.
// Registering the same endpoint again moves it to the caller.
func (s *Service) Register(ctx context.Context, p auth.Principal, sub Subscription) (uuid.UUID, error) {
	if err := owner(p); err != nil {
		return uuid.Nil, err
	}
	fields := map[string]string{}
	if !pushEndpoint(sub.Endpoint) {
		fields["endpoint"] = "must be a browser push service URL"
	}
	if sub.P256dh == "" || len(sub.P256dh) > 255 {
		fields["p256dh"] = "required"
	}
	if sub.Auth == "" || len(sub.Auth) > 255 {
		fields["auth"] = "required"
	}
	if len(fields) > 0 {
		return uuid.Nil, errs.Invalid("invalid push subscription", fields)
	}
	return s.store.Upsert(ctx, p.ID, sub)
}

// Delete removes one of the caller's subscriptions.
func (s *Service) Delete(ctx context.Context, p auth.Principal, id uuid.UUID) error {
	if err := owner(p); err != nil {
		return err
	}
	ok, err := s.store.DeleteOwn(ctx, p.ID, id)
	if err != nil {
		return err
	}
	if !ok {
		return errs.NotFound("subscription not found")
	}
	return nil
}
