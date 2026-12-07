// Package config loads process configuration from environment variables.
package config

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Config is the configuration shared by the API and worker processes.
type Config struct {
	Env             string        // APP_ENV: development | test | production
	HTTPAddr        string        // API_ADDR
	ShutdownTimeout time.Duration // API_SHUTDOWN_TIMEOUT
	DatabaseURL     string        // DATABASE_URL (required)
	SupabaseURL     string        // SUPABASE_URL (required): project URL, gives the JWKS and token issuer
	NATSURL         string        // NATS_URL

	WorkerDrainTimeout time.Duration // WORKER_DRAIN_TIMEOUT

	DeliverySweep  DeliverySweep
	ExecutionSweep ExecutionSweep

	RuntimeTokenKey SigningKey // RUNTIME_TOKEN_SIGNING_KEY: base64 Ed25519 seed (required in production)

	DashboardOrigins []string // DASHBOARD_ORIGINS: comma-separated host patterns (e.g. localhost:3000) allowed to open /api/v1/ws besides the API's own host

	PlatformAdmins []uuid.UUID // PLATFORM_ADMIN_USER_IDS: comma-separated user ids allowed on /api/v1/admin; empty denies everyone

	WebBaseURL string // WEB_BASE_URL: where the browser lands after an OAuth callback
	Slack      Slack
	WebPush    WebPush
}

// DeliverySweep tunes the worker's delivery sweeper.
type DeliverySweep struct {
	Interval    time.Duration // DELIVERY_SWEEP_INTERVAL
	AckTimeout  time.Duration // DELIVERY_ACK_TIMEOUT: how long a sent delivery may wait for its ack
	MaxAttempts int           // DELIVERY_MAX_ATTEMPTS: pushes before a delivery fails
	PendingTTL  time.Duration // DELIVERY_PENDING_TTL: how long an unsent delivery may wait before it expires
	BatchSize   int
}

// ExecutionSweep tunes the worker's runtime-lost sweeper.
type ExecutionSweep struct {
	Interval       time.Duration // EXECUTION_SWEEP_INTERVAL
	RuntimeLostTTL time.Duration // EXECUTION_RUNTIME_LOST_TTL: how long a runtime may be offline before its running runs fail
	BatchSize      int
}

// SigningKey holds a private key. It formats and marshals as "[redacted]" so
// logging a Config can't leak it.
type SigningKey struct {
	key ed25519.PrivateKey
}

// Key returns the private key, or false if none was configured.
func (k SigningKey) Key() (ed25519.PrivateKey, bool) { return k.key, k.key != nil }

// String hides the key from %v and %s.
func (SigningKey) String() string { return "[redacted]" }

// GoString hides the key from %#v.
func (k SigningKey) GoString() string { return k.String() }

// MarshalJSON hides the key from JSON log handlers.
func (k SigningKey) MarshalJSON() ([]byte, error) { return []byte(`"[redacted]"`), nil }

