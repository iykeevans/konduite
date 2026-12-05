// Package natstest gives integration tests a private NATS server with
// JetStream enabled, optionally reached through a Toxiproxy so a test can cut
// the link and bring it back on the same address.
package natstest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	natsgo "github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	tcnats "github.com/testcontainers/testcontainers-go/modules/nats"
	tctoxiproxy "github.com/testcontainers/testcontainers-go/modules/toxiproxy"
	"github.com/testcontainers/testcontainers-go/network"

	"github.com/iykeevans/konduite/backend/internal/platform/nats"
)

const (
	image          = "nats:2.11-alpine" // matches docker-compose.yml
	toxiproxyImage = "ghcr.io/shopify/toxiproxy:2.12.0"
	proxyName      = "nats"
	natsAlias      = "nats"
)

// Server is a running NATS container. Client is the code under test;
// JetStream is a raw handle for assertions and setup the client doesn't expose.
type Server struct {
	URL       string
	Client    *nats.Client
	JetStream jetstream.JetStream
}

// Proxy is a Toxiproxy in front of the NATS container. Its address is fixed
// for the life of the test: Disable cuts every connection and refuses new
// ones, and Enable listens on the same address again.
type Proxy struct {
	api  string
	name string
}

// New starts a fresh server for t, so stream names never collide between
// tests. No streams exist until the test calls Client.EnsureStreams.
func New(t testing.TB) *Server {
	t.Helper()
	c, err := tcnats.Run(t.Context(), image)
	if err != nil {
		t.Fatalf("natstest: start nats: %v", err)
	}
	t.Cleanup(func() { _ = c.Terminate(context.Background()) })
	url, err := c.ConnectionString(t.Context())
	if err != nil {
		t.Fatalf("natstest: %v", err)
	}
	return connect(t, url)
}

// NewBehindProxy is New with the server reached through a Toxiproxy, which
// the returned Proxy controls. Clients connect to the proxy's address only.
func NewBehindProxy(t testing.TB) (*Server, *Proxy) {
	t.Helper()
	ctx := t.Context()
	nw, err := network.New(ctx)
	if err != nil {
		t.Fatalf("natstest: network: %v", err)
	}
	t.Cleanup(func() { _ = nw.Remove(context.Background()) })

	c, err := tcnats.Run(ctx, image, network.WithNetwork([]string{natsAlias}, nw))
	if err != nil {
		t.Fatalf("natstest: start nats: %v", err)
	}
	t.Cleanup(func() { _ = c.Terminate(context.Background()) })

	tp, err := tctoxiproxy.Run(ctx, toxiproxyImage,
		network.WithNetwork([]string{"toxiproxy"}, nw),
		tctoxiproxy.WithProxy(proxyName, natsAlias+":4222"))
	if err != nil {
		t.Fatalf("natstest: start toxiproxy: %v", err)
	}
	t.Cleanup(func() { _ = tp.Terminate(context.Background()) })

	host, port, err := tp.ProxiedEndpoint(8666)
	if err != nil {
		t.Fatalf("natstest: proxied endpoint: %v", err)
	}
	api, err := tp.URI(ctx)
	if err != nil {
		t.Fatalf("natstest: toxiproxy control: %v", err)
	}
	return connect(t, "nats://"+host+":"+port), &Proxy{api: api, name: proxyName}
}

func connect(t testing.TB, url string) *Server {
	t.Helper()
	client, err := nats.Connect(url, t.Name())
	if err != nil {
		t.Fatalf("natstest: %v", err)
	}
	t.Cleanup(client.Close)

	nc, err := natsgo.Connect(url)
	if err != nil {
		t.Fatalf("natstest: raw connect: %v", err)
	}
	t.Cleanup(nc.Close)
	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatalf("natstest: %v", err)
	}
	return &Server{URL: url, Client: client, JetStream: js}
}

// Disable takes the link down: open connections are closed and new ones are
// refused until Enable.
func (p *Proxy) Disable(ctx context.Context) error { return p.set(ctx, false) }

// Enable brings the link back on the same address.
func (p *Proxy) Enable(ctx context.Context) error { return p.set(ctx, true) }

func (p *Proxy) set(ctx context.Context, enabled bool) error {
	body, err := json.Marshal(map[string]bool{"enabled": enabled})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.api+"/proxies/"+p.name, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("toxiproxy set enabled=%t: %s", enabled, resp.Status)
	}
	return nil
}
