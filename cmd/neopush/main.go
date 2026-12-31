// Command neopush starts the NeoPush push notification server in single-binary (--mode=all)
// or distributed role-split (--mode=gateway|logic|dispatcher|scheduler|admin|portal) mode,
// and provides operational subcommands ("migrate", "admin create-user").
package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/oatapp/neopush/internal/admin"
	"github.com/oatapp/neopush/internal/analytics"
	"github.com/oatapp/neopush/internal/authn"
	"github.com/oatapp/neopush/internal/bus"
	"github.com/oatapp/neopush/internal/config"
	"github.com/oatapp/neopush/internal/dispatcher"
	"github.com/oatapp/neopush/internal/gateway"
	"github.com/oatapp/neopush/internal/logic"
	"github.com/oatapp/neopush/internal/netguard"
	"github.com/oatapp/neopush/internal/nodeid"
	"github.com/oatapp/neopush/internal/portal"
	"github.com/oatapp/neopush/internal/router"
	"github.com/oatapp/neopush/internal/runtime/admincmd"
	"github.com/oatapp/neopush/internal/runtime/cli"
	"github.com/oatapp/neopush/internal/runtime/migratecmd"
	"github.com/oatapp/neopush/internal/scheduler"
	"github.com/oatapp/neopush/internal/server"
	"github.com/oatapp/neopush/internal/storage"
	"github.com/oatapp/neopush/pkg/snowflake"
	"github.com/oatapp/neopush/web"
	"github.com/redis/go-redis/v9"
)

