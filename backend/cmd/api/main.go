// Command api runs the Konduite HTTP API.
package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iykeevans/konduite/backend/internal/activity"
	"github.com/iykeevans/konduite/backend/internal/admin"
	"github.com/iykeevans/konduite/backend/internal/agents"
	"github.com/iykeevans/konduite/backend/internal/agentsessions"
	"github.com/iykeevans/konduite/backend/internal/api"
	"github.com/iykeevans/konduite/backend/internal/approvals"
	"github.com/iykeevans/konduite/backend/internal/audit"
	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/blockers"
	"github.com/iykeevans/konduite/backend/internal/conversations"
	"github.com/iykeevans/konduite/backend/internal/deadletters"
	"github.com/iykeevans/konduite/backend/internal/decisions"
	"github.com/iykeevans/konduite/backend/internal/deliveries"
	"github.com/iykeevans/konduite/backend/internal/executions"
	"github.com/iykeevans/konduite/backend/internal/gateway"
	"github.com/iykeevans/konduite/backend/internal/integrations"
	"github.com/iykeevans/konduite/backend/internal/members"
	"github.com/iykeevans/konduite/backend/internal/messages"
	"github.com/iykeevans/konduite/backend/internal/notifications"
	"github.com/iykeevans/konduite/backend/internal/platform/config"
	"github.com/iykeevans/konduite/backend/internal/platform/db"
	"github.com/iykeevans/konduite/backend/internal/platform/idempotency"
	"github.com/iykeevans/konduite/backend/internal/platform/log"
	"github.com/iykeevans/konduite/backend/internal/platform/metrics"
	"github.com/iykeevans/konduite/backend/internal/platform/nats"
	"github.com/iykeevans/konduite/backend/internal/platform/server"
	"github.com/iykeevans/konduite/backend/internal/platform/telemetry"
	"github.com/iykeevans/konduite/backend/internal/presence"
	"github.com/iykeevans/konduite/backend/internal/projectagents"
	"github.com/iykeevans/konduite/backend/internal/projectmembers"
	"github.com/iykeevans/konduite/backend/internal/projects"
	"github.com/iykeevans/konduite/backend/internal/realtime"
	"github.com/iykeevans/konduite/backend/internal/runtimeauth"
	"github.com/iykeevans/konduite/backend/internal/runtimes"
	"github.com/iykeevans/konduite/backend/internal/store"
	"github.com/iykeevans/konduite/backend/internal/tasks"
	"github.com/iykeevans/konduite/backend/internal/webpush"
	"github.com/iykeevans/konduite/backend/internal/workspaces"
	"github.com/iykeevans/konduite/packages/contracts"
)

