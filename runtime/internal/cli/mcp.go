package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	mcpserver "github.com/iykeevans/konduite/packages/mcp-server"
	"github.com/iykeevans/konduite/runtime/internal/auth"
	"github.com/iykeevans/konduite/runtime/internal/config"
	"github.com/iykeevans/konduite/runtime/internal/version"
)

// tokenLifetime is how long a fetched access token is reused. The server's
// tokens last 15 minutes, so this stays well inside.
const tokenLifetime = 10 * time.Minute

func newMCPCmd(configPath func() (string, error), client func(*cobra.Command) auth.Client, ver version.Info) *cobra.Command {
	var agentFlag string
	cmd := &cobra.Command{
		Use:   "mcp",
		Short: "Serve Konduite's agent tools over MCP on stdio",
		Long: "Serves MCP over stdin and stdout so an agent can post messages, manage tasks, raise\n" +
			"blockers and propose decisions in Konduite. Point the agent's MCP configuration at\n" +
			"`agenthub mcp --agent <agent>`. It acts as that agent, using this runtime's credential\n" +
			"from the OS keychain; the server decides what the agent may do. stdout carries only\n" +
			"the protocol, so logs go to stderr.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if agentFlag == "" {
				return errors.New("--agent is required: an agent id, or provider/name (see agenthub agents list)")
			}
			path, err := configPath()
			if err != nil {
				return err
			}
			cfg, err := config.Load(path)
			if err != nil {
				return err
			}
			c := client(cmd)
			if ok, err := c.LoggedIn(cfg); err != nil {
				return err
			} else if !ok {
				return auth.ErrNotLoggedIn
			}
			agentID, err := resolveAgent(cmd.Context(), c, cfg, agentFlag)
			if err != nil {
				return err
			}
			tokens := &tokenCache{fetch: func(ctx context.Context) (string, error) { return c.AccessToken(ctx, cfg) }}
			var level slog.Level
			if err := level.UnmarshalText([]byte(cfg.LogLevel)); err != nil {
				level = slog.LevelInfo
			}
			log := slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), &slog.HandlerOptions{Level: level}))
			defer setupMetrics(cmd.Context(), log, cfg, ver)()
			return mcpserver.Serve(cmd.Context(), &mcpserver.Client{
				BaseURL: cfg.ServerURL, AgentID: agentID, Token: tokens.get, HTTP: c.HTTP,
			}, ver.Version, cmd.InOrStdin(), cmd.OutOrStdout(), mcpserver.WithLogger(log))
		},
	}
	cmd.Flags().StringVar(&agentFlag, "agent", "", "agent to act as: an agent id, or provider/name (required)")
	return cmd
}

// resolveAgent turns ref, an agent id or provider/name, into an agent id of
// this runtime.
func resolveAgent(ctx context.Context, c auth.Client, cfg config.Config, ref string) (string, error) {
	if _, err := uuid.Parse(ref); err == nil {
		return ref, nil
	}
	provider, name, ok := strings.Cut(ref, "/")
	if !ok || provider == "" || name == "" {
		return "", fmt.Errorf("--agent %q is neither an agent id nor provider/name", ref)
	}
	agents, err := c.Agents(ctx, cfg)
	if err != nil {
		return "", fmt.Errorf("look up agent: %w", err)
	}
	for _, a := range agents {
		if a.Provider == provider && a.Name == name {
			return a.ID, nil
		}
	}
	return "", fmt.Errorf("no agent %s on this runtime (agenthub agents list)", ref)
}

// tokenCache reuses an access token for tokenLifetime so a burst of tool calls
// costs one exchange.
type tokenCache struct {
	fetch func(context.Context) (string, error)

	mu      sync.Mutex
	token   string
	fetched time.Time
}

func (t *tokenCache) get(ctx context.Context) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.token != "" && time.Since(t.fetched) < tokenLifetime {
		return t.token, nil
	}
	tok, err := t.fetch(ctx)
	if err != nil {
		return "", err
	}
	t.token, t.fetched = tok, time.Now()
	return tok, nil
}
