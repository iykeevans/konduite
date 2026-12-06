package integrations_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/iykeevans/konduite/backend/internal/integrations"
)

const (
	signingSecret = "signing-secret-do-not-log"
	appID         = "A0APP"
	teamID        = "T0TEAM"
)

var now = time.Unix(1_700_000_000, 0)

type fakeInbound struct {
	mu      sync.Mutex
	team    integrations.Team
	known   bool
	seen    map[string]bool
	events  []integrations.NewInboundEvent
	resolve int
	err     error
}

func newFakeInbound() *fakeInbound {
	return &fakeInbound{
		team:  integrations.Team{IntegrationID: uuid.New(), WorkspaceID: uuid.New()},
		known: true,
		seen:  map[string]bool{},
	}
}

func (f *fakeInbound) WorkspaceForTeam(_ context.Context, provider, team string) (integrations.Team, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resolve++
	if !f.known || provider != integrations.ProviderSlack || team != teamID {
		return integrations.Team{}, integrations.ErrNotFound
	}
	return f.team, nil
}

func (f *fakeInbound) RecordEvent(_ context.Context, e integrations.NewInboundEvent) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return false, f.err
	}
	if f.seen[e.ExternalEventID] {
		return false, nil
	}
	f.seen[e.ExternalEventID] = true
	f.events = append(f.events, e)
	return true, nil
}

func eventsHandler(f *fakeInbound, mutate func(*integrations.EventsConfig)) http.Handler {
	cfg := integrations.EventsConfig{
		Store: f, SigningSecret: []byte(signingSecret), AppID: appID, Now: func() time.Time { return now },
	}
	if mutate != nil {
		mutate(&cfg)
	}
	r := chi.NewRouter()
	integrations.NewEventsHandler(cfg).EventsRoutes(r)
	return r
}

func signed(body string, ts time.Time) (string, string) {
	t := strconv.FormatInt(ts.Unix(), 10)
	m := hmac.New(sha256.New, []byte(signingSecret))
	m.Write([]byte("v0:" + t + ":" + body))
	return t, "v0=" + hex.EncodeToString(m.Sum(nil))
}

func post(t *testing.T, h http.Handler, body string, sign bool) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/integrations/slack/events", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if sign {
		ts, sig := signed(body, now)
		req.Header.Set("X-Slack-Request-Timestamp", ts)
		req.Header.Set("X-Slack-Signature", sig)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func callback(eventID string) string {
	return `{"token":"legacy-verification-token","team_id":"` + teamID + `","api_app_id":"` + appID +
		`","type":"event_callback","event_id":"` + eventID + `","event_time":1700000000,` +
		`"event":{"type":"message","channel":"C123","user":"U123","text":"SECRET-MESSAGE-TEXT"}}`
}

func TestEventsRejectsUnsignedRequests(t *testing.T) {
	f := newFakeInbound()
	h := eventsHandler(f, nil)
	for name, body := range map[string]string{
		"challenge": `{"type":"url_verification","challenge":"abc"}`,
		"event":     callback("Ev1"),
		"garbage":   `not json`,
	} {
		t.Run(name, func(t *testing.T) {
			rec := post(t, h, body, false)
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("status = %d, want 401", rec.Code)
			}
			if rec.Body.Len() != 0 {
				t.Errorf("body = %q, want empty", rec.Body)
			}
		})
	}
	if f.resolve != 0 || len(f.events) != 0 {
		t.Error("unsigned request reached the store")
	}
}

func TestEventsRejectsWrongSignatureAndStaleTimestamp(t *testing.T) {
	f := newFakeInbound()
	h := eventsHandler(f, nil)
	body := callback("Ev1")
	ts, sig := signed(body, now.Add(-6*time.Minute))
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/integrations/slack/events", strings.NewReader(body))
	req.Header.Set("X-Slack-Request-Timestamp", ts)
	req.Header.Set("X-Slack-Signature", sig)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("replayed status = %d, want 401", rec.Code)
	}

	ts, sig = signed(body, now)
	req = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/integrations/slack/events", strings.NewReader(body+" "))
	req.Header.Set("X-Slack-Request-Timestamp", ts)
	req.Header.Set("X-Slack-Signature", sig)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("tampered status = %d, want 401", rec.Code)
	}
}

func TestEventsEchoesTheChallengeWhenSigned(t *testing.T) {
	rec := post(t, eventsHandler(newFakeInbound(), nil), `{"type":"url_verification","challenge":"3eZbrw1aBm2rZgRNFdxV2595E9CY3gmdALWMmHkvFXO7tYXAYM8P"}`, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if got := rec.Body.String(); got != "3eZbrw1aBm2rZgRNFdxV2595E9CY3gmdALWMmHkvFXO7tYXAYM8P" {
		t.Errorf("body = %q", got)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Errorf("content type = %q", ct)
	}
}

func TestEventsRejectsOversizeBody(t *testing.T) {
	big := `{"type":"event_callback","pad":"` + strings.Repeat("a", 1<<20) + `"}`
	if rec := post(t, eventsHandler(newFakeInbound(), nil), big, true); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("status = %d, want 413", rec.Code)
	}
}

func TestEventsRejectsMalformedSignedBodies(t *testing.T) {
	for name, body := range map[string]string{
		"not json":         `not json`,
		"unknown type":     `{"type":"mystery"}`,
		"no event":         `{"type":"event_callback","team_id":"` + teamID + `","api_app_id":"` + appID + `","event_id":"Ev1"}`,
		"bad event id":     strings.Replace(callback("Ev1"), `"Ev1"`, `"Ev 1; DROP"`, 1),
		"bad team id":      strings.Replace(callback("Ev1"), teamID, "t-lower", 1),
		"bad event type":   strings.Replace(callback("Ev1"), `"type":"message"`, `"type":"MESSAGE!"`, 1),
		"missing event id": strings.Replace(callback("Ev1"), `"event_id":"Ev1",`, ``, 1),
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeInbound()
			if rec := post(t, eventsHandler(f, nil), body, true); rec.Code != http.StatusBadRequest {
				t.Errorf("status = %d, want 400", rec.Code)
			}
			if len(f.events) != 0 {
				t.Error("stored a malformed event")
			}
		})
	}
}

