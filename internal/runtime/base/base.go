// Package base initializes shared runtime infrastructure (storage, Redis, node ID lease,
// snowflake IDs, analytics, and optional message bus) for split NeoPush component binaries
// without importing HTTP servers, gateways, dispatchers, schedulers, or web UI bundles.
package base

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"net/netip"
	"strconv"
	"time"

	"github.com/oatapp/neopush/internal/analytics"
	"github.com/oatapp/neopush/internal/bus"
	"github.com/oatapp/neopush/internal/config"
	"github.com/oatapp/neopush/internal/netguard"
	"github.com/oatapp/neopush/internal/nodeid"
	"github.com/oatapp/neopush/internal/router"
	"github.com/oatapp/neopush/internal/runtime/probe"
	"github.com/oatapp/neopush/internal/storage"
	"github.com/oatapp/neopush/pkg/snowflake"
	"github.com/redis/go-redis/v9"
)

// SecretInvalidateChannel is the Redis pub/sub channel used to evict cached app secrets across nodes.
const SecretInvalidateChannel = "np:secret:invalidate"

// InitOptions selects which shared subsystems a component binary needs.
type InitOptions struct {
	EnableBus          bool
	EnableRouter       bool
	EnableAnalyticsBus bool
	BootstrapDemo      bool
	WebhookResolver    func(ctx context.Context, appID int64) (analytics.WebhookTarget, bool)
}

// Infra holds initialized shared runtime dependencies.
type Infra struct {
	Store          storage.Store
	PGStore        *storage.PostgresStore
	Redis          redis.UniversalClient
	Router         router.Router
	NodeLease      *nodeid.Lease
	IDGen          *snowflake.Generator
	Bus            bus.Queue
	RedisBus       *bus.RedisStreamBus
	Analytics      *analytics.Service
	KeyRing        *config.KeyRing
	TrustedProxies []netip.Prefix
	ReadyChecks    []probe.ReadinessCheck
}