func main() {
	slog.SetDefault(log.New(os.Stdout, slog.LevelInfo))
	if err := run(); err != nil {
		slog.Error("api exited", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	shutdownTracing, err := telemetry.Setup(ctx, "konduite-api", os.Getenv)
	if err != nil {
		return err
	}
	shutdownMetrics, err := metrics.Setup(ctx, "konduite-api", os.Getenv)
	if err != nil {
		return err
	}
	defer func() {
		flushCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cfg.ShutdownTimeout)
		defer cancel()
		if err := shutdownTracing(flushCtx); err != nil {
			slog.Warn("trace exporter did not flush", "error", err)
		}
		if err := shutdownMetrics(flushCtx); err != nil {
			slog.Warn("metrics flush failed", "error", err)
		}
	}()

	pool, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	bus, err := nats.Connect(cfg.NATSURL, "konduite-api")
	if err != nil {
		return err
	}
	defer bus.Close()

	tokenKey, ok := cfg.RuntimeTokenKey.Key()
	if !ok {
		if _, tokenKey, err = ed25519.GenerateKey(rand.Reader); err != nil {
			return err
		}
		slog.Warn("RUNTIME_TOKEN_SIGNING_KEY not set: signing runtime tokens with a throwaway key, so they stop working on restart")
	}
	az := newAuthorizer(pool)
	idem, err := idempotency.New(idempotency.NewPostgresStore(pool), idempotency.Options{Logger: slog.Default()})
	if err != nil {
		return err
	}
	runtimeService := runtimes.NewService(runtimes.NewPostgresRepository(pool), az, tokenKey)
	runtimeHandler := runtimes.NewHandler(runtimeService)
	workspaceHandler := workspaces.NewHandler(workspaces.NewService(workspaces.NewPostgresRepository(pool), az)).WithIdempotency(idem)
	projectHandler := projects.NewHandler(projects.NewService(projects.NewPostgresRepository(pool), az)).WithIdempotency(idem)
	taskHandler := tasks.NewHandler(tasks.NewService(tasks.NewPostgresRepository(pool), az)).WithIdempotency(idem)
	conversationService := conversations.NewService(conversations.NewPostgresRepository(pool), az)
	conversationHandler := conversations.NewHandler(conversationService).WithIdempotency(idem)
	messageRepo := messages.NewPostgresRepository(pool)
	messageHandler := messages.NewHandler(messages.NewService(messageRepo, conversationService))
	asOwner := runtimeauth.UserMiddleware(runtimeService.VerifyActive)
	asAgent := runtimeauth.Middleware(runtimeService.VerifyActive, runtimeauth.StoreAgents(store.New(pool)))
	executionService := executions.NewService(executions.NewPostgresRepository(pool), conversationService, messageRepo, az)
	executionHandler := executions.NewHandler(executionService)
	executionRuntimeHandler := executions.NewRuntimeHandler(executionService, executionRuntimeVerifier(runtimeService))
	notificationHandler := notifications.NewHandler(notifications.NewService(notifications.NewPostgresRepository(pool), az))
	dlqHandler := deadletters.NewHandler(deadletters.NewService(bus, admin.NewAllowlist(cfg.PlatformAdmins), deadletters.NewPostgresRecorder(pool)))
	auditHandler := audit.NewHandler(audit.NewService(audit.NewPostgresRepository(pool), az).WithPlatformGate(admin.NewAllowlist(cfg.PlatformAdmins)))
	memberHandler := members.NewHandler(members.NewService(members.NewPostgresRepository(pool), az))
	blockerHandler := blockers.NewHandler(blockers.NewService(blockers.NewPostgresRepository(pool), az)).WithIdempotency(idem)
	decisionHandler := decisions.NewHandler(decisions.NewService(decisions.NewPostgresRepository(pool), az)).WithIdempotency(idem)
	approvalHandler := approvals.NewHandler(approvals.NewService(approvals.NewPostgresRepository(pool), az)).WithIdempotency(idem)
	projectMemberHandler := projectmembers.NewHandler(projectmembers.NewService(projectmembers.NewPostgresRepository(pool), az))
	projectAgentHandler := projectagents.NewHandler(projectagents.NewService(projectagents.NewPostgresRepository(pool), az))
	activityHandler := activity.NewHandler(activity.NewService(az, activity.DefaultSources(pool)...))
	agentHandler := agents.NewHandler(agents.NewRegistry(agents.NewPostgresRegistryRepository(pool), az),
		runtimeVerifier(runtimeService))
	sessionRepo := agentsessions.NewPostgresRepository(pool)
	sessionHandler := agentsessions.NewHandler(agentsessions.NewService(sessionRepo, az), sessionVerifier(runtimeService))
	tokenPub := tokenKey.Public().(ed25519.PublicKey)
	pusher := deliveries.NewPusher(pool, slog.Default())
	receiver := gateway.NewMux()
	acknowledger := deliveries.NewAcknowledger(pool)
	receiver.Handle(deliveries.FrameEventAck, acknowledger.HandleEventAck)
	receiver.Handle(deliveries.FrameReconcile, func(ctx context.Context, c *gateway.Conn, f contracts.Frame) error {
		if err := acknowledger.HandleReconcile(ctx, c, f); err != nil {
			return err
		}
		return executionService.HandleReconcile(ctx, c, f)
	})
	receiver.Handle(executions.FrameStatus, executionService.HandleStatus)
	presenceService := presence.NewService(pool, presence.DefaultTimeout)
	receiver.Handle(presence.FrameHeartbeat, presenceService.HandleHeartbeat)
	sessionFrames := agentsessions.NewFrames(sessionRepo)
	receiver.Handle(agentsessions.FrameDiscovered, sessionFrames.HandleDiscovered)
	receiver.Handle(agentsessions.FrameUpdated, sessionFrames.HandleUpdated)
	runtimeGateway := gateway.New(gateway.Config{
		Deliverer:   pusher,
		Receiver:    receiver,
		Presence:    presenceService,
		Verify:      func(token string) (runtimes.Claims, error) { return runtimes.VerifyAccessToken(tokenPub, token) },
		Agents:      agents.NewService(agents.NewPostgresRepository(pool)),
		Subscriber:  bus,
		Credentials: runtimeService,
	})

	dashboard, err := realtime.New(realtime.Config{
		Tickets:        realtime.NewTickets(30 * time.Second),
		Authz:          az,
		Subscriber:     bus,
		OriginPatterns: cfg.DashboardOrigins,
	})
	if err != nil {
		return err
	}

	routes := []func(chi.Router){runtimeHandler.Routes, workspaceHandler.Routes, projectHandler.Routes, taskHandler.Routes, conversationHandler.Routes, messageHandler.Routes, memberHandler.Routes, projectMemberHandler.Routes, projectAgentHandler.Routes, activityHandler.Routes, dlqHandler.Routes, agentHandler.Routes, sessionHandler.Routes, blockerHandler.Routes, decisionHandler.Routes, approvalHandler.Routes, executionHandler.Routes, notificationHandler.Routes, dashboard.TicketRoutes, auditHandler.Routes}
	publicRoutes := []func(chi.Router){runtimeHandler.TokenRoutes, agentHandler.RuntimeRoutes, sessionHandler.RuntimeRoutes, executionRuntimeHandler.RuntimeRoutes, messageHandler.RuntimeRoutes(asAgent), taskHandler.RuntimeRoutes(asAgent), blockerHandler.RuntimeRoutes(asAgent), decisionHandler.RuntimeRoutes(asAgent), approvalHandler.RuntimeRoutes(asAgent), runtimeGateway.Routes, dashboard.Routes, runtimeauth.MeRoutes(asOwner), conversationHandler.OwnerRoutes(asOwner), messageHandler.OwnerRoutes(asOwner), dashboard.OwnerRoutes(asOwner)}
	if cfg.WebPush.Enabled() {
		pushHandler := webpush.NewHandler(webpush.NewService(webpush.NewPostgresRepository(pool)), cfg.WebPush.PublicKey)
		routes = append(routes, pushHandler.Routes)
	}
	if cfg.Slack.Enabled() {
		cipher, err := integrations.NewCipher(cfg.Slack.EncryptionKey.Bytes())
		if err != nil {
			return err
		}
		slackClient := integrations.NewSlackClient(integrations.SlackConfig{
			ClientID: cfg.Slack.ClientID, ClientSecret: cfg.Slack.ClientSecret.Value(), RedirectURL: cfg.Slack.RedirectURL,
		})
		integrationHandler := integrations.NewHandler(
			integrations.NewService(integrations.NewPostgresRepository(pool), az, slackClient, cipher), cfg.WebBaseURL)
		routes = append(routes, integrationHandler.Routes)
		eventsHandler := integrations.NewEventsHandler(integrations.EventsConfig{
			Store: integrations.NewPostgresInbound(pool), SigningSecret: cfg.Slack.SigningSecret.Bytes(), AppID: cfg.Slack.AppID,
		})
		publicRoutes = append(publicRoutes, integrationHandler.CallbackRoutes, eventsHandler.EventsRoutes)
	} else {
		slog.Info("Slack integration disabled: SLACK_* settings not set")
	}

	srv := &http.Server{
		Handler: api.NewRouter(api.Deps{
			ReadinessChecks: map[string]api.Check{"postgres": db.Check(pool)},
			Authenticate:    auth.Middleware(auth.NewVerifier(auth.SupabaseOptions(cfg.SupabaseURL))),
			Routes:          routes,
			PublicRoutes:    publicRoutes,
		}),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", cfg.HTTPAddr)
	if err != nil {
		return err
	}
	slog.Info("api listening", "addr", ln.Addr().String(), "env", cfg.Env)
	serveErr := server.Serve(ctx, srv, ln, cfg.ShutdownTimeout)
	gwCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cfg.ShutdownTimeout)
	defer cancel()
	if err := runtimeGateway.Shutdown(gwCtx); err != nil {
		slog.Warn("runtime connections did not close in time", "error", err)
	}
	if err := dashboard.Shutdown(gwCtx); err != nil {
		slog.Warn("dashboard connections did not close in time", "error", err)
	}
	if serveErr != nil {
		return serveErr
	}
	slog.Info("api stopped")
	return nil
}

func newAuthorizer(pool *pgxpool.Pool) *authz.Authorizer {
	q := store.New(pool)
	return authz.NewWithProjects(authz.StoreMemberships(q),
		authz.WithGrants(auth.KindAgent, authz.StoreGrants(q)),
		authz.WithConversationParticipants(authz.StoreParticipants(q)))
}

func runtimeVerifier(svc *runtimes.Service) agents.RuntimeVerifier {
	return func(ctx context.Context, token string) (agents.Runtime, error) {
		c, err := svc.VerifyActive(ctx, token)
		return agents.Runtime{ID: c.RuntimeID, WorkspaceID: c.WorkspaceID}, err
	}
}

func executionRuntimeVerifier(svc *runtimes.Service) executions.RuntimeVerifier {
	return func(ctx context.Context, token string) (executions.RuntimeCaller, error) {
		c, err := svc.VerifyActive(ctx, token)
		return executions.RuntimeCaller{RuntimeID: c.RuntimeID, WorkspaceID: c.WorkspaceID, OwnerID: c.OwnerID}, err
	}
}

func sessionVerifier(svc *runtimes.Service) agentsessions.RuntimeVerifier {
	return func(ctx context.Context, token string) (agentsessions.Runtime, error) {
		c, err := svc.VerifyActive(ctx, token)
		return agentsessions.Runtime{ID: c.RuntimeID, WorkspaceID: c.WorkspaceID}, err
	}
}
