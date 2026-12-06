package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/spf13/cobra"

	"github.com/iykeevans/konduite/packages/contracts"
	"github.com/iykeevans/konduite/runtime/internal/adapters"
	"github.com/iykeevans/konduite/runtime/internal/adapters/claudecode"
	"github.com/iykeevans/konduite/runtime/internal/adapters/codex"
	"github.com/iykeevans/konduite/runtime/internal/adapters/echo"
	"github.com/iykeevans/konduite/runtime/internal/agentmap"
	"github.com/iykeevans/konduite/runtime/internal/auth"
	"github.com/iykeevans/konduite/runtime/internal/config"
	"github.com/iykeevans/konduite/runtime/internal/connection"
	"github.com/iykeevans/konduite/runtime/internal/discovery"
	"github.com/iykeevans/konduite/runtime/internal/execution"
	"github.com/iykeevans/konduite/runtime/internal/inbox"
	"github.com/iykeevans/konduite/runtime/internal/sessionreport"
	"github.com/iykeevans/konduite/runtime/internal/supervisor"
	"github.com/iykeevans/konduite/runtime/internal/version"
)

// holdSweepInterval is how often held runs older than hold_ttl are dropped.
const holdSweepInterval = time.Hour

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
			defer setupMetrics(cmd.Context(), log, cfg, ver)()
			c := client(cmd)

			echoAdapter := echo.New()
			custom, err := customAdapters(cfg.Adapters)
			if err != nil {
				return err
			}
			adapterMap := map[execution.Key]adapters.AgentAdapter{{Provider: echo.Provider}: echoAdapter}
			detectors := []discovery.Detector{echoAdapter}
			claudeAdapter := newClaudeCodeAdapter(log)
			adapterMap[execution.Key{Provider: claudecode.Provider}] = claudeAdapter
			detectors = append(detectors, claudeAdapter)
			codexAdapter := codex.NewExec(codex.WithLogger(log))
			adapterMap[execution.Key{Provider: codex.Provider}] = codexAdapter
			detectors = append(detectors, codexAdapter)
			for _, a := range custom {
				if a.Provider() == codex.Provider || a.Provider() == claudecode.Provider {
					return fmt.Errorf("%w: %q", ErrDuplicateProvider, a.Provider())
				}
				adapterMap[execution.Key{Provider: a.Provider()}] = a
				detectors = append(detectors, a)
			}
			for _, a := range []discovery.Detector{claudecode.NewSystem(), codex.NewExec()} {
				if _, ok := adapterMap[execution.Key{Provider: a.Provider()}]; !ok {
					detectors = append(detectors, discovery.DetectOnly(a))
				}
			}
			runCtx, stopRuns := context.WithCancel(cmd.Context())
			var sup *supervisor.Supervisor
			tokens := &tokenCache{fetch: func(ctx context.Context) (string, error) { return c.AccessToken(ctx, cfg) }}
			// sup is nil until it is built below. A status report made before
			// that, or while disconnected, stays stored and goes out on connect.
			sendViaSupervisor := func(ctx context.Context, f contracts.Frame) error {
				if sup == nil {
					return errors.New("not connected")
				}
				return sup.Send(ctx, f)
			}
			disp := execution.New(execution.Options{
				Resolver: agentmap.New(func(ctx context.Context) ([]agentmap.Agent, error) {
					remote, err := c.Agents(ctx, cfg)
					if err != nil {
						return nil, err
					}
					out := make([]agentmap.Agent, len(remote))
					for i, a := range remote {
						out[i] = agentmap.Agent{ID: a.ID, Provider: a.Provider, Name: a.Name}
					}
					return out, nil
				}),
				Adapters:      adapterMap,
				Mode:          execution.Mode(cfg.ApprovalMode),
				Run:           runCtx,
				Logger:        log,
				Holds:         in,
				Reports:       in,
				Runs:          in,
				HoldTTL:       cfg.HoldTTLDuration(),
				Report:        sendViaSupervisor,
				Post:          summaryPoster(cfg.ServerURL, tokens.get, c.HTTP),
				Sessions:      in,
				SessionReport: sendViaSupervisor,
			})
			defer func() { stopRuns(); disp.Wait() }()
			if err := disp.Restore(); err != nil {
				return err
			}

			sendFrame := func(ctx context.Context, f contracts.Frame) error { return sup.Send(ctx, f) }
			handler := in.AckAfter(map[string]bool{"execution.cancel": true}, sendFrame, disp.CancelFrame,
				in.Handler(map[string]bool{"message.deliver": true, "execution.decision": true}, sendFrame, disp.Dispatch))
			mode := contracts.RuntimeHelloApprovalModeRequired
			if execution.Mode(cfg.ApprovalMode) == execution.ModeAuto {
				mode = contracts.RuntimeHelloApprovalModeAuto
			}
			hello := contracts.RuntimeHello{
				RuntimeVersion: ver.Version,
				ApprovalMode:   &mode,
				Agents: discovery.Run(cmd.Context(), log, discovery.DefaultTimeout,
					detectors),
			}
			listers := sessionreport.Listers(detectors)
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
						InFlight:  disp.InFlight,
						Running:   disp.RunningSet,
					})
					if err != nil {
						return nil, err
					}
					go func() {
						if err := disp.ResendReports(cmd.Context()); err != nil {
							log.Warn("pending status reports not resent", "error", err)
						}
					}()
					go sessionreport.Report(cmd.Context(), log, sessionreport.ListTimeout, time.Now,
						hello.Agents, listers, conn)
					return conn, nil
				},
				Backoff: supervisor.DefaultBackoff(),
				Logger:  log,
			})
			go disp.RunExpiry(runCtx, holdSweepInterval)
			log.Info("starting runtime", "server", cfg.ServerURL)
			return sup.Run(cmd.Context())
		},
	}
}
