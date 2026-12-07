package webpush

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
)

type fakeSubscriptions struct{ saved []Subscription }

func (f *fakeSubscriptions) Upsert(_ context.Context, _ uuid.UUID, s Subscription) (uuid.UUID, error) {
	f.saved = append(f.saved, s)
	return uuid.New(), nil
}

func (f *fakeSubscriptions) DeleteOwn(context.Context, uuid.UUID, uuid.UUID) (bool, error) {
	return false, nil
}

func TestRegisterAcceptsOnlyBrowserPushServices(t *testing.T) {
	tests := []struct {
		name     string
		endpoint string
		ok       bool
	}{
		{"Chrome", "https://fcm.googleapis.com/fcm/send/abc", true},
		{"Firefox", "https://updates.push.services.mozilla.com/wpush/v2/abc", true},
		{"Safari", "https://web.push.apple.com/abc", true},
		{"Edge", "https://wns2-par02p.notify.windows.com/w/?token=abc", true},
		{"plain http", "http://fcm.googleapis.com/fcm/send/abc", false},
		{"internal host", "https://metadata.google.internal/latest", false},
		{"loopback", "https://127.0.0.1/x", false},
		{"look-alike suffix", "https://evilpush.apple.com.example.net/x", false},
		{"look-alike prefix", "https://notfcm.googleapis.com/x", false},
		{"credentials in the URL", "https://user:pass@fcm.googleapis.com/x", false},
		{"another port", "https://fcm.googleapis.com:8443/x", false},
		{"not a URL", "::", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := &fakeSubscriptions{}
			svc := NewService(store)
			p := auth.Principal{Kind: auth.KindUser, ID: uuid.New()}

			_, err := svc.Register(t.Context(), p, Subscription{Endpoint: tt.endpoint, P256dh: "key", Auth: "auth"})

			if tt.ok && (err != nil || len(store.saved) != 1) {
				t.Fatalf("err = %v, saved = %d", err, len(store.saved))
			}
			if e, isErr := errs.As(err); !tt.ok && (!isErr || e.Kind != errs.KindInvalid || len(store.saved) != 0) {
				t.Fatalf("err = %v, saved = %d, want invalid", err, len(store.saved))
			}
		})
	}
}

func TestOnlyAnUnscopedUserManagesSubscriptions(t *testing.T) {
	svc := NewService(&fakeSubscriptions{})
	sub := Subscription{Endpoint: "https://fcm.googleapis.com/x", P256dh: "k", Auth: "a"}
	for _, p := range []auth.Principal{
		{Kind: auth.KindAgent, ID: uuid.New()},
		{Kind: auth.KindUser, ID: uuid.New(), WorkspaceScope: uuid.New()},
		{},
	} {
		if _, err := svc.Register(t.Context(), p, sub); err == nil {
			t.Errorf("Register allowed %+v", p)
		}
	}
	err := svc.Delete(t.Context(), auth.Principal{Kind: auth.KindUser, ID: uuid.New()}, uuid.New())
	if e, ok := errs.As(err); !ok || e.Kind != errs.KindNotFound {
		t.Errorf("deleting someone else's subscription = %v, want not found", err)
	}
}
