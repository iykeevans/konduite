package cli

import (
	"context"
	"net/http"

	mcpserver "github.com/iykeevans/konduite/packages/mcp-server"
	"github.com/iykeevans/konduite/runtime/internal/adapters"
)

// summaryPoster returns the dispatcher's Post function: it writes a run's
// summary into the conversation as the agent that ran it, as a reply to the
// message that started the run.
func summaryPoster(baseURL string, token mcpserver.TokenSource, httpClient *http.Client) func(context.Context, adapters.AgentInput, string, string) error {
	return func(ctx context.Context, in adapters.AgentInput, content, key string) error {
		c := &mcpserver.Client{BaseURL: baseURL, AgentID: in.AgentID, Token: token, HTTP: httpClient}
		return c.PostMessage(ctx, in.ConversationID, content, in.MessageID, key)
	}
}