// Load reads configuration through getenv (os.Getenv in production) and
// reports every missing or invalid variable in a single error.
func Load(getenv func(string) string) (Config, error) {
	var problems []error
	or := func(key, def string) string {
		if v := getenv(key); v != "" {
			return v
		}
		return def
	}

	c := Config{
		Env:         or("APP_ENV", "development"),
		HTTPAddr:    or("API_ADDR", ":8080"),
		DatabaseURL: getenv("DATABASE_URL"),
		SupabaseURL: getenv("SUPABASE_URL"),
		NATSURL:     or("NATS_URL", "nats://127.0.0.1:4222"),
	}
	if c.DatabaseURL == "" {
		problems = append(problems, fmt.Errorf("DATABASE_URL: required (local Supabase: postgresql://postgres:postgres@127.0.0.1:54322/postgres)"))
	}
	if u, err := url.Parse(c.SupabaseURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		problems = append(problems, fmt.Errorf("SUPABASE_URL: required, an http(s) URL such as http://127.0.0.1:54321 (local Supabase)"))
	}
	if u, err := url.Parse(c.NATSURL); err != nil || !natsSchemes[u.Scheme] || u.Host == "" {
		problems = append(problems, fmt.Errorf("NATS_URL: must be a nats://, tls://, ws:// or wss:// URL such as nats://127.0.0.1:4222"))
	}
	switch c.Env {
	case "development", "test", "production":
	default:
		problems = append(problems, fmt.Errorf("APP_ENV: %q is not one of development, test, production", c.Env))
	}
	c.ShutdownTimeout = duration(or("API_SHUTDOWN_TIMEOUT", "15s"), "API_SHUTDOWN_TIMEOUT", &problems)
	c.WorkerDrainTimeout = duration(or("WORKER_DRAIN_TIMEOUT", "30s"), "WORKER_DRAIN_TIMEOUT", &problems)
	c.DeliverySweep = DeliverySweep{
		Interval:    duration(or("DELIVERY_SWEEP_INTERVAL", "10s"), "DELIVERY_SWEEP_INTERVAL", &problems),
		AckTimeout:  duration(or("DELIVERY_ACK_TIMEOUT", "30s"), "DELIVERY_ACK_TIMEOUT", &problems),
		MaxAttempts: positiveInt(or("DELIVERY_MAX_ATTEMPTS", "5"), "DELIVERY_MAX_ATTEMPTS", &problems),
		PendingTTL:  duration(or("DELIVERY_PENDING_TTL", "168h"), "DELIVERY_PENDING_TTL", &problems),
		BatchSize:   200,
	}
	c.ExecutionSweep = ExecutionSweep{
		Interval:       duration(or("EXECUTION_SWEEP_INTERVAL", "30s"), "EXECUTION_SWEEP_INTERVAL", &problems),
		RuntimeLostTTL: duration(or("EXECUTION_RUNTIME_LOST_TTL", "15m"), "EXECUTION_RUNTIME_LOST_TTL", &problems),
		BatchSize:      200,
	}
	c.RuntimeTokenKey = signingKey(getenv("RUNTIME_TOKEN_SIGNING_KEY"), c.Env, &problems)
	for _, o := range strings.Split(getenv("DASHBOARD_ORIGINS"), ",") {
		if o = strings.TrimSpace(o); o != "" {
			c.DashboardOrigins = append(c.DashboardOrigins, o)
		}
	}
	c.PlatformAdmins = userIDs(getenv("PLATFORM_ADMIN_USER_IDS"), "PLATFORM_ADMIN_USER_IDS", &problems)
	c.WebBaseURL = or("WEB_BASE_URL", "http://localhost:3000")
	c.Slack = slackSettings(getenv, &problems)
	c.WebPush = webPushSettings(getenv, &problems)

	if len(problems) > 0 {
		return Config{}, fmt.Errorf("invalid configuration: %w", errors.Join(problems...))
	}
	return c, nil
}

func signingKey(raw, env string, problems *[]error) SigningKey {
	const help = "RUNTIME_TOKEN_SIGNING_KEY: must be a base64 32-byte Ed25519 seed (openssl rand -base64 32)"
	if raw == "" {
		if env == "production" {
			*problems = append(*problems, errors.New(help+", required in production"))
		}
		return SigningKey{}
	}
	seed, err := base64.StdEncoding.DecodeString(raw)
	if err != nil || len(seed) != ed25519.SeedSize {
		*problems = append(*problems, errors.New(help))
		return SigningKey{}
	}
	return SigningKey{key: ed25519.NewKeyFromSeed(seed)}
}

func userIDs(raw, key string, problems *[]error) []uuid.UUID {
	var ids []uuid.UUID
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		id, err := uuid.Parse(part)
		if err != nil {
			*problems = append(*problems, fmt.Errorf("%s: %q is not a user id (UUID)", key, part))
			continue
		}
		ids = append(ids, id)
	}
	return ids
}

var natsSchemes = map[string]bool{"nats": true, "tls": true, "ws": true, "wss": true}

func positiveInt(raw, key string, problems *[]error) int {
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		*problems = append(*problems, fmt.Errorf("%s: must be a positive whole number such as 5", key))
	}
	return n
}

func duration(raw, key string, problems *[]error) time.Duration {
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		*problems = append(*problems, fmt.Errorf("%s: must be a positive duration such as 15s", key))
	}
	return d
}
