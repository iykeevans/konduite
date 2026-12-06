//go:build integration && load

package e2e_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"sort"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/messages"
)

// TestRuntimeLoad drives LOAD_RUNTIMES runtimes connected at once over the
// real gateway and posts LOAD_MESSAGES messages into one conversation with
// LOAD_CONCURRENCY posters. Each message fans out to every runtime's agent.
// It reports delivery latency (message creation to runtime acknowledgement)
// and fails when a documented threshold is broken. Opt in with make load-test;
// the build tag keeps it out of make test-integration and CI.
func TestRuntimeLoad(t *testing.T) {
	runtimeCount := loadInt(t, "LOAD_RUNTIMES", 25)
	messageCount := loadInt(t, "LOAD_MESSAGES", 200)
	concurrency := loadInt(t, "LOAD_CONCURRENCY", 8)
	rate := loadInt(t, "LOAD_RATE", 20)

	start := time.Now()
	s := newStack(t)
	ctx := t.Context()

	rts := make([]*registered, runtimeCount)
	for i := range rts {
		rts[i] = s.registerConnected(fmt.Sprintf("load-%03d", i))
		rts[i].client.discardArrivals(ctx)
	}

	var conv struct {
		ID uuid.UUID `json:"id"`
	}
	client := &http.Client{Timeout: 30 * time.Second}
	code, raw, err := postJSON(ctx, client, s.srv.URL+"/api/v1/conversations", "alice",
		map[string]any{"workspace_id": s.workspace, "title": "load"}, nil)
	if err != nil || code != http.StatusCreated {
		t.Fatalf("create conversation = %d %v", code, err)
	}
	if err := json.Unmarshal(raw, &conv); err != nil {
		t.Fatal(err)
	}
	for _, rt := range rts {
		code, _, err := postJSON(ctx, client, s.srv.URL+"/api/v1/conversations/"+conv.ID.String()+"/participants", "alice",
			map[string]any{"type": "agent", "id": rt.agent}, nil)
		if err != nil || code != http.StatusCreated {
			t.Fatalf("add agent %s = %d %v", rt.agent, code, err)
		}
	}

	expected := runtimeCount * messageCount
	acked := make(chan struct{})
	go func() {
		n := 0
		for {
			select {
			case <-s.acks:
				n++
				if n == expected {
					close(acked)
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}()

	postFailures := postAll(t, s, conv.ID, messageCount, concurrency, rate)

	waitCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	select {
	case <-acked:
	case <-waitCtx.Done():
		t.Fatalf("timed out with fewer than %d message.acknowledged events", expected)
	}

	res := loadResult{Expected: expected, PostFailures: postFailures}
	res.Acked = s.countRows(`SELECT count(*) FROM message_deliveries d JOIN messages m ON m.id = d.message_id
		WHERE m.conversation_id = $1 AND d.runtime_id IS NOT NULL AND d.status = 'acknowledged'`, conv.ID)

	latencies := s.deliveryLatencies(conv.ID)
	sort.Float64s(latencies)
	res.P50 = percentile(latencies, 0.50)
	res.P95 = percentile(latencies, 0.95)
	res.P99 = percentile(latencies, 0.99)
	if n := len(latencies); n > 0 {
		res.Max = latencies[n-1]
	}
	res.DuplicateRuns = duplicateRuns(rts, conv.ID, s)

	t.Logf("load: %d runtimes, %d messages at %d/s, %d deliveries acknowledged in %s",
		runtimeCount, messageCount, rate, res.Acked, time.Since(start).Round(time.Millisecond))
	t.Logf("load: delivery latency P50=%.3fs P95=%.3fs P99=%.3fs max=%.3fs", res.P50, res.P95, res.P99, res.Max)

	for _, v := range thresholdViolations(res, loadP95Budget.Seconds()) {
		t.Errorf("threshold: %s (P95=%.3fs budget=%.1fs, acked=%d/%d, post failures=%d, duplicate runs=%d)",
			v, res.P95, loadP95Budget.Seconds(), res.Acked, res.Expected, res.PostFailures, res.DuplicateRuns)
	}
}

// discardArrivals drains the frames a runtime receives so its read loop never
// blocks on a full arrival buffer. Load runs read latency from the database.
func (c *runtimeClient) discardArrivals(ctx context.Context) {
	c.mu.Lock()
	ch := c.arrived
	c.mu.Unlock()
	go func() {
		for {
			select {
			case <-ch:
			case <-ctx.Done():
				return
			}
		}
	}()
}

// loadP95Budget is the delivery P95 target from ADR-007.
const loadP95Budget = 2 * time.Second

func loadInt(t *testing.T, name string, def int) int {
	t.Helper()
	raw := os.Getenv(name)
	if raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 {
		t.Fatalf("%s must be a positive integer, got %q", name, raw)
	}
	return n
}

// postAll sends count messages, paced at rate per second, with at most
// workers in flight. It returns how many did not get a 201. Each message has
// its own idempotency key.
func postAll(t *testing.T, s *stack, conv uuid.UUID, count, workers, rate int) int {
	t.Helper()
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		failures int
		sem      = make(chan struct{}, workers)
		client   = &http.Client{Timeout: 30 * time.Second}
	)
	ticker := time.NewTicker(time.Second / time.Duration(rate))
	defer ticker.Stop()
	for i := range count {
		<-ticker.C
		sem <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			if code, err := postLoadMessage(t.Context(), client, s, conv, i); err != nil || code != http.StatusCreated {
				mu.Lock()
				failures++
				mu.Unlock()
				t.Logf("POST load message %d: status %d err %v", i, code, err)
			}
		}()
	}
	wg.Wait()
	return failures
}

func postLoadMessage(ctx context.Context, client *http.Client, s *stack, conv uuid.UUID, i int) (int, error) {
	code, _, err := postJSON(ctx, client, s.srv.URL+"/api/v1/conversations/"+conv.String()+"/messages", "alice",
		map[string]any{"content": fmt.Sprintf("load %d", i), "message_type": "text"},
		map[string]string{messages.IdempotencyKeyHeader: fmt.Sprintf("load-%d", i)})
	return code, err
}

// postJSON posts body as who and returns the status and the response body.
// It reports errors instead of failing the test, so posters can run in goroutines.
func postJSON(ctx context.Context, client *http.Client, url, who string, body any, headers map[string]string) (int, []byte, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return 0, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+who)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp.StatusCode, nil, err
	}
	var env struct {
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(out, &env) == nil {
		return resp.StatusCode, env.Data, nil
	}
	return resp.StatusCode, nil, nil
}

