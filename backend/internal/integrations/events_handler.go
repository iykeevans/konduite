package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"golang.org/x/time/rate"

	"github.com/iykeevans/konduite/backend/internal/platform/httpx"
)

const (
	maxEventBodyBytes = 1 << 20
	eventTimeout      = 2 * time.Second
	defaultEventRate  = rate.Limit(50)
	defaultEventBurst = 100
)

var (
	slackTeamIDPattern = regexp.MustCompile(`^[A-Z0-9]{2,32}$`)
	slackEventPattern  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	eventTypePattern   = regexp.MustCompile(`^[a-z0-9_.:]{1,64}$`)
)

// EventsConfig is what an EventsHandler needs. Rate and Burst are the
// per-team limit and default to 50 events a second with a burst of 100.
type EventsConfig struct {
	Store         InboundStore
	SigningSecret []byte
	AppID         string
	Now           func() time.Time
	Rate          rate.Limit
	Burst         int
	Meter         metric.Meter
}

// EventsHandler receives Slack Events API requests.
type EventsHandler struct {
	store   InboundStore
	secret  []byte
	appID   string
	now     func() time.Time
	rate    rate.Limit
	burst   int
	counter metric.Int64Counter

	mu       sync.Mutex
	limiters map[string]*rate.Limiter
}

// NewEventsHandler returns an EventsHandler.
func NewEventsHandler(cfg EventsConfig) *EventsHandler {
	h := &EventsHandler{
		store: cfg.Store, secret: cfg.SigningSecret, appID: cfg.AppID, now: cfg.Now,
		rate: cfg.Rate, burst: cfg.Burst, limiters: map[string]*rate.Limiter{},
	}
	if h.now == nil {
		h.now = time.Now
	}
	if h.rate == 0 {
		h.rate = defaultEventRate
	}
	if h.burst == 0 {
		h.burst = defaultEventBurst
	}
	meter := cfg.Meter
	if meter == nil {
		meter = otel.Meter("github.com/iykeevans/konduite/backend/internal/integrations")
	}
	h.counter, _ = meter.Int64Counter("slack_events_total",
		metric.WithDescription("Slack Events API requests by outcome"))
	return h
}

// EventsRoutes mounts the Events API endpoint at the root, outside the auth
// middleware: Slack sends no session. The request signature is the
// credential, and it is checked over the raw body before anything is decoded.
func (h *EventsHandler) EventsRoutes(r chi.Router) {
	r.Post("/integrations/slack/events", h.receive)
}

type eventEnvelope struct {
	Type      string `json:"type"`
	Challenge string `json:"challenge"`
	TeamID    string `json:"team_id"`
	APIAppID  string `json:"api_app_id"`
	EventID   string `json:"event_id"`
	Event     struct {
		Type string `json:"type"`
	} `json:"event"`
}

func (h *EventsHandler) receive(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), eventTimeout)
	defer cancel()

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxEventBodyBytes))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			h.finish(ctx, w, http.StatusRequestEntityTooLarge, "too_large", eventLog{})
			return
		}
		h.finish(ctx, w, http.StatusBadRequest, "unreadable", eventLog{})
		return
	}
	if err := VerifySignature(h.secret, r.Header.Get("X-Slack-Request-Timestamp"), r.Header.Get("X-Slack-Signature"), body, h.now()); err != nil {
		h.finish(ctx, w, http.StatusUnauthorized, "invalid_signature", eventLog{})
		return
	}

	var env eventEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		h.reject(ctx, w, eventLog{})
		return
	}
	switch env.Type {
	case "url_verification":
		if env.Challenge == "" {
			h.reject(ctx, w, eventLog{})
			return
		}
		count(ctx, h.counter, "challenge")
		slog.InfoContext(ctx, "slack events", "outcome", "challenge")
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, env.Challenge)
	case "event_callback":
		h.callback(ctx, w, r, env, body)
	default:
		h.reject(ctx, w, eventLog{})
	}
}

func (h *EventsHandler) callback(ctx context.Context, w http.ResponseWriter, r *http.Request, env eventEnvelope, body []byte) {
	retry, _ := strconv.Atoi(r.Header.Get("X-Slack-Retry-Num"))
	l := eventLog{team: env.TeamID, event: env.EventID, kind: env.Event.Type, retry: retry}
	if !slackTeamIDPattern.MatchString(env.TeamID) || !slackEventPattern.MatchString(env.EventID) || !eventTypePattern.MatchString(env.Event.Type) {
		h.reject(ctx, w, eventLog{retry: retry})
		return
	}
	if env.APIAppID != h.appID {
		h.finish(ctx, w, http.StatusOK, "app_mismatch", l)
		return
	}
	team, err := h.store.WorkspaceForTeam(ctx, ProviderSlack, env.TeamID)
	if errors.Is(err, ErrNotFound) {
		h.finish(ctx, w, http.StatusOK, "unknown_team", l)
		return
	}
	if err != nil {
		h.fail(ctx, w, r, err, l)
		return
	}
	if team.Revoked {
		h.finish(ctx, w, http.StatusOK, "revoked", l)
		return
	}
	if !h.limiter(env.TeamID).Allow() {
		h.finish(ctx, w, http.StatusOK, "rate_limited", l)
		return
	}
	payload, err := withoutToken(body)
	if err != nil {
		h.reject(ctx, w, l)
		return
	}
	inserted, err := h.store.RecordEvent(ctx, NewInboundEvent{
		Team: team, Provider: ProviderSlack, ExternalEventID: env.EventID, EventType: env.Event.Type, Payload: payload,
	})
	if err != nil {
		h.fail(ctx, w, r, err, l)
		return
	}
	outcome := "accepted"
	if !inserted {
		outcome = "duplicate"
	}
	h.finish(ctx, w, http.StatusOK, outcome, l)
}

func (h *EventsHandler) limiter(teamID string) *rate.Limiter {
	h.mu.Lock()
	defer h.mu.Unlock()
	lim, ok := h.limiters[teamID]
	if !ok {
		lim = rate.NewLimiter(h.rate, h.burst)
		h.limiters[teamID] = lim
	}
	return lim
}

// withoutToken drops Slack's deprecated verification token before the
// payload is stored: it is a shared credential.
func withoutToken(body []byte) ([]byte, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, err
	}
	delete(m, "token")
	return json.Marshal(m)
}

// eventLog is everything an event is allowed to log. Never add the body, the
// signature or the secret.
type eventLog struct {
	team, event, kind string
	retry             int
}

func (h *EventsHandler) finish(ctx context.Context, w http.ResponseWriter, status int, outcome string, l eventLog) {
	count(ctx, h.counter, outcome)
	level := slog.LevelInfo
	if status >= http.StatusBadRequest {
		level = slog.LevelWarn
	}
	slog.Log(ctx, level, "slack events", "outcome", outcome, "team_id", l.team, "event_id", l.event, "type", l.kind, "retry", l.retry)
	w.WriteHeader(status)
}

func (h *EventsHandler) reject(ctx context.Context, w http.ResponseWriter, l eventLog) {
	h.finish(ctx, w, http.StatusBadRequest, "invalid", l)
}

func (h *EventsHandler) fail(ctx context.Context, w http.ResponseWriter, r *http.Request, err error, l eventLog) {
	count(ctx, h.counter, "error")
	slog.ErrorContext(ctx, "slack events", "outcome", "error", "team_id", l.team, "event_id", l.event, "type", l.kind, "retry", l.retry)
	httpx.Error(w, r, err)
}

func count(ctx context.Context, c metric.Int64Counter, outcome string) {
	if c != nil {
		c.Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", outcome)))
	}
}
