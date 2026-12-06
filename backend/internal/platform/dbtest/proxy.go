package dbtest

import (
	"context"
	"strconv"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	tctoxiproxy "github.com/testcontainers/testcontainers-go/modules/toxiproxy"
	"github.com/testcontainers/testcontainers-go/network"

	"github.com/iykeevans/konduite/backend/internal/platform/faultproxy"
	"github.com/iykeevans/konduite/backend/migrations"
)

const (
	toxiproxyImage = "ghcr.io/shopify/toxiproxy:2.12.0"
	pgAlias        = "postgres"
)

// Faulty is a private, migrated Postgres reached through a Toxiproxy.
// App is the pool the code under test uses: its connections run through the
// proxy, so Proxy can cut them and bring the link back on the same address.
// Direct bypasses the proxy for setup and assertions.
type Faulty struct {
	App    *pgxpool.Pool
	Direct *pgxpool.Pool
	Proxy  *faultproxy.Proxy
}

// NewBehindProxy starts a dedicated Postgres container (the shared one has no
// proxy in front of it) with every migration applied. tracer, when set, sees
// every query App runs, which lets a test cut the link at an exact statement.
func NewBehindProxy(t testing.TB, tracer pgx.QueryTracer) *Faulty {
	t.Helper()
	ctx := t.Context()
	nw, err := network.New(ctx)
	if err != nil {
		t.Fatalf("dbtest: network: %v", err)
	}
	t.Cleanup(func() { _ = nw.Remove(context.Background()) })

	pg, err := postgres.Run(ctx, image,
		postgres.WithDatabase("postgres"),
		postgres.WithUsername("postgres"),
		postgres.WithPassword("postgres"),
		postgres.BasicWaitStrategies(),
		network.WithNetwork([]string{pgAlias}, nw))
	if err != nil {
		t.Fatalf("dbtest: start postgres: %v", err)
	}
	t.Cleanup(func() { _ = pg.Terminate(context.Background()) })

	tp, err := tctoxiproxy.Run(ctx, toxiproxyImage,
		network.WithNetwork([]string{"toxiproxy"}, nw),
		tctoxiproxy.WithProxy("postgres", pgAlias+":5432"))
	if err != nil {
		t.Fatalf("dbtest: start toxiproxy: %v", err)
	}
	t.Cleanup(func() { _ = tp.Terminate(context.Background()) })
	host, port, err := tp.ProxiedEndpoint(8666)
	if err != nil {
		t.Fatalf("dbtest: proxied endpoint: %v", err)
	}
	api, err := tp.URI(ctx)
	if err != nil {
		t.Fatalf("dbtest: toxiproxy control: %v", err)
	}

	directURL, err := pg.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatalf("dbtest: %v", err)
	}
	direct, err := pgxpool.New(ctx, directURL)
	if err != nil {
		t.Fatalf("dbtest: connect: %v", err)
	}
	t.Cleanup(direct.Close)
	if err := migrations.Up(ctx, direct); err != nil {
		t.Fatalf("dbtest: migrate: %v", err)
	}

	cfg, err := pgxpool.ParseConfig(directURL)
	if err != nil {
		t.Fatalf("dbtest: %v", err)
	}
	p, err := strconv.ParseUint(port, 10, 16)
	if err != nil {
		t.Fatalf("dbtest: proxied port %q: %v", port, err)
	}
	cfg.ConnConfig.Host = host
	cfg.ConnConfig.Port = uint16(p)
	cfg.ConnConfig.Tracer = tracer
	app, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("dbtest: connect through proxy: %v", err)
	}
	t.Cleanup(app.Close)
	return &Faulty{App: app, Direct: direct, Proxy: faultproxy.New(api, "postgres")}
}