// deliveryLatencies returns creation-to-ack seconds for every acknowledged
// runtime delivery in the conversation.
func (s *stack) deliveryLatencies(conv uuid.UUID) []float64 {
	s.t.Helper()
	rows, err := s.pool.Query(s.t.Context(), `
		SELECT EXTRACT(EPOCH FROM (d.acknowledged_at - m.created_at))
		FROM message_deliveries d JOIN messages m ON m.id = d.message_id
		WHERE m.conversation_id = $1 AND d.runtime_id IS NOT NULL AND d.acknowledged_at IS NOT NULL`, conv)
	if err != nil {
		s.t.Fatal(err)
	}
	defer rows.Close()
	var out []float64
	for rows.Next() {
		var v float64
		if err := rows.Scan(&v); err != nil {
			s.t.Fatal(err)
		}
		out = append(out, math.Max(v, 0))
	}
	if err := rows.Err(); err != nil {
		s.t.Fatal(err)
	}
	return out
}

// duplicateRuns counts adapter invocations beyond the first for each
// (runtime, message) pair, plus any message a runtime never ran.
func duplicateRuns(rts []*registered, conv uuid.UUID, s *stack) int {
	s.t.Helper()
	rows, err := s.pool.Query(s.t.Context(), `SELECT id FROM messages WHERE conversation_id = $1`, conv)
	if err != nil {
		s.t.Fatal(err)
	}
	var msgIDs []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			s.t.Fatal(err)
		}
		msgIDs = append(msgIDs, id)
	}
	rows.Close()

	bad := 0
	for _, rt := range rts {
		for _, m := range msgIDs {
			if n := rt.client.invocations(m); n != 1 {
				bad++
			}
		}
	}
	return bad
}