// Init sets up configured shared infrastructure. Call Close after background workers stop.
func Init(ctx context.Context, cfg *config.Config, opts InitOptions, onLeaseLost func()) (*Infra, error) {
	keyring, err := config.NewKeyRing(cfg.MasterKeyVersion, cfg.MasterKeys)
	if err != nil {
		return nil, fmt.Errorf("init keyring: %w", err)
	}
	trustedProxies, err := netguard.ParseTrustedProxies(cfg.TrustedProxies)
	if err != nil {
		return nil, fmt.Errorf("parse trusted proxies: %w", err)
	}

	inf := &Infra{
		KeyRing:        keyring,
		TrustedProxies: trustedProxies,
	}
	cleanupOnErr := func() {
		inf.Close()
	}

	if pgDSN := cfg.EffectivePostgresDSN(); pgDSN != "" {
		pgStore, pgErr := storage.NewPostgresStore(ctx, pgDSN)
		if pgErr != nil {
			return nil, fmt.Errorf("connect postgres: %w", pgErr)
		}
		inf.PGStore = pgStore
		if cfg.IsProduction() {
			if err := storage.VerifySchemaVersion(ctx, pgStore.Pool()); err != nil {
				cleanupOnErr()
				return nil, fmt.Errorf("schema version check: %w", err)
			}
		} else {
			if n, err := storage.MigrateUp(ctx, pgStore.Pool()); err != nil {
				cleanupOnErr()
				return nil, fmt.Errorf("auto-migrate: %w", err)
			} else if n > 0 {
				slog.Info("auto-applied database migrations", "count", n)
			}
		}
		inf.Store = pgStore
		slog.Info("connected to PostgreSQL storage")
	} else {
		inf.Store = storage.NewMemoryStore()
		slog.Info("running with in-memory storage (set NEOPUSH_POSTGRES_HOST/NEOPUSH_POSTGRES_DATABASE or NEOPUSH_POSTGRES_DSN for PostgreSQL)")
	}
	inf.ReadyChecks = append(inf.ReadyChecks, probe.ReadinessCheck{
		Name:  "storage",
		Check: inf.Store.Ping,
	})

	redisAddrs := cfg.RedisAddrs()
	if len(redisAddrs) > 0 {
		var redisTLS *tls.Config
		if cfg.RedisTLSEnabled || cfg.RedisTLSCAFile != "" {
			redisTLS, err = config.BuildTLSConfig(cfg.RedisTLSCAFile, cfg.RedisTLSInsecureSkipVerify)
			if err != nil {
				cleanupOnErr()
				return nil, fmt.Errorf("build redis tls config: %w", err)
			}
		}
		rdb := redis.NewUniversalClient(&redis.UniversalOptions{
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
		inf.Redis = rdb
		if err := rdb.Ping(ctx).Err(); err != nil {
			cleanupOnErr()
			return nil, fmt.Errorf("connect redis: %w", err)
		}
		if opts.EnableRouter {
			inf.Router = router.NewRedisRouter(rdb)
		}
		inf.ReadyChecks = append(inf.ReadyChecks, probe.ReadinessCheck{
			Name:  "redis",
			Check: func(c context.Context) error { return rdb.Ping(c).Err() },
		})

		leaser := nodeid.NewRedisLeaser(rdb)
		if cfg.NodeIDAuto {
			inf.NodeLease, err = leaser.AcquireAuto(ctx, cfg.GatewayID)
		} else {
			inf.NodeLease, err = leaser.AcquireFixed(ctx, cfg.NodeID, cfg.GatewayID)
		}
		if err != nil {
			cleanupOnErr()
			return nil, fmt.Errorf("acquire snowflake node id lease: %w", err)
		}
		cfg.NodeID = inf.NodeLease.NodeID
		lease := inf.NodeLease
		lease.StartRenew(ctx, func(lErr error) {
			slog.Error("snowflake node id lease lost; initiating graceful shutdown", "node_id", lease.NodeID, "error", lErr)
			if onLeaseLost != nil {
				onLeaseLost()
			}
		})
		inf.ReadyChecks = append(inf.ReadyChecks, probe.ReadinessCheck{
			Name: "nodeid_lease",
			Check: func(_ context.Context) error {
				if !lease.Healthy() {
					return nodeid.ErrLeaseLost
				}
				return nil
			},
		})
		slog.Info("connected to Redis and leased snowflake node id", "addrs", redisAddrs, "node_id", cfg.NodeID, "master_name", cfg.RedisMasterName)
	} else {
		if cfg.NodeIDAuto {
			cleanupOnErr()
			return nil, fmt.Errorf("NEOPUSH_NODE_ID=auto requires NEOPUSH_REDIS_ADDR")
		}
		if opts.EnableRouter {
			inf.Router = router.NewMemoryRouter()
		}
		slog.Info("running with in-memory router/nonces/sessions (set NEOPUSH_REDIS_ADDR for Redis)")
	}

	inf.IDGen, err = snowflake.New(cfg.NodeID)
	if err != nil {
		cleanupOnErr()
		return nil, fmt.Errorf("init snowflake: %w", err)
	}

	inf.Analytics = analytics.NewService(inf.Store, opts.WebhookResolver)
	if inf.PGStore != nil {
		pool := inf.PGStore.Pool()
		inf.Analytics.Metrics().SetPoolStatsFunc(func() analytics.PoolStats {
			st := pool.Stat()
			return analytics.PoolStats{
				Acquired: st.AcquiredConns(),
				Idle:     st.IdleConns(),
				Total:    st.TotalConns(),
			}
		})
	}

	if opts.EnableBus {
		busDriver := cfg.EffectiveBusDriver()
		switch busDriver {
		case "kafka":
			var kafkaTLS *tls.Config
			if cfg.KafkaTLSEnabled || cfg.KafkaTLSCAFile != "" {
				kafkaTLS, err = config.BuildTLSConfig(cfg.KafkaTLSCAFile, cfg.KafkaTLSInsecureSkipVerify)
				if err != nil {
					cleanupOnErr()
					return nil, fmt.Errorf("build kafka tls config: %w", err)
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
				OnDLQ:            func(bus.Lane) { inf.Analytics.Metrics().BusDLQ.Add(1) },
			})
			if kErr != nil {
				cleanupOnErr()
				return nil, fmt.Errorf("init kafka bus: %w", kErr)
			}
			pingCtx, pingCancel := context.WithTimeout(ctx, 5*time.Second)
			if err := kb.Ping(pingCtx); err != nil {
				pingCancel()
				_ = kb.Close()
				cleanupOnErr()
				return nil, fmt.Errorf("connect kafka brokers: %w", err)
			}
			pingCancel()
			inf.Bus = kb
			inf.ReadyChecks = append(inf.ReadyChecks, probe.ReadinessCheck{
				Name:  "kafka",
				Check: kb.Ping,
			})
			slog.Info("connected to Kafka message bus", "brokers", cfg.KafkaBrokers, "topic_prefix", cfg.KafkaTopicPrefix)
		case "redis":
			if inf.Redis == nil {
				cleanupOnErr()
				return nil, fmt.Errorf("redis bus driver requires NEOPUSH_REDIS_ADDR")
			}
			inf.RedisBus = bus.NewRedisStreamBusWithOptions(inf.Redis, bus.RedisStreamOptions{
				Consumer:       cfg.GatewayID,
				MaxPendingLag:  cfg.BusMaxPendingLag,
				OnBackpressure: func(bus.Lane) { inf.Analytics.Metrics().BusBackpressure.Add(1) },
				OnDLQ:          func(bus.Lane) { inf.Analytics.Metrics().BusDLQ.Add(1) },
			})
			inf.Bus = inf.RedisBus
			slog.Info("using Redis Streams message bus", "max_pending_lag", cfg.BusMaxPendingLag)
		default:
			inf.Bus = bus.NewMemoryBus(4096)
			slog.Info("running with in-memory message bus")
		}
		if opts.EnableAnalyticsBus && cfg.AnalyticsViaBus {
			inf.Analytics.SetBus(inf.Bus)
			slog.Info("analytics bus ingestion enabled", "bus_driver", busDriver)
		}
	}

	if opts.BootstrapDemo && !cfg.IsProduction() {
		bootstrapDemoApp(ctx, inf.Store, inf.KeyRing, inf.IDGen, *cfg)
	}
	return inf, nil
}

// Close releases leased node IDs, message bus, Redis, and PostgreSQL connections.
func (inf *Infra) Close() {
	if inf == nil {
		return
	}
	if inf.NodeLease != nil {
		relCtx, relCancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = inf.NodeLease.Release(relCtx)
		relCancel()
		inf.NodeLease = nil
	}
	if inf.Bus != nil {
		_ = inf.Bus.Close()
		inf.Bus = nil
	}
	if inf.Redis != nil {
		_ = inf.Redis.Close()
		inf.Redis = nil
	}
	if inf.PGStore != nil {
		inf.PGStore.Close()
		inf.PGStore = nil
	}
}

// SubscribeSecretInvalidations listens on Redis pub/sub for app secret rotation/disable events.
func SubscribeSecretInvalidations(ctx context.Context, rdb redis.UniversalClient, onInvalidate func(appID int64)) {
	if rdb == nil || onInvalidate == nil {
		return
	}
	pubsub := rdb.Subscribe(ctx, SecretInvalidateChannel)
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
				onInvalidate(appID)
				slog.InfoContext(ctx, "invalidated cached app secret", "app_id", appID)
			}
		}
	}
}

// BroadcastSecretInvalidation runs localFn and publishes appID to all other nodes via Redis.
func BroadcastSecretInvalidation(rdb redis.UniversalClient, appID int64, localFn func(int64)) {
	if localFn != nil {
		localFn(appID)
	}
	if rdb != nil {
		_ = rdb.Publish(context.Background(), SecretInvalidateChannel, strconv.FormatInt(appID, 10)).Err()
	}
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
