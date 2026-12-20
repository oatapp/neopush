// Command neopush starts the NeoPush push notification server in single-binary (--mode=all)
// or role-split (--mode=gateway|logic|dispatcher|scheduler) mode.
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/oatapp/neopush/internal/analytics"
	"github.com/oatapp/neopush/internal/bus"
	"github.com/oatapp/neopush/internal/config"
	"github.com/oatapp/neopush/internal/dispatcher"
	"github.com/oatapp/neopush/internal/gateway"
	"github.com/oatapp/neopush/internal/logic"
	"github.com/oatapp/neopush/internal/router"
	"github.com/oatapp/neopush/internal/scheduler"
	"github.com/oatapp/neopush/internal/server"
	"github.com/oatapp/neopush/internal/storage"
	"github.com/oatapp/neopush/pkg/snowflake"
	"github.com/oatapp/neopush/web"
	"github.com/redis/go-redis/v9"
)

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))

	cfg, err := config.LoadFromEnv()
	if err != nil {
		slog.Error("load config failed", "error", err)
		os.Exit(1)
	}

	modeFlag := flag.String("mode", string(cfg.Mode), "service role: all|gateway|logic|dispatcher|scheduler")
	addrFlag := flag.String("http-addr", cfg.HTTPAddr, "HTTP/WS listen address")
	flag.Parse()

	cfg.Mode = config.Mode(*modeFlag)
	cfg.HTTPAddr = *addrFlag
	if err := cfg.Validate(); err != nil {
		slog.Error("invalid configuration", "error", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	keyring, err := config.NewKeyRing(cfg.MasterKeyVersion, cfg.MasterKeys)
	if err != nil {
		slog.Error("init keyring failed", "error", err)
		os.Exit(1)
	}
	idGen, err := snowflake.New(cfg.NodeID)
	if err != nil {
		slog.Error("init snowflake failed", "error", err)
		os.Exit(1)
	}

	// Storage: PostgreSQL when NEOPUSH_POSTGRES_DSN is set, otherwise zero-dependency MemoryStore.
	var store storage.Store
	var pgStore *storage.PostgresStore
	if cfg.PostgresDSN != "" {
		pgStore, err = storage.NewPostgresStore(ctx, cfg.PostgresDSN)
		if err != nil {
			slog.Error("connect postgres failed", "error", err)
			os.Exit(1)
		}
		defer pgStore.Close()
		store = pgStore
		slog.Info("connected to PostgreSQL storage")
	} else {
		store = storage.NewMemoryStore()
		slog.Info("running with in-memory storage (set NEOPUSH_POSTGRES_DSN for PostgreSQL)")
	}

	// Redis: optional for routing, bus, and frequency limiting.
	var rt router.Router
	var q bus.Queue
	var freq logic.FrequencyLimiter
	if cfg.RedisAddr != "" {
		rdb := redis.NewClient(&redis.Options{
			Addr:     cfg.RedisAddr,
			Password: cfg.RedisPassword,
			DB:       cfg.RedisDB,
		})
		defer rdb.Close()
		if err := rdb.Ping(ctx).Err(); err != nil {
			slog.Error("connect redis failed", "error", err)
			os.Exit(1)
		}
		rt = router.NewRedisRouter(rdb)
		q = bus.NewRedisStreamBus(rdb, cfg.GatewayID)
		freq = logic.NewRedisFrequencyLimiter(rdb)
		slog.Info("connected to Redis router/bus", "addr", cfg.RedisAddr)
	} else {
		rt = router.NewMemoryRouter()
		q = bus.NewMemoryBus(4096)
		freq = logic.NewMemoryFrequencyLimiter()
		slog.Info("running with in-memory router/bus (set NEOPUSH_REDIS_ADDR for Redis)")
	}
	defer q.Close()

	// Bootstrap default demo app when store has no apps (enables immediate out-of-the-box Web Console testing).
	bootstrapDemoApp(ctx, store, keyring, idGen, cfg)

	disp := dispatcher.NewDispatcher(cfg.DryRunVendors, dispatcher.Hooks{
		OnInvalidToken: func(c context.Context, appID int64, vendor, token string) {
			if err := store.MarkDeviceTokenInvalid(c, appID, vendor, token); err != nil {
				slog.WarnContext(c, "mark invalid token failed", "app_id", appID, "vendor", vendor, "error", err)
			}
		},
	})

	var eng *logic.Engine
	sink := analytics.NewService(store, func(c context.Context, appID int64) (analytics.WebhookTarget, bool) {
		if eng == nil {
			return analytics.WebhookTarget{}, false
		}
		return eng.ResolveWebhookTarget(c, appID)
	})
	sink.Start(ctx)
	defer sink.Shutdown()

	eng = logic.NewEngine(store, rt, q, disp, sink, keyring, idGen, freq)

	var gw *gateway.Gateway
	if cfg.Mode == config.ModeAll || cfg.Mode == config.ModeGateway {
		gw = gateway.New(gateway.Options{
			GatewayID:         cfg.GatewayID,
			HeartbeatInterval: cfg.HeartbeatInterval,
			HeartbeatTimeout:  cfg.HeartbeatTimeout,
			InflightTimeout:   cfg.InflightTimeout,
			DrainTimeout:      cfg.DrainTimeout,
		}, rt, eng)
		eng.SetOnlinePusher(gw)
		gw.Start(ctx)
	}

	var sched *scheduler.Scheduler
	if cfg.Mode == config.ModeAll || cfg.Mode == config.ModeScheduler {
		sched = scheduler.New(scheduler.Options{
			PollInterval:   time.Second,
			PartitionAhead: cfg.PartitionAhead,
			RetentionDays:  cfg.RetentionDays,
		}, store, eng)
		sched.Start(ctx)
	}

	var uiHandler http.Handler
	if cfg.Mode == config.ModeAll || cfg.Mode == config.ModeLogic {
		uiHandler = web.Handler()
	}
	apiSrv := server.New(store, eng, gw, sink, keyring, idGen, uiHandler)
	httpServer := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           apiSrv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	var wg sync.WaitGroup
	wg.Go(func() {
		slog.Info("neopush server listening", "mode", cfg.Mode, "addr", cfg.HTTPAddr)
		var serveErr error
		if cfg.TLSCertFile != "" && cfg.TLSKeyFile != "" {
			serveErr = httpServer.ListenAndServeTLS(cfg.TLSCertFile, cfg.TLSKeyFile)
		} else {
			serveErr = httpServer.ListenAndServe()
		}
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			slog.Error("http server error", "error", serveErr)
			stop()
		}
	})

	<-ctx.Done()
	slog.Info("shutting down neopush gracefully")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.DrainTimeout)
	defer cancel()

	if sched != nil {
		sched.Shutdown()
	}
	if gw != nil {
		if err := gw.Shutdown(shutdownCtx); err != nil {
			slog.Warn("gateway shutdown warning", "error", err)
		}
	}
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		slog.Warn("http server shutdown warning", "error", err)
	}
	wg.Wait()
	slog.Info("neopush stopped cleanly")
}

func bootstrapDemoApp(ctx context.Context, st storage.Store, kr *config.KeyRing, idGen *snowflake.Generator, cfg config.Config) {
	if cfg.BootstrapAppKey == "" || cfg.BootstrapSecret == "" {
		return
	}
	if _, err := st.GetAppByKey(ctx, cfg.BootstrapAppKey); err == nil {
		return
	}
	enc, err := kr.Encrypt([]byte(cfg.BootstrapSecret))
	if err != nil {
		return
	}
	app, err := st.CreateApp(ctx, storage.App{
		AppID:        idGen.NextID(),
		AppKey:       cfg.BootstrapAppKey,
		AppSecretEnc: enc,
		Name:         "Default Demo App",
		QPSLimit:     5000,
		DailyUserCap: 1000,
		Status:       1,
	})
	if err == nil {
		slog.Info("bootstrapped demo app", "app_id", app.AppID, "app_key", app.AppKey)
	}
}
