package webpush

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestVAPIDPushSignsTheConfiguredContact(t *testing.T) {
	b64 := base64.RawURLEncoding.EncodeToString
	newKey := func() *ecdh.PrivateKey {
		k, err := ecdh.P256().GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	server, browser := newKey(), newKey()

	for _, subject := range []string{"mailto:ops@example.com", "https://example.com/contact"} {
		t.Run(subject, func(t *testing.T) {
			authorization := make(chan string, 1)
			pushService := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				authorization <- r.Header.Get("Authorization")
				w.WriteHeader(http.StatusCreated)
			}))
			defer pushService.Close()

			push := VAPIDPush(VAPID{PublicKey: b64(server.PublicKey().Bytes()), PrivateKey: b64(server.Bytes()), Subject: subject})
			_, err := push(context.Background(), Subscription{
				Endpoint: pushService.URL,
				P256dh:   b64(browser.PublicKey().Bytes()),
				Auth:     b64(make([]byte, 16)),
			}, []byte("{}"))
			if err != nil {
				t.Fatal(err)
			}

			token, _, _ := strings.Cut(strings.TrimPrefix(<-authorization, "vapid t="), ",")
			parts := strings.Split(token, ".")
			if len(parts) != 3 {
				t.Fatalf("token has %d parts, want 3", len(parts))
			}
			payload, err := base64.RawURLEncoding.DecodeString(parts[1])
			if err != nil {
				t.Fatal(err)
			}
			var claims struct {
				Sub string `json:"sub"`
			}
			if err := json.Unmarshal(payload, &claims); err != nil {
				t.Fatal(err)
			}
			if claims.Sub != subject {
				t.Errorf("sub = %q, want %q", claims.Sub, subject)
			}
		})
	}
}
