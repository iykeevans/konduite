package webpush

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	lib "github.com/SherClockHolmes/webpush-go"
)

// VAPID identifies this server to push services.
type VAPID struct {
	PublicKey  string
	PrivateKey string
	// Subject is a mailto: or https: contact for the push service.
	Subject string
}

// VAPIDPush returns the Push that encrypts for the browser and signs with v.
func VAPIDPush(v VAPID) Push {
	client := &http.Client{
		Timeout: 10 * time.Second,
		// A redirect could leave the allowed push services.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	// webpush-go adds "mailto:" to any subscriber that is not an https: URL.
	subscriber := strings.TrimPrefix(v.Subject, "mailto:")
	return func(ctx context.Context, s Subscription, payload []byte) (Result, error) {
		resp, err := lib.SendNotificationWithContext(ctx, payload,
			&lib.Subscription{Endpoint: s.Endpoint, Keys: lib.Keys{Auth: s.Auth, P256dh: s.P256dh}},
			&lib.Options{
				HTTPClient: client, Subscriber: subscriber, TTL: int(maxAge / time.Second),
				VAPIDPublicKey: v.PublicKey, VAPIDPrivateKey: v.PrivateKey,
			})
		if err != nil {
			return Result{}, err
		}
		defer func() { _ = resp.Body.Close() }()
		seconds, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
		return Result{Status: resp.StatusCode, RetryAfter: time.Duration(seconds) * time.Second}, nil
	}
}
