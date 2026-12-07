// Command worker runs Konduite's background consumers: outbox relay,
// message delivery, Slack sync and notifications as they are added.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"go.opentelemetry.io/otel"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/conversations"
	"github.com/iykeevans/konduite/backend/internal/deliveries"
	"github.com/iykeevans/konduite/backend/internal/executions"
	"github.com/iykeevans/konduite/backend/internal/integrations"
	"github.com/iykeevans/konduite/backend/internal/messages"
	"github.com/iykeevans/konduite/backend/internal/notifications"
	"github.com/iykeevans/konduite/backend/internal/outbox"
	"github.com/iykeevans/konduite/backend/internal/platform/config"
	"github.com/iykeevans/konduite/backend/internal/platform/db"
	"github.com/iykeevans/konduite/backend/internal/platform/idempotency"
	"github.com/iykeevans/konduite/backend/internal/platform/log"
	"github.com/iykeevans/konduite/backend/internal/platform/metrics"
	"github.com/iykeevans/konduite/backend/internal/platform/nats"
	"github.com/iykeevans/konduite/backend/internal/platform/natsmetrics"
	"github.com/iykeevans/konduite/backend/internal/platform/telemetry"
	"github.com/iykeevans/konduite/backend/internal/presence"
	"github.com/iykeevans/konduite/backend/internal/store"
	"github.com/iykeevans/konduite/backend/internal/webpush"
	"github.com/iykeevans/konduite/backend/internal/worker"
)

func main() {
	slog.SetDefault(log.New(os.Stdout, slog.LevelInfo))
	if err := run(); err != nil {
		slog.Error("worker exited", "error", err)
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

	shutdownTracing, err := telemetry.Setup(ctx, "konduite-worker", os.Getenv)
	if err != nil {
		return err
	}
	shutdownMetrics, err := metrics.Setup(ctx, "konduite-worker", os.Getenv)
	if err != nil {
		return err
	}
	defer func() {
		flushCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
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

	bus, err := nats.Connect(cfg.NATSURL, "konduite-worker")
	if err != nil {
		return err
	}
	defer bus.Close()
	if err := bus.EnsureStreams(ctx); err != nil {
		return err
	}

	if err := natsmetrics.Register(otel.Meter("konduite/worker"), natsmetrics.FromClient(bus)); err != nil {
		return err
	}

	reg := worker.NewRegistry()
	relay := outbox.NewRelay(pool, bus, outbox.Config{Logger: slog.Default()})
	if err := reg.Add("outbox-relay", relay.Run); err != nil {
		return err
	}
	router := deliveries.NewRouter(pool, slog.Default(), deliveries.WithExecutionStarter(executions.NewRouteStarter()))
	if err := reg.Add("message-router", func(ctx context.Context) error {
		return bus.Consume(ctx, deliveries.ConsumerSpec(slog.Default()), router.Handle)
	}); err != nil {
		return err
	}

	sweeper := presence.NewService(pool, presence.DefaultTimeout)
	if err := reg.Add("presence-sweeper", func(ctx context.Context) error {
		return presence.RunSweeper(ctx, sweeper, presence.SweepInterval, slog.Default())
	}); err != nil {
		return err
	}

	deliverySweeper := deliveries.NewSweeper(pool, deliveries.SweepConfig(cfg.DeliverySweep), slog.Default())
	if err := reg.Add("delivery-sweeper", deliverySweeper.RunEvery); err != nil {
		return err
	}

	lostSweeper := executions.NewRuntimeLostSweeper(
		executions.NewService(executions.NewPostgresRepository(pool), nil, nil, nil),
		executions.RuntimeLostConfig(cfg.ExecutionSweep), slog.Default())
	if err := reg.Add("execution-runtime-lost-sweeper", lostSweeper.RunEvery); err != nil {
		return err
	}

	idemStore := idempotency.NewPostgresStore(pool)
	if err := reg.Add("idempotency-pruner", func(ctx context.Context) error {
		return idempotency.RunPruner(ctx, idemStore, idempotency.PruneInterval, slog.Default())
	}); err != nil {
		return err
	}

	notifier := notifications.NewConsumer(pool, slog.Default())
	if err := reg.Add("notifications", func(ctx context.Context) error {
		return bus.Consume(ctx, notifications.ConsumerSpec(slog.Default()), notifier.Handle)
	}); err != nil {
		return err
	}

	az := authz.NewWithProjects(authz.StoreMemberships(store.New(pool)), authz.WithGrants(auth.KindAgent, authz.StoreGrants(store.New(pool))))
	conversationService := conversations.NewService(conversations.NewPostgresRepository(pool), az)
	inbound := integrations.NewInboundProcessor(integrations.NewPostgresProcessorStore(pool), messages.NewService(messages.NewPostgresRepository(pool), conversationService), slog.Default())
	if err := reg.Add("slack-inbound", func(ctx context.Context) error {
		return bus.Consume(ctx, integrations.InboundConsumerSpec(slog.Default()), inbound.Handle)
	}); err != nil {
		return err
	}

	if cfg.Slack.Enabled() {
		cipher, err := integrations.NewCipher(cfg.Slack.EncryptionKey.Bytes())
		if err != nil {
			return err
		}
		outbound := integrations.NewOutbound(integrations.NewPostgresOutboundStore(pool), integrations.NewPostgresRepository(pool), cipher, integrations.NewSlackClient(integrations.SlackConfig{}), slog.Default())
		if err := reg.Add("slack-outbound", func(ctx context.Context) error {
			return bus.Consume(ctx, integrations.OutboundConsumerSpec(slog.Default()), outbound.Handle)
		}); err != nil {
			return err
		}
	} else {
		slog.Info("Slack outbound disabled: SLACK_* settings not set")
	}

	if cfg.WebPush.Enabled() {
		repo := webpush.NewPostgresRepository(pool)
		sender := webpush.NewSender(repo, az, webpush.VAPIDPush(webpush.VAPID{
			PublicKey: cfg.WebPush.PublicKey, PrivateKey: cfg.WebPush.PrivateKey.Value(), Subject: cfg.WebPush.Subject,
		}), slog.Default())
		if err := reg.Add("webpush", func(ctx context.Context) error {
			return bus.Consume(ctx, webpush.ConsumerSpec(slog.Default()), sender.Handle)
		}); err != nil {
			return err
		}
	} else {
		slog.Info("web push disabled: WEB_PUSH_* settings not set")
	}

	slog.Info("worker started", "env", cfg.Env)
	if err := reg.Run(ctx, cfg.WorkerDrainTimeout); err != nil {
		return err
	}
	slog.Info("worker stopped")
	return nil
}