const secretInvalidateChannel = "np:secret:invalidate"

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "migrate":
			migratecmd.Run(os.Args[2:])
			return
		case "admin":
			runAdminCmd(os.Args[2:])
			return
		case "healthcheck":
			cli.RunHealthcheckCmd(os.Args[2:])
			return
		}
	}

	cfg, err := loadServerConfig(os.Args[1:])
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
		var fErr *cli.FlagParseError
		if errors.As(err, &fErr) {
			os.Exit(2)
		}
		slog.Error("load config failed", "error", err)
		os.Exit(1)
	}
	cli.ConfigureLogger(cfg.LogFormat)

	sigCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// Decouple background component lifecycles from OS signal context so shutdown
	// drains HTTP -> scheduler -> gateway -> dispatcher -> analytics in strict order.
	bgCtx, bgCancel := context.WithCancel(context.Background())
	defer bgCancel()

	keyring, err := config.NewKeyRing(cfg.MasterKeyVersion, cfg.MasterKeys)
	if err != nil {
		slog.Error("init keyring failed", "error", err)
		os.Exit(1)
	}

	// Storage: PostgreSQL when configured via NEOPUSH_POSTGRES_* (or legacy NEOPUSH_POSTGRES_DSN),
	// otherwise zero-dependency MemoryStore.
	var store storage.Store
	var pgStore *storage.PostgresStore
	if pgDSN := cfg.EffectivePostgresDSN(); pgDSN != "" {
		pgStore, err = storage.NewPostgresStore(bgCtx, pgDSN)
		if err != nil {
			slog.Error("connect postgres failed", "error", err)
			os.Exit(1)
		}
		defer pgStore.Close()
		if cfg.IsProduction() {
			if err := storage.VerifySchemaVersion(bgCtx, pgStore.Pool()); err != nil {
				slog.Error("schema version check failed", "error", err)
				os.Exit(1)
			}
		} else {
			if n, err := storage.MigrateUp(bgCtx, pgStore.Pool()); err != nil {
				slog.Error("auto-migrate failed", "error", err)
				os.Exit(1)
			} else if n > 0 {
				slog.Info("auto-applied database migrations", "count", n)
			}
		}
		store = pgStore
		slog.Info("connected to PostgreSQL storage")
	} else {
		store = storage.NewMemoryStore()
		slog.Info("running with in-memory storage (set NEOPUSH_POSTGRES_HOST/NEOPUSH_POSTGRES_DATABASE or NEOPUSH_POSTGRES_DSN for PostgreSQL)")
	}

	// Redis: required in production for distributed routing, nonces, QPS rate limiting, node ID leases, and sessions.
	var rdb redis.UniversalClient
	var rt router.Router
	var freq logic.FrequencyLimiter
	var nonceStore server.NonceStore
	var qpsLimiter server.QPSLimiter
	var sessStore authn.SessionStore
	var delayQueue *scheduler.RedisDelayQueue
	var nodeLease *nodeid.Lease
	var readyChecks []server.ReadinessCheck

	redisAddrs := cfg.RedisAddrs()
	if len(redisAddrs) > 0 {
		var redisTLS *tls.Config
		if cfg.RedisTLSEnabled || cfg.RedisTLSCAFile != "" {
			redisTLS, err = config.BuildTLSConfig(cfg.RedisTLSCAFile, cfg.RedisTLSInsecureSkipVerify)
			if err != nil {
				slog.Error("build redis tls config failed", "error", err)
				os.Exit(1)
			}
		}
		rdb = redis.NewUniversalClient(&redis.UniversalOptions{
			Addrs:            redisAddrs,
			MasterName:       cfg.RedisMasterName,
			Username:         cfg.RedisUsername,
			Password:         cfg.RedisPassword,
			SentinelPassword: cfg.RedisSentinelPassword,
			DB:               cfg.RedisDB,
			TLSConfig:        redisTLS,
			PoolSize:         64,
			MinIdleConns:     8,
			DialTimeout:      5 * time.Second,
			ReadTimeout:      3 * time.Second,
			WriteTimeout:     3 * time.Second,
		})
		defer rdb.Close()
		if err := rdb.Ping(bgCtx).Err(); err != nil {
			slog.Error("connect redis failed", "error", err)
			os.Exit(1)
		}
		rt = router.NewRedisRouter(rdb)
		freq = logic.NewRedisFrequencyLimiter(rdb)
		nonceStore = server.NewRedisNonceStore(rdb, 10*time.Minute)
		qpsLimiter = server.NewRedisQPSLimiter(rdb)
		sessStore = authn.NewRedisSessionStore(rdb)
		delayQueue = scheduler.NewRedisDelayQueue(rdb, 8)
		readyChecks = append(readyChecks, server.ReadinessCheck{
			Name:  "redis",
			Check: func(c context.Context) error { return rdb.Ping(c).Err() },
		})

		leaser := nodeid.NewRedisLeaser(rdb)
		if cfg.NodeIDAuto {
			nodeLease, err = leaser.AcquireAuto(bgCtx, cfg.GatewayID)
		} else {
			nodeLease, err = leaser.AcquireFixed(bgCtx, cfg.NodeID, cfg.GatewayID)
		}
		if err != nil {
			slog.Error("acquire snowflake node id lease failed", "node_id", cfg.NodeID, "auto", cfg.NodeIDAuto, "owner", cfg.GatewayID, "error", err)
			os.Exit(1)
		}
		cfg.NodeID = nodeLease.NodeID
		nodeLease.StartRenew(bgCtx, func(lErr error) {
			slog.Error("snowflake node id lease lost; initiating graceful shutdown", "node_id", nodeLease.NodeID, "error", lErr)
			stop()
		})
		readyChecks = append(readyChecks, server.ReadinessCheck{
			Name: "nodeid_lease",
			Check: func(_ context.Context) error {
				if !nodeLease.Healthy() {
					return nodeid.ErrLeaseLost
				}
				return nil
			},
		})
		defer func() {
			relCtx, relCancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer relCancel()
			_ = nodeLease.Release(relCtx)
		}()
		slog.Info("connected to Redis and leased snowflake node id", "addrs", redisAddrs, "node_id", cfg.NodeID, "master_name", cfg.RedisMasterName)
	} else {
		if cfg.NodeIDAuto {
			slog.Error("NEOPUSH_NODE_ID=auto requires NEOPUSH_REDIS_ADDR")
			os.Exit(1)
		}
		rt = router.NewMemoryRouter()
		freq = logic.NewMemoryFrequencyLimiter()
		nonceStore = server.NewNonceCache(5 * time.Minute)
		qpsLimiter = server.NewMemoryQPSLimiter()
		sessStore = authn.NewMemorySessionStore()
		slog.Info("running with in-memory router/nonces/sessions (set NEOPUSH_REDIS_ADDR for Redis)")
	}

	idGen, err := snowflake.New(cfg.NodeID)
	if err != nil {
		slog.Error("init snowflake failed", "error", err)
		os.Exit(1)
	}

	var eng *logic.Engine
	sink := analytics.NewService(store, func(c context.Context, appID int64) (analytics.WebhookTarget, bool) {
		if eng == nil {
			return analytics.WebhookTarget{}, false
		}
		return eng.ResolveWebhookTarget(c, appID)
	})
	if pgStore != nil {
		sink.Metrics().SetPoolStatsFunc(func() analytics.PoolStats {
			st := pgStore.Pool().Stat()
			return analytics.PoolStats{
				Acquired: st.AcquiredConns(),
				Idle:     st.IdleConns(),
				Total:    st.TotalConns(),
			}
		})
	}

	// Internal message bus: kafka | redis | memory (auto-selected from config).
	var q bus.Queue
	var redisBus *bus.RedisStreamBus
	busDriver := cfg.EffectiveBusDriver()
	switch busDriver {
	case "kafka":
		var kafkaTLS *tls.Config
		if cfg.KafkaTLSEnabled || cfg.KafkaTLSCAFile != "" {
			kafkaTLS, err = config.BuildTLSConfig(cfg.KafkaTLSCAFile, cfg.KafkaTLSInsecureSkipVerify)
			if err != nil {
				slog.Error("build kafka tls config failed", "error", err)
				os.Exit(1)
			}
		}
		kb, kErr := bus.NewKafkaBus(bus.KafkaConfig{
			Brokers:          cfg.KafkaBrokers,
			TopicPrefix:      cfg.KafkaTopicPrefix,
			ClientID:         cfg.GatewayID,
			SASLMechanism:    cfg.KafkaSASLMechanism,
			SASLUsername:     cfg.KafkaSASLUsername,
			SASLPassword:     cfg.KafkaSASLPassword,
			TLSConfig:        kafkaTLS,
			Compression:      cfg.KafkaCompression,
			AutoCreateTopics: cfg.KafkaAutoCreateTopics,
			OnDLQ:            func(bus.Lane) { sink.Metrics().BusDLQ.Add(1) },
		})
		if kErr != nil {
			slog.Error("init kafka bus failed", "error", kErr)
			os.Exit(1)
		}
		pingCtx, pingCancel := context.WithTimeout(bgCtx, 5*time.Second)
		if err := kb.Ping(pingCtx); err != nil {
			pingCancel()
			slog.Error("connect kafka brokers failed", "brokers", cfg.KafkaBrokers, "error", err)
			_ = kb.Close()
			os.Exit(1)
		}
		pingCancel()
		q = kb
		readyChecks = append(readyChecks, server.ReadinessCheck{
			Name:  "kafka",
			Check: kb.Ping,
		})
		slog.Info("connected to Kafka message bus", "brokers", cfg.KafkaBrokers, "topic_prefix", cfg.KafkaTopicPrefix)
	case "redis":
		if rdb == nil {
			slog.Error("redis bus driver requires NEOPUSH_REDIS_ADDR")
			os.Exit(1)
		}
		redisBus = bus.NewRedisStreamBusWithOptions(rdb, bus.RedisStreamOptions{
			Consumer:       cfg.GatewayID,
			MaxPendingLag:  cfg.BusMaxPendingLag,
			OnBackpressure: func(bus.Lane) { sink.Metrics().BusBackpressure.Add(1) },
			OnDLQ:          func(bus.Lane) { sink.Metrics().BusDLQ.Add(1) },
		})
		q = redisBus
		slog.Info("using Redis Streams message bus", "max_pending_lag", cfg.BusMaxPendingLag)
	default:
		q = bus.NewMemoryBus(4096)
		slog.Info("running with in-memory message bus")
	}
	defer q.Close()

	if cfg.AnalyticsViaBus {
		sink.SetBus(q)
		slog.Info("analytics bus ingestion enabled", "bus_driver", busDriver)
	}
	sink.Start(bgCtx)

	// Bootstrap default demo app only in non-production environments.
	if !cfg.IsProduction() {
		bootstrapDemoApp(bgCtx, store, keyring, idGen, cfg)
	}

	disp := dispatcher.NewDispatcherWithOptions(dispatcher.Options{
		DryRun:               cfg.DryRunVendors,
		AllowCustomEndpoints: cfg.AllowCustomVendorEndpoints,
		Hooks: dispatcher.Hooks{
			OnInvalidDevice: func(c context.Context, appID int64, deviceID, vendor string) {
				// Clear only vendor push token/subscription so the device retains WS QoS 1 capability.
				if err := store.ClearDevicePushToken(c, appID, deviceID); err != nil {
					slog.WarnContext(c, "clear invalid device push token failed", "app_id", appID, "device_id", deviceID, "vendor", vendor, "error", err)
				}
			},
		},
	})

	eng = logic.NewEngine(store, rt, q, disp, sink, keyring, idGen, freq)
	eng.SetAppCacheTTL(30 * time.Second)

	// Enable asynchronous bulk tasks and distributed vendor bus dispatch in split or all modes.
	if cfg.Mode == config.ModeAll || cfg.Mode == config.ModeLogic {
		eng.SetAsyncBulk(true)
		eng.SetAsyncVendorDispatch(true)
	}

	var gw *gateway.Gateway
	var wg sync.WaitGroup

	trustedProxies, err := netguard.ParseTrustedProxies(cfg.TrustedProxies)
	if err != nil {
		slog.Error("parse trusted proxies failed", "error", err)
		os.Exit(1)
	}

	if cfg.Mode == config.ModeAll || cfg.Mode == config.ModeGateway {
		gw = gateway.New(gateway.Options{
			GatewayID:                   cfg.GatewayID,
			HeartbeatInterval:           cfg.HeartbeatInterval,
			HeartbeatTimeout:            cfg.HeartbeatTimeout,
			InflightTimeout:             cfg.InflightTimeout,
			DrainTimeout:                cfg.DrainTimeout,
			AllowedOrigins:              cfg.WSAllowedOrigins,
			AllowAnyOrigin:              !cfg.IsProduction() && len(cfg.WSAllowedOrigins) == 0,
			AuthTimeout:                 cfg.WSAuthTimeout,
			MaxConnections:              cfg.WSMaxConnections,
			MaxConnsPerUser:             cfg.WSMaxConnsPerUser,
			MaxConnsPerIP:               cfg.WSMaxConnsPerIP,
			MaxPendingAuth:              cfg.WSMaxPendingAuth,
			MaxUpgradesPerIPPerSec:      cfg.WSUpgradeRPSPerIP,
			MaxAuthFailuresPerIP:        cfg.WSMaxAuthFailuresPerIP,
			AuthBlockDuration:           cfg.WSAuthBlockDuration,
			MaxFramesPerSec:             cfg.WSMaxFramesPerSec,
			TrustedProxies:              trustedProxies,
			AllowUnsafeWebPushEndpoints: !cfg.IsProduction() && cfg.AllowCustomVendorEndpoints,
		}, rt, eng)
		eng.SetOnlinePusher(gw)
		eng.SetLocalGatewayID(cfg.GatewayID)
		gw.Start(bgCtx)
		gw.StartBusConsumer(bgCtx, q)
	}

	if rdb != nil && (gw != nil || eng != nil) {
		wg.Go(func() {
			subscribeSecretInvalidations(bgCtx, rdb, gw, eng)
		})
	}

	broadcastSecretInvalidation := func(appID int64) {
		if gw != nil {
			gw.InvalidateAppSecret(appID)
		}
		if eng != nil {
			eng.InvalidateAppCache(appID)
		}
		if rdb != nil {
			_ = rdb.Publish(context.Background(), secretInvalidateChannel, strconv.FormatInt(appID, 10)).Err()
		}
	}

	var sched *scheduler.Scheduler
	if cfg.Mode == config.ModeAll || cfg.Mode == config.ModeScheduler {
		schedOpts := scheduler.Options{
			OwnerID:        cfg.GatewayID,
			PollInterval:   time.Second,
			PartitionAhead: cfg.PartitionAhead,
			RetentionDays:  cfg.RetentionDays,
			Workers:        cfg.SchedulerWorkers,
			DelayQueue:     delayQueue,
			RetryHandler: func(c context.Context, item scheduler.RetryItem) error {
				return q.Publish(c, bus.LaneBatch, bus.Envelope{
					Kind:     "vendor_push",
					AppID:    item.AppID,
					TaskID:   item.TaskID,
					MsgID:    item.MsgID,
					DeviceID: item.DeviceID,
					Attempt:  item.Attempt,
					Payload:  item.Payload,
				})
			},
		}
		if redisBus != nil {
			schedOpts.DeadGatewayReaper = func(c context.Context) (int, error) {
				return redisBus.ReapDeadGatewayLanes(c, rt.IsGatewayAlive, func(rc context.Context, env bus.Envelope) error {
					if env.Kind != "online_push" {
						return nil
					}
					var p logic.OnlinePushEnvelopePayload
					if err := json.Unmarshal(env.Payload, &p); err != nil {
						return nil
					}
					eng.OnOfflineFallback(rc, env.AppID, env.UserID, env.DeviceID, p.Message)
					return nil
				})
			}
		}
		sched = scheduler.New(schedOpts, store, eng)
		sched.Start(bgCtx)
	}

	if cfg.Mode == config.ModeAll || cfg.Mode == config.ModeDispatcher {
		wg.Go(func() {
			slog.Info("starting dispatcher bus workers", "concurrency", cfg.DispatcherConcurrency)
			eng.RunDispatcherWorkers(bgCtx, cfg.DispatcherConcurrency)
		})
		if cfg.AnalyticsViaBus {
			wg.Go(func() {
				slog.Info("starting analytics bus consumer")
				sink.RunBusConsumer(bgCtx, q)
			})
		}
	}

	var uiHandler http.Handler
	if !cfg.IsProduction() && cfg.Mode == config.ModeAll {
		uiHandler = web.Handler()
	}

	enablePublicAPI := cfg.Mode == config.ModeAll || cfg.Mode == config.ModeLogic
	enableWS := cfg.Mode == config.ModeAll || cfg.Mode == config.ModeGateway
	enablePortal := cfg.Mode == config.ModeAll || cfg.Mode == config.ModePortal
	enableAdmin := cfg.Mode == config.ModeAll || cfg.Mode == config.ModeAdmin
	servePublicHTTP := enablePublicAPI || enableWS || enablePortal

	secureCookies := cfg.IsProduction() || (cfg.TLSCertFile != "" && cfg.TLSKeyFile != "")
	adminTLS := cfg.AdminTLSCertFile != "" && cfg.AdminTLSKeyFile != ""

	apiSrv := server.NewWithOptions(store, eng, gw, sink, keyring, idGen, uiHandler, server.Options{
		AdminToken:            cfg.AdminToken,
		NonceStore:            nonceStore,
		QPSLimiter:            qpsLimiter,
		AllowUnsafeWebhookURL: !cfg.IsProduction() && cfg.AllowCustomVendorEndpoints,
		DisablePublicAPI:      !enablePublicAPI,
		DisableWS:             !enableWS,
		RetentionDays:         cfg.RetentionDays,
		TrustedProxies:        trustedProxies,
		EnableHSTS:            secureCookies,
		ReadinessChecks:       readyChecks,
	})

	if enablePortal {
		var defaultOIDC *authn.OIDCConfig
		if cfg.PortalOIDCIssuer != "" && cfg.PortalOIDCClientID != "" {
			defaultOIDC = &authn.OIDCConfig{
				IssuerURL:    cfg.PortalOIDCIssuer,
				ClientID:     cfg.PortalOIDCClientID,
				ClientSecret: cfg.PortalOIDCClientSecret,
				RedirectURL:  cfg.PortalOIDCRedirectURL,
			}
		}
		portalSvc := portal.New(store, eng, sink, sessStore, keyring, idGen, web.PortalHandler(), portal.Options{
			DefaultOIDC:           defaultOIDC,
			SecureCookies:         secureCookies,
			EnableHSTS:            secureCookies,
			AllowUnsafeWebhookURL: !cfg.IsProduction() && cfg.AllowCustomVendorEndpoints,
			TrustedProxies:        trustedProxies,
			OnInvalidateSecret:    broadcastSecretInvalidation,
		})
		apiSrv.MountPublicHandler("/portal/", portalSvc.Handler())
		apiSrv.MountPublicHandler("/portal", portalSvc.Handler())
	}

	if enableAdmin {
		var connCounter admin.ConnectionCounter
		if gw != nil {
			connCounter = gw
		}
		adminSvc := admin.New(store, sessStore, keyring, idGen, sink, connCounter, web.AdminHandler(), admin.Options{
			SecureCookies:      secureCookies || adminTLS,
			EnableHSTS:         secureCookies || adminTLS,
			AllowUnsafeURLs:    !cfg.IsProduction() && cfg.AllowCustomVendorEndpoints,
			TrustedProxies:     trustedProxies,
			OnInvalidateSecret: broadcastSecretInvalidation,
		})
		apiSrv.MountAdminHandler("/admin/", adminSvc.Handler())
		apiSrv.MountAdminHandler("/admin", adminSvc.Handler())
	}

	var httpServer *http.Server
	if servePublicHTTP {
		httpServer = &http.Server{
			Addr:              cfg.HTTPAddr,
			Handler:           apiSrv.Handler(),
			ReadHeaderTimeout: 10 * time.Second,
			IdleTimeout:       120 * time.Second,
			MaxHeaderBytes:    64 << 10,
		}
		if cfg.TLSCertFile != "" && cfg.TLSKeyFile != "" {
			httpServer.TLSConfig = config.BuildServerTLSConfig()
		}
		wg.Go(func() {
			slog.Info("neopush public server listening", "env", cfg.Env, "mode", cfg.Mode, "addr", cfg.HTTPAddr)
			var serveErr error
			if cfg.TLSCertFile != "" && cfg.TLSKeyFile != "" {
				serveErr = httpServer.ListenAndServeTLS(cfg.TLSCertFile, cfg.TLSKeyFile)
			} else {
				serveErr = httpServer.ListenAndServe()
			}
			if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
				slog.Error("public http server error", "error", serveErr)
				stop()
			}
		})
	}

	var adminServer *http.Server
	if cfg.AdminAddr != "" {
		adminServer = &http.Server{
			Addr:              cfg.AdminAddr,
			Handler:           apiSrv.AdminHandler(),
			ReadHeaderTimeout: 10 * time.Second,
			ReadTimeout:       15 * time.Second,
			WriteTimeout:      30 * time.Second,
			IdleTimeout:       60 * time.Second,
			MaxHeaderBytes:    64 << 10,
		}
		if adminTLS {
			adminServer.TLSConfig = config.BuildServerTLSConfig()
		}
		wg.Go(func() {
			slog.Info("neopush internal admin/metrics server listening", "mode", cfg.Mode, "addr", cfg.AdminAddr, "admin_dashboard", enableAdmin, "tls", adminTLS)
			var serveErr error
			if adminTLS {
				serveErr = adminServer.ListenAndServeTLS(cfg.AdminTLSCertFile, cfg.AdminTLSKeyFile)
			} else {
				serveErr = adminServer.ListenAndServe()
			}
			if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
				slog.Error("admin http server error", "error", serveErr)
				stop()
			}
		})
	}

	<-sigCtx.Done()
	slog.Info("shutting down neopush gracefully")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.DrainTimeout)
	defer cancel()

	// 1. Stop accepting new public API, portal, and admin HTTP requests first.
	if httpServer != nil {
		if err := httpServer.Shutdown(shutdownCtx); err != nil {
			slog.Warn("public http server shutdown warning", "error", err)
		}
	}
	if adminServer != nil {
		if err := adminServer.Shutdown(shutdownCtx); err != nil {
			slog.Warn("admin http server shutdown warning", "error", err)
		}
	}
	// 2. Stop scheduler polling and wait for active leased tasks to finish.
	if sched != nil {
		sched.Shutdown()
	}
	// 3. Drain active WebSocket connections and flush unacked QoS 1 fallbacks.
	if gw != nil {
		if err := gw.Shutdown(shutdownCtx); err != nil {
			slog.Warn("gateway shutdown warning", "error", err)
		}
	}
	// 4. Stop background contexts (dispatcher workers, pubsub) and flush analytics batches/webhooks.
	bgCancel()
	sink.Shutdown()

	wg.Wait()
	slog.Info("neopush stopped cleanly")
}

