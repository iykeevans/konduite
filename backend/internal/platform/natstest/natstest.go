// Package natstest gives integration tests a private NATS server with
// JetStream enabled, optionally reached through a Toxiproxy so a test can cut
// the link and bring it back on the same address.
package natstest

import (
	"context"
	"testing"
	"time"

	natsgo "github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	tcnats "github.com/testcontainers/testcontainers-go/modules/nats"
	tctoxiproxy "github.com/testcontainers/testcontainers-go/modules/toxiproxy"
	"github.com/testcontainers/testcontainers-go/network"

	"github.com/iykeevans/konduite/backend/internal/platform/faultproxy"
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

// Proxy is a Toxiproxy in front of the NATS container, which it can also stop and start. Its address is fixed
// for the life of the test: Disable cuts every connection and refuses new
// ones, and Enable listens on the same address again.
type Proxy struct {
	*faultproxy.Proxy
	container *tcnats.NATSContainer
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
	return connect(t, "nats://"+host+":"+port), &Proxy{Proxy: faultproxy.New(api, proxyName), container: c}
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

// StopServer stops the NATS process, keeping its container and JetStream file
// store. StartServer starts it again with that store, behind the same proxy
// and so on the same address.
func (p *Proxy) StopServer(ctx context.Context) error {
	timeout := 10 * time.Second
	return p.container.Stop(ctx, &timeout)
}

// StartServer starts the container stopped by StopServer and returns once
// NATS accepts connections.
func (p *Proxy) StartServer(ctx context.Context) error { return p.container.Start(ctx) }
