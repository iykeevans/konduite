package integrations_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/integrations"
)

const outboundToken = "xoxb-outbound-test-token" //nolint:gosec // fake token for tests

// slackReply is one canned answer from the fake Slack Web API.
type slackReply struct {
	status     int
	retryAfter string
	body       string
}

// fakeSlackAPI serves replies in order; once they run out it answers ok.
type fakeSlackAPI struct {
	srv  *httptest.Server
	hits atomic.Int32

	mu      sync.Mutex
	replies []slackReply
	auth    string
}

func newFakeSlackAPI(t *testing.T, replies ...slackReply) *fakeSlackAPI {
	t.Helper()
	f := &fakeSlackAPI{replies: replies}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.hits.Add(1)
		f.mu.Lock()
		f.auth = r.Header.Get("Authorization")
		reply := slackReply{status: http.StatusOK, body: `{"ok":true,"channel":"C1"}`}
		if len(f.replies) > 0 {
			reply = f.replies[0]
			f.replies = f.replies[1:]
		}
		f.mu.Unlock()
		if reply.retryAfter != "" {
			w.Header().Set("Retry-After", reply.retryAfter)
		}
		w.WriteHeader(reply.status)
		_, _ = w.Write([]byte(reply.body))
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeSlackAPI) lastAuth() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.auth
}

func (f *fakeSlackAPI) client() *integrations.SlackClient {
	return integrations.NewSlackClient(integrations.SlackConfig{APIBase: f.srv.URL})
}

// fakeClock is the limiter's clock; tests move it forward by hand.
type fakeClock struct{ now time.Time }

func (c *fakeClock) Now() time.Time { return c.now }

type outboundFixture struct {
	repo        *fakeRepo
	api         *fakeSlackAPI
	clock       *fakeClock
	out         *integrations.Outbound
	cipher      *integrations.Cipher
	integration uuid.UUID
}

// addIntegration stores a healthy integration in workspace ws with a token
// sealed the way Service.Complete seals it (AAD slack:<workspace>:<team>).
func (f *outboundFixture) addIntegration(t *testing.T, ws uuid.UUID, team string) uuid.UUID {
	t.Helper()
	id := uuid.New()
	sealed, err := f.cipher.Seal([]byte(outboundToken), []byte("slack:"+ws.String()+":"+team))
	if err != nil {
		t.Fatal(err)
	}
	f.repo.stored[id] = integrations.Stored{
		Integration: integrations.Integration{
			ID: id, WorkspaceID: ws, Provider: "slack", ExternalID: team, Health: integrations.HealthHealthy,
		},
		TokenCiphertext: sealed,
	}
	return id
}

func newOutboundFixture(t *testing.T, replies ...slackReply) outboundFixture {
	t.Helper()
	key := make([]byte, 32)
	cipher, err := integrations.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	api := newFakeSlackAPI(t, replies...)
	clk := &fakeClock{now: time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)}
	repo := newFakeRepo()
	f := outboundFixture{
		repo: repo, api: api, clock: clk, cipher: cipher,
		out: integrations.NewOutbound(repo, cipher, api.client(), integrations.NewRateLimiter(clk.Now)),
	}
	f.integration = f.addIntegration(t, uuid.New(), "T1")
	return f
}

func TestOutboundCallRateLimitBacksOffWithoutDroppingTheSend(t *testing.T) {
	f := newOutboundFixture(t,
		slackReply{status: http.StatusTooManyRequests, retryAfter: "7", body: `{"ok":false,"error":"ratelimited"}`},
	)
	params := url.Values{"channel": {"C1"}, "text": {"hi"}}
	var out struct {
		Channel string `json:"channel"`
	}

	err := f.out.Call(t.Context(), f.integration, "chat.postMessage", params, &out)
	var rl *integrations.RateLimitedError
	if !errors.As(err, &rl) || rl.RetryAfter != 7*time.Second {
		t.Fatalf("first call err = %v, want RateLimitedError with 7s", err)
	}
	if got := f.api.lastAuth(); got != "Bearer "+outboundToken {
		t.Errorf("Authorization = %q, want the decrypted bot token as a bearer", got)
	}

	// Inside the window the platform does not contact Slack at all.
	f.clock.now = f.clock.now.Add(3 * time.Second)
	err = f.out.Call(t.Context(), f.integration, "chat.postMessage", params, &out)
	if !errors.As(err, &rl) || rl.RetryAfter != 4*time.Second {
		t.Fatalf("blocked call err = %v, want RateLimitedError with the 4s left", err)
	}
	if hits := f.api.hits.Load(); hits != 1 {
		t.Errorf("Slack hits while blocked = %d, want 1", hits)
	}

	// After the window the same send goes through: nothing was dropped.
	f.clock.now = f.clock.now.Add(4 * time.Second)
	if err := f.out.Call(t.Context(), f.integration, "chat.postMessage", params, &out); err != nil {
		t.Fatalf("call after the window: %v", err)
	}
	if out.Channel != "C1" || f.api.hits.Load() != 2 {
		t.Errorf("out = %+v hits = %d, want the retried send to land", out, f.api.hits.Load())
	}
	if h := f.repo.stored[f.integration].Health; h != integrations.HealthHealthy {
		t.Errorf("health = %q after a rate limit, want healthy", h)
	}
}

