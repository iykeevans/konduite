// Package faultproxy controls a Toxiproxy proxy from an integration test: cut
// the link and restore it on the same address, or swallow replies without
// closing the connection.
package faultproxy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
)

const blackholeToxic = "blackhole"

// Proxy is one named proxy on a Toxiproxy control API.
type Proxy struct {
	api  string
	name string
}

// New returns the proxy called name on the control API at api.
func New(api, name string) *Proxy { return &Proxy{api: api, name: name} }

// Disable closes open connections and refuses new ones until Enable.
func (p *Proxy) Disable(ctx context.Context) error {
	return p.post(ctx, "/proxies/"+p.name, map[string]any{"enabled": false})
}

// Enable listens on the same address again.
func (p *Proxy) Enable(ctx context.Context) error {
	return p.post(ctx, "/proxies/"+p.name, map[string]any{"enabled": true})
}

// Blackhole stops every server reply from reaching the client while requests
// still reach the server. Connections stay open until Disable. A write sent
// after Blackhole is applied by the server but its answer is lost.
func (p *Proxy) Blackhole(ctx context.Context) error {
	return p.post(ctx, "/proxies/"+p.name+"/toxics", map[string]any{
		"name": blackholeToxic, "type": "timeout", "stream": "downstream",
		"toxicity": 1.0, "attributes": map[string]any{"timeout": 0},
	})
}

// Heal removes the Blackhole toxic. Call it before Enable: toxics outlive a
// Disable and would apply to the next connections.
func (p *Proxy) Heal(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, p.api+"/proxies/"+p.name+"/toxics/"+blackholeToxic, nil)
	if err != nil {
		return err
	}
	return do(req, http.StatusNoContent)
}

func (p *Proxy) post(ctx context.Context, path string, body any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.api+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	return do(req, http.StatusOK)
}

func do(req *http.Request, want int) error {
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != want {
		return fmt.Errorf("toxiproxy %s %s: %s", req.Method, req.URL.Path, resp.Status)
	}
	return nil
}
