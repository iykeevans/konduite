package integrations

import (
	"context"
	"errors"
	"log/slog"
	"net/url"

	"github.com/google/uuid"
)

// Outbound calls Slack's Web API for an installed integration with its stored
// bot token. It is the only path that uses a bot token outside OAuth. Callers
// must return its errors rather than treat them as success: a RateLimitedError
// means "send again after RetryAfter", and ErrTokenRevoked means the
// integration needs reinstalling.
type Outbound struct {
	repo    Repository
	cipher  *Cipher
	api     SlackAPI
	limiter *RateLimiter
}

// NewOutbound returns an Outbound.
func NewOutbound(repo Repository, cipher *Cipher, api SlackAPI, limiter *RateLimiter) *Outbound {
	return &Outbound{repo: repo, cipher: cipher, api: api, limiter: limiter}
}

// Call runs method on integrationID's workspace. The token is decrypted for
// this call only and never returned or logged. Out receives the decoded
// response when Slack succeeds.
func (o *Outbound) Call(ctx context.Context, integrationID uuid.UUID, method string, params url.Values, out any) error {
	stored, err := o.repo.Get(ctx, integrationID)
	if err != nil {
		return err
	}
	if stored.Health == HealthRevoked {
		return ErrTokenRevoked
	}
	if wait := o.limiter.Remaining(stored.WorkspaceID); wait > 0 {
		return &RateLimitedError{RetryAfter: wait}
	}
	token, err := o.cipher.Open(stored.TokenCiphertext, tokenContext(stored.WorkspaceID, stored.ExternalID))
	if err != nil {
		return errors.New("integrations: stored token cannot be decrypted")
	}

	err = o.api.Call(ctx, string(token), method, params, out)
	var rl *RateLimitedError
	switch {
	case errors.As(err, &rl):
		o.limiter.Block(stored.WorkspaceID, rl.RetryAfter)
		return err
	case errors.Is(err, ErrTokenRevoked):
		if err := o.repo.MarkRevoked(ctx, integrationID); err != nil {
			return err
		}
		slog.WarnContext(ctx, "slack rejected the bot token; integration marked revoked", "integration_id", integrationID)
		return ErrTokenRevoked
	}
	return err
}