func TestOutboundCallRateLimitIsPerWorkspace(t *testing.T) {
	f := newOutboundFixture(t, slackReply{status: http.StatusTooManyRequests, retryAfter: "30", body: `{}`})
	if err := f.out.Call(t.Context(), f.integration, "chat.postMessage", nil, nil); err == nil {
		t.Fatal("expected a rate-limit error")
	}

	other := f.addIntegration(t, uuid.New(), "T2")
	if err := f.out.Call(t.Context(), other, "chat.postMessage", nil, nil); err != nil {
		t.Errorf("other workspace call = %v, want it to go through", err)
	}
}

func TestOutboundCallRevokedTokenMarksIntegrationRevoked(t *testing.T) {
	f := newOutboundFixture(t, slackReply{status: http.StatusOK, body: `{"ok":false,"error":"token_revoked"}`})

	err := f.out.Call(t.Context(), f.integration, "chat.postMessage", nil, nil)
	if !errors.Is(err, integrations.ErrTokenRevoked) {
		t.Fatalf("err = %v, want ErrTokenRevoked", err)
	}
	if h := f.repo.stored[f.integration].Health; h != integrations.HealthRevoked {
		t.Fatalf("health = %q, want revoked", h)
	}

	err = f.out.Call(t.Context(), f.integration, "chat.postMessage", nil, nil)
	if !errors.Is(err, integrations.ErrTokenRevoked) {
		t.Errorf("second call err = %v, want ErrTokenRevoked", err)
	}
	if hits := f.api.hits.Load(); hits != 1 {
		t.Errorf("Slack hits = %d, want 1 (a revoked integration is not called again)", hits)
	}
}

func TestOutboundCallErrorClassification(t *testing.T) {
	tests := map[string]struct {
		reply         slackReply
		wantRevoked   bool
		wantRateLimit bool
		wantErr       bool
	}{
		"success":                  {reply: slackReply{status: http.StatusOK, body: `{"ok":true}`}},
		"invalid_auth revokes":     {reply: slackReply{status: http.StatusOK, body: `{"ok":false,"error":"invalid_auth"}`}, wantRevoked: true, wantErr: true},
		"account_inactive revokes": {reply: slackReply{status: http.StatusOK, body: `{"ok":false,"error":"account_inactive"}`}, wantRevoked: true, wantErr: true},
		"not_authed revokes":       {reply: slackReply{status: http.StatusOK, body: `{"ok":false,"error":"not_authed"}`}, wantRevoked: true, wantErr: true},
		"ratelimited in body":      {reply: slackReply{status: http.StatusOK, body: `{"ok":false,"error":"ratelimited"}`}, wantRateLimit: true, wantErr: true},
		"channel_not_found":        {reply: slackReply{status: http.StatusOK, body: `{"ok":false,"error":"channel_not_found"}`}, wantErr: true},
		"server error":             {reply: slackReply{status: http.StatusInternalServerError, body: `oops`}, wantErr: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			f := newOutboundFixture(t, tt.reply)
			err := f.out.Call(t.Context(), f.integration, "chat.postMessage", nil, nil)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			var rl *integrations.RateLimitedError
			if errors.As(err, &rl) != tt.wantRateLimit {
				t.Errorf("rate limited = %v, want %v", !tt.wantRateLimit, tt.wantRateLimit)
			}
			if errors.Is(err, integrations.ErrTokenRevoked) != tt.wantRevoked {
				t.Errorf("revoked = %v, want %v", !tt.wantRevoked, tt.wantRevoked)
			}
			if got := f.repo.stored[f.integration].Health == integrations.HealthRevoked; got != tt.wantRevoked {
				t.Errorf("stored health revoked = %v, want %v", got, tt.wantRevoked)
			}
		})
	}
}

func TestOutboundCallErrorsNeverCarryTheToken(t *testing.T) {
	f := newOutboundFixture(t, slackReply{status: http.StatusOK, body: `{"ok":false,"error":"` + outboundToken + `"}`})
	err := f.out.Call(t.Context(), f.integration, "chat.postMessage", nil, nil)
	if err == nil {
		t.Fatal("expected an error")
	}
	if strings.Contains(err.Error(), outboundToken) {
		t.Errorf("error leaks the token: %q", err.Error())
	}
}