func TestEventsStoresACallbackOnce(t *testing.T) {
	f := newFakeInbound()
	h := eventsHandler(f, nil)
	for i := range 2 {
		if rec := post(t, h, callback("Ev1"), true); rec.Code != http.StatusOK {
			t.Fatalf("delivery %d status = %d", i, rec.Code)
		}
	}
	if len(f.events) != 1 {
		t.Fatalf("stored %d events, want 1", len(f.events))
	}
	e := f.events[0]
	if e.Provider != integrations.ProviderSlack || e.ExternalEventID != "Ev1" || e.EventType != "message" ||
		e.IntegrationID != f.team.IntegrationID || e.WorkspaceID != f.team.WorkspaceID {
		t.Errorf("event = %+v", e)
	}
	if bytes.Contains(e.Payload, []byte("legacy-verification-token")) || bytes.Contains(e.Payload, []byte(`"token"`)) {
		t.Errorf("payload keeps the verification token: %s", e.Payload)
	}
	var payload map[string]any
	if err := json.Unmarshal(e.Payload, &payload); err != nil || payload["team_id"] != teamID {
		t.Errorf("payload = %s (%v)", e.Payload, err)
	}
}

func TestEventsDropsUnknownTeamAndWrongApp(t *testing.T) {
	tests := []struct {
		name string
		body string
		mod  func(*fakeInbound)
	}{
		{"unknown team", callback("Ev1"), func(f *fakeInbound) { f.known = false }},
		{"other app", strings.Replace(callback("Ev1"), appID, "A0OTHER", 1), nil},
		{"no app id", strings.Replace(callback("Ev1"), `"api_app_id":"`+appID+`",`, ``, 1), nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeInbound()
			if tt.mod != nil {
				tt.mod(f)
			}
			if rec := post(t, eventsHandler(f, nil), tt.body, true); rec.Code != http.StatusOK {
				t.Errorf("status = %d, want 200", rec.Code)
			}
			if len(f.events) != 0 {
				t.Error("stored a dropped event")
			}
		})
	}
}

func TestEventsAsksSlackToRetryOnStoreFailure(t *testing.T) {
	f := newFakeInbound()
	f.err = errors.New("connection refused to db at secret-host")
	rec := post(t, eventsHandler(f, nil), callback("Ev1"), true)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "secret-host") {
		t.Errorf("body leaks the error: %s", rec.Body)
	}
}

func TestEventsRateLimitsPerTeamAndDropsWith200(t *testing.T) {
	f := newFakeInbound()
	reader := metric.NewManualReader()
	h := eventsHandler(f, func(c *integrations.EventsConfig) {
		c.Rate, c.Burst = 0.0001, 2
		c.Meter = metric.NewMeterProvider(metric.WithReader(reader)).Meter("test")
	})
	for i := range 5 {
		if rec := post(t, h, callback("Ev"+strconv.Itoa(i)), true); rec.Code != http.StatusOK {
			t.Fatalf("delivery %d status = %d, want 200", i, rec.Code)
		}
	}
	if len(f.events) != 2 {
		t.Errorf("stored %d events, want 2 within the burst", len(f.events))
	}
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &rm); err != nil {
		t.Fatal(err)
	}
	counts := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "slack_events_total" {
				continue
			}
			for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
				v, _ := dp.Attributes.Value("outcome")
				counts[v.AsString()] = dp.Value
			}
		}
	}
	if counts["accepted"] != 2 || counts["rate_limited"] != 3 {
		t.Errorf("counts = %v, want accepted 2, rate_limited 3", counts)
	}
}

func TestEventsNeverLogBodySignatureOrSecret(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	f := newFakeInbound()
	h := eventsHandler(f, nil)
	body := callback("Ev1")
	_, sig := signed(body, now)
	post(t, h, body, true)
	post(t, h, body, true)
	post(t, h, body, false)
	post(t, h, `{"type":"url_verification","challenge":"CHALLENGE-VALUE"}`, true)
	post(t, h, strings.Replace(callback("Ev2"), appID, "A0OTHER", 1), true)
	f.err = errors.New("db down")
	post(t, h, callback("Ev3"), true)

	logged := buf.String()
	if logged == "" {
		t.Fatal("nothing was logged; the test would pass vacuously")
	}
	for _, secret := range []string{signingSecret, sig, "SECRET-MESSAGE-TEXT", "legacy-verification-token", "CHALLENGE-VALUE", "C123", "U123"} {
		if strings.Contains(logged, secret) {
			t.Errorf("log contains %q:\n%s", secret, logged)
		}
	}
	for _, want := range []string{"team_id=" + teamID, "event_id=Ev1", "outcome="} {
		if !strings.Contains(logged, want) {
			t.Errorf("log lacks %q:\n%s", want, logged)
		}
	}
}

func TestEventsDropsEventsOfARevokedIntegrationWith200(t *testing.T) {
	f := newFakeInbound()
	f.team.Revoked = true
	h := eventsHandler(f, nil)
	for _, id := range []string{"Ev1", "Ev2"} {
		if rec := post(t, h, callback(id), true); rec.Code != http.StatusOK {
			t.Errorf("status = %d, want 200 so Slack does not retry", rec.Code)
		}
	}
	if len(f.events) != 0 {
		t.Error("stored an event for a revoked integration")
	}
}
