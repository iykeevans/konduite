package auth

import (
	"context"
	"net/http"
	"net/url"

	"github.com/iykeevans/konduite/runtime/internal/config"
)

// RemoteExecution is a run on one of this runtime's agents, as the server
// reports it. Status is awaiting_approval for a run the owner has to decide.
type RemoteExecution struct {
	ID        string `json:"id"`
	MessageID string `json:"message_id"`
	AgentID   string `json:"agent_id"`
	Status    string `json:"status"`
	CreatedAt string `json:"created_at"`
}

// Approvals lists the runs waiting for approval on this runtime's agents.
func (c Client) Approvals(ctx context.Context, cfg config.Config) ([]RemoteExecution, error) {
	var out struct {
		Data []RemoteExecution `json:"data"`
	}
	err := c.asRuntime(ctx, cfg, func(ctx context.Context, srv server, h http.Header) error {
		return do(ctx, srv.http, http.MethodGet, srv.url+"/v1/runtime/approvals", h, nil, &out)
	})
	return out.Data, err
}

// Decide approves or denies a run on this runtime. The server acts as the
// runtime's registering user, so the approval still needs that user to be a
// workspace owner or admin at the time of the call.
func (c Client) Decide(ctx context.Context, cfg config.Config, executionID string, approve bool) (RemoteExecution, error) {
	verb := "deny"
	if approve {
		verb = "approve"
	}
	var out struct {
		Data RemoteExecution `json:"data"`
	}
	err := c.asRuntime(ctx, cfg, func(ctx context.Context, srv server, h http.Header) error {
		u := srv.url + "/v1/runtime/executions/" + url.PathEscape(executionID) + "/" + verb
		return do(ctx, srv.http, http.MethodPost, u, h, nil, &out)
	})
	return out.Data, err
}