func subscribeSecretInvalidations(ctx context.Context, rdb redis.UniversalClient, gw *gateway.Gateway, eng *logic.Engine) {
	pubsub := rdb.Subscribe(ctx, secretInvalidateChannel)
	defer pubsub.Close()
	ch := pubsub.Channel()
	for {
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-ch:
			if !ok {
				return
			}
			if appID, err := strconv.ParseInt(msg.Payload, 10, 64); err == nil && appID > 0 {
				if gw != nil {
					gw.InvalidateAppSecret(appID)
				}
				if eng != nil {
					eng.InvalidateAppCache(appID)
				}
				slog.InfoContext(ctx, "invalidated cached app secret", "app_id", appID)
			}
		}
	}
}

func loadServerConfig(args []string) (config.Config, error) {
	return cli.LoadServerConfig(args, "")
}

func parseMigrateArgs(args []string) (action, configPath string, err error) {
	return cli.ParseMigrateArgs(args)
}

func runAdminCmd(args []string) {
	if len(args) == 0 || args[0] != "create-user" {
		fmt.Fprintln(os.Stderr, "usage: neopush admin create-user [--config=<path>] --username=<name> --password=<pass> [--email=<email>]")
		os.Exit(2)
	}
	admincmd.RunCreateUser(args[1:])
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
		slog.WarnContext(ctx, "bootstrap demo app encrypt failed", "error", err)
		return
	}
	app, err := st.CreateApp(ctx, storage.App{
		AppID:        idGen.NextID(),
		TenantID:     1,
		AppKey:       cfg.BootstrapAppKey,
		AppSecretEnc: enc,
		Name:         "Default Demo App",
		QPSLimit:     5000,
		DailyUserCap: 1000,
		Status:       1,
	})
	if err != nil {
		slog.WarnContext(ctx, "bootstrap demo app create failed", "app_key", cfg.BootstrapAppKey, "error", err)
		return
	}
	slog.Info("bootstrapped demo app", "app_id", app.AppID, "app_key", app.AppKey)
}
