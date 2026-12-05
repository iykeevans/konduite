package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/spf13/cobra"

	"github.com/iykeevans/konduite/packages/contracts"
	"github.com/iykeevans/konduite/runtime/internal/auth"
	"github.com/iykeevans/konduite/runtime/internal/config"
	"github.com/iykeevans/konduite/runtime/internal/connection"
	"github.com/iykeevans/konduite/runtime/internal/inbox"
	"github.com/iykeevans/konduite/runtime/internal/supervisor"
	"github.com/iykeevans/konduite/runtime/internal/version"
)

func newStartCmd(configPath func() (string, error), client func(*cobra.Command) auth.Client, getenv func(string) string, ver version.Info) *cobra.Command {
	return &cobra.Command{
		Use:   "start",
		Short: "Connect this machine's runtime to the server and keep it connected",
		Long: "Connects to the server with a fresh access token, records and acknowledges the\n" +
			"events it pushes, and reconnects with backoff when the connection drops. Runs until\n" +
			"interrupted. It stops with an error when another agenthub took over this runtime or\n" +
			"the credential is no longer valid (run agenthub login).",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			path, err := configPath()
			if err != nil {
				return err
			}
			cfg, err := config.Load(path)
			if err != nil {
				return err
			}
			inboxPath, err := config.InboxPath(getenv)
			if err != nil {
				return err
			}
			in, err := inbox.Open(inboxPath)
			if err != nil {
				return err
			}
			defer func() { _ = in.Close() }()

			var level slog.Level
			if err := level.UnmarshalText([]byte(cfg.LogLevel)); err != nil {
				level = slog.LevelInfo
			}
			log := slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), &slog.HandlerOptions{Level: level}))
			c := client(cmd)

			var sup *supervisor.Supervisor
			handler := in.Handler(map[string]bool{"message.deliver": true},
				func(ctx context.Context, f contracts.Frame) error { return sup.Send(ctx, f) },
				func(_ context.Context, f contracts.Frame) error {
					log.Info("received event", "type", f.Type, "frame_id", f.ID)
					return nil
				})
			hello := contracts.RuntimeHello{RuntimeVersion: ver.Version, Agents: []contracts.AnnouncedAgent{}}
			sup = supervisor.New(supervisor.Options{
				Token: func(ctx context.Context) (string, error) {
					tok, err := c.AccessToken(ctx, cfg)
					if errors.Is(err, auth.ErrNotLoggedIn) || errors.Is(err, auth.ErrCredentialRejected) {
						return "", fmt.Errorf("%w: %w", supervisor.ErrLoginRequired, err)
					}
					return tok, err
				},
				Dial: func(ctx context.Context, token string) (supervisor.Session, error) {
					conn, err := connection.Dial(ctx, connection.Options{
						ServerURL: cfg.ServerURL,
						Token:     token,
						Hello:     hello,
						Handler:   handler,
					})
					if err != nil {
						return nil, err
					}
					return conn, nil
				},
				Backoff: supervisor.DefaultBackoff(),
				Logger:  log,
			})
			log.Info("starting runtime", "server", cfg.ServerURL)
			return sup.Run(cmd.Context())
		},
	}
}
