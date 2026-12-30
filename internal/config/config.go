// Package config loads runtime configuration and provides AES-GCM secret encryption with key rotation.
package config

import (
	"fmt"
	"io"
	"maps"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	// EnvDevelopment is the default local development environment.
	EnvDevelopment = "development"
	// EnvStaging is a pre-production environment.
	EnvStaging = "staging"
	// EnvProduction enforces strict production safety checks at startup.
	EnvProduction = "production"

	// devFallbackMasterKey is a deterministic 32-byte key used ONLY in non-production development.
	devFallbackMasterKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	// devBootstrapSecret is the well-known demo secret forbidden in production.
	devBootstrapSecret = "demo_app_secret_change_me_32bytes"
)

// Mode selects which NeoPush service roles run in the current process.
type Mode string

const (
	// ModeAll runs all NeoPush roles in a single binary (admin/metrics still bound strictly to AdminAddr).
	ModeAll Mode = "all"
	// ModeGateway runs only the WebSocket/TCP long-connection gateway and its bus consumer.
	ModeGateway Mode = "gateway"
	// ModeLogic runs only the push logic engine and S2S /v1 REST API server.
	ModeLogic Mode = "logic"
	// ModeDispatcher runs only the offline vendor dispatcher bus workers.
	ModeDispatcher Mode = "dispatcher"
	// ModeScheduler runs only the leased scheduled/timezone task and partition maintenance workers.
	ModeScheduler Mode = "scheduler"
	// ModeAdmin runs only the isolated Admin Dashboard and /metrics on AdminAddr.
	ModeAdmin Mode = "admin"
	// ModePortal runs only the public Tenant Portal (/portal/v1 and Portal UI).
	ModePortal Mode = "portal"
)

// Config holds process-wide NeoPush configuration parsed from environment variables and flags.
type Config struct {
	Env                        string
	LogFormat                  string
	Mode                       Mode
	NodeID                     int64
	NodeIDAuto                 bool
	GatewayID                  string
	HTTPAddr                   string
	AdminAddr                  string
	AdminToken                 string
	WSAddr                     string
	WSAllowedOrigins           []string
	WSAuthTimeout              time.Duration
	WSMaxConnections           int64
	WSMaxConnsPerUser          int
	WSMaxPendingAuth           int64
	WSUpgradeRPSPerIP          float64
	PostgresDSN                string
	RedisAddr                  string
	RedisMasterName            string
	RedisUsername              string
	RedisPassword              string
	RedisSentinelPassword      string
	RedisDB                    int
	RedisTLSEnabled            bool
	RedisTLSCAFile             string
	RedisTLSInsecureSkipVerify bool
	BusDriver                  string
	BusMaxPendingLag           int64
	AnalyticsViaBus            bool
	KafkaBrokers               []string
	KafkaTopicPrefix           string
	KafkaSASLMechanism         string
	KafkaSASLUsername          string
	KafkaSASLPassword          string
	KafkaTLSEnabled            bool
	KafkaTLSCAFile             string
	KafkaTLSInsecureSkipVerify bool
	KafkaCompression           string
	KafkaAutoCreateTopics      bool
	MasterKeyVersion           string
	MasterKeys                 map[string]string
	HeartbeatInterval          time.Duration
	HeartbeatTimeout           time.Duration
	InflightTimeout            time.Duration
	DrainTimeout               time.Duration
	PartitionAhead             int
	RetentionDays              int
	DispatcherConcurrency      int
	SchedulerWorkers           int
	DryRunVendors              bool
	AllowCustomVendorEndpoints bool
	BootstrapAppKey            string
	BootstrapSecret            string
	PortalOIDCIssuer           string
	PortalOIDCClientID         string
	PortalOIDCClientSecret     string
	PortalOIDCRedirectURL      string
	TLSCertFile                string
	TLSKeyFile                 string
}

// IsProduction reports whether the configuration targets production.
func (c Config) IsProduction() bool {
	return c.Env == EnvProduction
}

// RedisAddrs splits comma-separated Redis addresses into a trimmed slice.
func (c Config) RedisAddrs() []string {
	return splitCSV(c.RedisAddr)
}

// EffectiveBusDriver resolves BusDriver ("", "auto", "memory", "redis", "kafka") to a concrete driver name.
func (c Config) EffectiveBusDriver() string {
	d := strings.ToLower(strings.TrimSpace(c.BusDriver))
	if d != "" && d != "auto" {
		return d
	}
	if len(c.KafkaBrokers) > 0 {
		return "kafka"
	}
	if len(c.RedisAddrs()) > 0 {
		return "redis"
	}
	return "memory"
}

// Load loads NeoPush configuration from an optional TOML file, overridden by
// NEOPUSH_* environment variables. If configPath is empty, it behaves identically
// to LoadFromEnv.
func Load(configPath string) (Config, error) {
	configPath = strings.TrimSpace(configPath)
	if configPath == "" {
		return LoadFromEnv()
	}
	return LoadFromFile(configPath)
}

// LoadFromFile loads NeoPush configuration from a TOML file at path, overridden by
// NEOPUSH_* environment variables, failing fast on unknown keys or invalid values.
func LoadFromFile(path string) (Config, error) {
	fc, err := decodeTOMLFile(path)
	if err != nil {
		return Config{}, err
	}
	return load(fc)
}

// LoadFromReader loads NeoPush configuration from TOML content read from r,
// overridden by NEOPUSH_* environment variables, failing fast on unknown keys or invalid values.
func LoadFromReader(r io.Reader) (Config, error) {
	fc, err := decodeTOML(r)
	if err != nil {
		return Config{}, err
	}
	return load(fc)
}

// LoadFromEnv loads NeoPush configuration from environment variables, failing fast on invalid values.
func LoadFromEnv() (Config, error) {
	return load(nil)
}

func load(fc *fileConfig) (Config, error) {
	if fc == nil {
		fc = &fileConfig{}
	}

	env := strings.ToLower(resolveString("NEOPUSH_ENV", fc.Env, EnvDevelopment, false))
	isProd := env == EnvProduction

	var (
		nodeID     int64 = 1
		nodeIDAuto bool
		nodeIDSet  bool
		err        error
	)
	if fc.NodeID != nil {
		nodeID = fc.NodeID.id
		nodeIDAuto = fc.NodeID.auto
		nodeIDSet = true
	}
	if nodeIDRaw := strings.TrimSpace(os.Getenv("NEOPUSH_NODE_ID")); nodeIDRaw != "" {
		nodeIDSet = true
		if strings.EqualFold(nodeIDRaw, "auto") {
			nodeIDAuto = true
			nodeID = 0
		} else {
			nodeIDAuto = false
			nodeID, err = strconv.ParseInt(nodeIDRaw, 10, 64)
			if err != nil {
				return Config{}, fmt.Errorf("parse NEOPUSH_NODE_ID=%q as int64 or 'auto': %w", nodeIDRaw, err)
			}
		}
	}

	redisDB, err := resolveInt64("NEOPUSH_REDIS_DB", fc.Redis.DB, 0)
	if err != nil {
		return Config{}, err
	}
	redisTLSEnabled, err := resolveBool("NEOPUSH_REDIS_TLS_ENABLED", fc.Redis.TLS.Enabled, false)
	if err != nil {
		return Config{}, err
	}
	redisTLSInsecure, err := resolveBool("NEOPUSH_REDIS_TLS_INSECURE_SKIP_VERIFY", fc.Redis.TLS.InsecureSkipVerify, false)
	if err != nil {
		return Config{}, err
	}
	busMaxPendingLag, err := resolveInt64("NEOPUSH_BUS_MAX_PENDING_LAG", fc.Bus.MaxPendingLag, 200000)
	if err != nil {
		return Config{}, err
	}
	kafkaTLSEnabled, err := resolveBool("NEOPUSH_KAFKA_TLS_ENABLED", fc.Kafka.TLS.Enabled, false)
	if err != nil {
		return Config{}, err
	}
	kafkaTLSInsecure, err := resolveBool("NEOPUSH_KAFKA_TLS_INSECURE_SKIP_VERIFY", fc.Kafka.TLS.InsecureSkipVerify, false)
	if err != nil {
		return Config{}, err
	}
	kafkaAutoCreate, err := resolveBool("NEOPUSH_KAFKA_AUTO_CREATE_TOPICS", fc.Kafka.AutoCreateTopics, !isProd)
	if err != nil {
		return Config{}, err
	}
	wsAuthTimeout, err := resolveDuration("NEOPUSH_WS_AUTH_TIMEOUT", fc.WS.AuthTimeout, 5*time.Second)
	if err != nil {
		return Config{}, err
	}
	wsMaxConns, err := resolveInt64("NEOPUSH_WS_MAX_CONNECTIONS", fc.WS.MaxConnections, 0)
	if err != nil {
		return Config{}, err
	}
	wsMaxConnsPerUser, err := resolveInt64("NEOPUSH_WS_MAX_CONNS_PER_USER", fc.WS.MaxConnsPerUser, 16)
	if err != nil {
		return Config{}, err
	}
	wsMaxPendingAuth, err := resolveInt64("NEOPUSH_WS_MAX_PENDING_AUTH", fc.WS.MaxPendingAuth, 2048)
	if err != nil {
		return Config{}, err
	}
	wsUpgradeRPS, err := resolveFloat64("NEOPUSH_WS_UPGRADE_RPS_PER_IP", fc.WS.UpgradeRPSPerIP, 20)
	if err != nil {
		return Config{}, err
	}
	hbInterval, err := resolveDuration("NEOPUSH_HEARTBEAT_INTERVAL", fc.WS.HeartbeatInterval, 30*time.Second)
	if err != nil {
		return Config{}, err
	}
	hbTimeout, err := resolveDuration("NEOPUSH_HEARTBEAT_TIMEOUT", fc.WS.HeartbeatTimeout, 90*time.Second)
	if err != nil {
		return Config{}, err
	}
	inflightTimeout, err := resolveDuration("NEOPUSH_INFLIGHT_TIMEOUT", fc.WS.InflightTimeout, 5*time.Second)
	if err != nil {
		return Config{}, err
	}
	drainTimeout, err := resolveDuration("NEOPUSH_DRAIN_TIMEOUT", fc.Server.DrainTimeout, 10*time.Second)
	if err != nil {
		return Config{}, err
	}
	partAhead, err := resolveInt64("NEOPUSH_PARTITION_AHEAD_DAYS", fc.Scheduler.PartitionAheadDays, 7)
	if err != nil {
		return Config{}, err
	}
	retentionDays, err := resolveInt64("NEOPUSH_RETENTION_DAYS", fc.Scheduler.RetentionDays, 30)
	if err != nil {
		return Config{}, err
	}
	dispConc, err := resolveInt64("NEOPUSH_DISPATCHER_CONCURRENCY", fc.Dispatcher.Concurrency, 32)
	if err != nil {
		return Config{}, err
	}
	schedWorkers, err := resolveInt64("NEOPUSH_SCHEDULER_WORKERS", fc.Scheduler.Workers, 4)
	if err != nil {
		return Config{}, err
	}
	dryRun, err := resolveBool("NEOPUSH_DRY_RUN_VENDORS", fc.Dispatcher.DryRunVendors, !isProd)
	if err != nil {
		return Config{}, err
	}
	allowCustomEndpoints, err := resolveBool("NEOPUSH_ALLOW_CUSTOM_VENDOR_ENDPOINTS", fc.Dispatcher.AllowCustomVendorEndpoints, false)
	if err != nil {
		return Config{}, err
	}

	gwID := resolveString("NEOPUSH_GATEWAY_ID", fc.GatewayID, "", true)
	gwIDSet := gwID != ""
	if gwID == "" && !isProd {
		gwID = "gw-1"
	}

	redisAddr := strings.TrimSpace(os.Getenv("NEOPUSH_REDIS_ADDR"))
	if redisAddr == "" {
		if fc.Redis.Addrs != nil && len(trimStringSlice(*fc.Redis.Addrs)) > 0 {
			redisAddr = strings.Join(trimStringSlice(*fc.Redis.Addrs), ",")
		} else if fc.Redis.Addr != nil {
			redisAddr = strings.TrimSpace(*fc.Redis.Addr)
		}
	}

	defaultBootstrapKey := "demo_app_key"
	defaultBootstrapSecret := devBootstrapSecret
	defaultLogFmt := "text"
	if isProd {
		defaultBootstrapKey = ""
		defaultBootstrapSecret = ""
		defaultLogFmt = "json"
	}

	cfg := Config{
		Env:                        env,
		LogFormat:                  strings.ToLower(resolveString("NEOPUSH_LOG_FORMAT", fc.LogFormat, defaultLogFmt, false)),
		Mode:                       Mode(resolveString("NEOPUSH_MODE", fc.Mode, string(ModeAll), true)),
		NodeID:                     nodeID,
		NodeIDAuto:                 nodeIDAuto,
		GatewayID:                  gwID,
		HTTPAddr:                   resolveString("NEOPUSH_HTTP_ADDR", fc.Server.HTTPAddr, ":8080", false),
		AdminAddr:                  resolveString("NEOPUSH_ADMIN_ADDR", fc.Server.AdminAddr, "127.0.0.1:9090", true),
		AdminToken:                 resolveString("NEOPUSH_ADMIN_TOKEN", fc.Server.AdminToken, "", true),
		WSAddr:                     resolveString("NEOPUSH_WS_ADDR", fc.Server.WSAddr, ":8081", false),
		WSAllowedOrigins:           resolveStringSlice("NEOPUSH_WS_ALLOWED_ORIGINS", fc.WS.AllowedOrigins),
		WSAuthTimeout:              wsAuthTimeout,
		WSMaxConnections:           wsMaxConns,
		WSMaxConnsPerUser:          int(wsMaxConnsPerUser),
		WSMaxPendingAuth:           wsMaxPendingAuth,
		WSUpgradeRPSPerIP:          wsUpgradeRPS,
		PostgresDSN:                resolveString("NEOPUSH_POSTGRES_DSN", fc.Postgres.DSN, "", true),
		RedisAddr:                  redisAddr,
		RedisMasterName:            resolveString("NEOPUSH_REDIS_MASTER_NAME", fc.Redis.MasterName, "", true),
		RedisUsername:              resolveString("NEOPUSH_REDIS_USERNAME", fc.Redis.Username, "", true),
		RedisPassword:              resolveStringUntrimmed("NEOPUSH_REDIS_PASSWORD", fc.Redis.Password),
		RedisSentinelPassword:      resolveStringUntrimmed("NEOPUSH_REDIS_SENTINEL_PASSWORD", fc.Redis.SentinelPassword),
		RedisDB:                    int(redisDB),
		RedisTLSEnabled:            redisTLSEnabled,
		RedisTLSCAFile:             resolveString("NEOPUSH_REDIS_TLS_CA_FILE", fc.Redis.TLS.CAFile, "", true),
		RedisTLSInsecureSkipVerify: redisTLSInsecure,
		BusDriver:                  strings.ToLower(resolveString("NEOPUSH_BUS_DRIVER", fc.Bus.Driver, "", true)),
		BusMaxPendingLag:           busMaxPendingLag,
		KafkaBrokers:               resolveStringSlice("NEOPUSH_KAFKA_BROKERS", fc.Kafka.Brokers),
		KafkaTopicPrefix:           resolveString("NEOPUSH_KAFKA_TOPIC_PREFIX", fc.Kafka.TopicPrefix, "neopush", false),
		KafkaSASLMechanism:         strings.ToLower(resolveString("NEOPUSH_KAFKA_SASL_MECHANISM", fc.Kafka.SASLMechanism, "", true)),
		KafkaSASLUsername:          resolveString("NEOPUSH_KAFKA_SASL_USERNAME", fc.Kafka.SASLUsername, "", true),
		KafkaSASLPassword:          resolveStringUntrimmed("NEOPUSH_KAFKA_SASL_PASSWORD", fc.Kafka.SASLPassword),
		KafkaTLSEnabled:            kafkaTLSEnabled,
		KafkaTLSCAFile:             resolveString("NEOPUSH_KAFKA_TLS_CA_FILE", fc.Kafka.TLS.CAFile, "", true),
		KafkaTLSInsecureSkipVerify: kafkaTLSInsecure,
		KafkaCompression:           strings.ToLower(resolveString("NEOPUSH_KAFKA_COMPRESSION", fc.Kafka.Compression, "zstd", false)),
		KafkaAutoCreateTopics:      kafkaAutoCreate,
		MasterKeyVersion:           resolveString("NEOPUSH_MASTER_KEY_VERSION", fc.Crypto.MasterKeyVersion, "v1", false),
		MasterKeys:                 make(map[string]string),
		HeartbeatInterval:          hbInterval,
		HeartbeatTimeout:           hbTimeout,
		InflightTimeout:            inflightTimeout,
		DrainTimeout:               drainTimeout,
		PartitionAhead:             int(partAhead),
		RetentionDays:              int(retentionDays),
		DispatcherConcurrency:      int(dispConc),
		SchedulerWorkers:           int(schedWorkers),
		DryRunVendors:              dryRun,
		AllowCustomVendorEndpoints: allowCustomEndpoints,
		BootstrapAppKey:            resolveString("NEOPUSH_BOOTSTRAP_APP_KEY", fc.Bootstrap.AppKey, defaultBootstrapKey, true),
		BootstrapSecret:            resolveString("NEOPUSH_BOOTSTRAP_APP_SECRET", fc.Bootstrap.AppSecret, defaultBootstrapSecret, true),
		PortalOIDCIssuer:           resolveString("NEOPUSH_PORTAL_OIDC_ISSUER", fc.Portal.OIDC.Issuer, "", true),
		PortalOIDCClientID:         resolveString("NEOPUSH_PORTAL_OIDC_CLIENT_ID", fc.Portal.OIDC.ClientID, "", true),
		PortalOIDCClientSecret:     resolveString("NEOPUSH_PORTAL_OIDC_CLIENT_SECRET", fc.Portal.OIDC.ClientSecret, "", true),
		PortalOIDCRedirectURL:      resolveString("NEOPUSH_PORTAL_OIDC_REDIRECT_URL", fc.Portal.OIDC.RedirectURL, "", true),
		TLSCertFile:                resolveString("NEOPUSH_TLS_CERT_FILE", fc.Server.TLS.CertFile, "", true),
		TLSKeyFile:                 resolveString("NEOPUSH_TLS_KEY_FILE", fc.Server.TLS.KeyFile, "", true),
	}

	if keysSpec := strings.TrimSpace(os.Getenv("NEOPUSH_MASTER_KEYS")); keysSpec != "" {
		parsed, err := ParseKeySpec(keysSpec)
		if err != nil {
			return Config{}, fmt.Errorf("parse NEOPUSH_MASTER_KEYS: %w", err)
		}
		cfg.MasterKeys = parsed
	} else if single := strings.TrimSpace(os.Getenv("NEOPUSH_MASTER_KEY")); single != "" {
		cfg.MasterKeys[cfg.MasterKeyVersion] = single
	} else if len(fc.Crypto.MasterKeys) > 0 {
		maps.Copy(cfg.MasterKeys, fc.Crypto.MasterKeys)
	} else if fc.Crypto.MasterKey != nil && strings.TrimSpace(*fc.Crypto.MasterKey) != "" {
		cfg.MasterKeys[cfg.MasterKeyVersion] = strings.TrimSpace(*fc.Crypto.MasterKey)
	} else if !isProd {
		// Deterministic 32-byte development fallback key; forbidden in production.
		cfg.MasterKeys[cfg.MasterKeyVersion] = devFallbackMasterKey
	}

	analyticsViaBus, err := resolveBool("NEOPUSH_ANALYTICS_VIA_BUS", fc.Bus.AnalyticsViaBus, cfg.EffectiveBusDriver() == "kafka")
	if err != nil {
		return Config{}, err
	}
	cfg.AnalyticsViaBus = analyticsViaBus

	if isProd {
		if !nodeIDSet {
			return Config{}, fmt.Errorf("production requires explicit node_id (NEOPUSH_NODE_ID)")
		}
		if !gwIDSet {
			return Config{}, fmt.Errorf("production requires explicit gateway_id (NEOPUSH_GATEWAY_ID)")
		}
	}

	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Validate verifies that the configuration values are well-formed and safe for the active environment.
func (c Config) Validate() error {
	switch c.Env {
	case "", EnvDevelopment, EnvStaging, EnvProduction:
	default:
		return fmt.Errorf("invalid env %q (want development|staging|production)", c.Env)
	}
	switch c.Mode {
	case ModeAll, ModeGateway, ModeLogic, ModeDispatcher, ModeScheduler, ModeAdmin, ModePortal:
	default:
		return fmt.Errorf("invalid mode %q", c.Mode)
	}
	if !c.NodeIDAuto && (c.NodeID < 0 || c.NodeID > 1023) {
		return fmt.Errorf("node id %d out of range [0, 1023]", c.NodeID)
	}
	if c.HeartbeatInterval <= 0 {
		return fmt.Errorf("heartbeat interval must be positive")
	}
	if c.HeartbeatTimeout <= c.HeartbeatInterval {
		return fmt.Errorf("heartbeat timeout must exceed heartbeat interval")
	}
	if c.InflightTimeout <= 0 {
		return fmt.Errorf("inflight timeout must be positive")
	}
	if c.DrainTimeout <= 0 {
		return fmt.Errorf("drain timeout must be positive")
	}
	if c.WSAuthTimeout < 0 {
		return fmt.Errorf("NEOPUSH_WS_AUTH_TIMEOUT must not be negative")
	}
	switch strings.ToLower(strings.TrimSpace(c.BusDriver)) {
	case "", "auto", "memory", "redis", "kafka":
	default:
		return fmt.Errorf("invalid NEOPUSH_BUS_DRIVER %q (want auto|memory|redis|kafka)", c.BusDriver)
	}
	if c.BusMaxPendingLag < 0 {
		return fmt.Errorf("NEOPUSH_BUS_MAX_PENDING_LAG must not be negative")
	}
	effBus := c.EffectiveBusDriver()
	if effBus == "kafka" {
		if len(c.KafkaBrokers) == 0 {
			return fmt.Errorf("kafka bus driver requires NEOPUSH_KAFKA_BROKERS")
		}
		switch c.KafkaSASLMechanism {
		case "":
		case "plain", "scram-sha-256", "scram-sha-512":
			if c.KafkaSASLUsername == "" || c.KafkaSASLPassword == "" {
				return fmt.Errorf("kafka SASL mechanism %q requires NEOPUSH_KAFKA_SASL_USERNAME and NEOPUSH_KAFKA_SASL_PASSWORD", c.KafkaSASLMechanism)
			}
		default:
			return fmt.Errorf("invalid NEOPUSH_KAFKA_SASL_MECHANISM %q (want plain|scram-sha-256|scram-sha-512)", c.KafkaSASLMechanism)
		}
		switch c.KafkaCompression {
		case "", "none", "zstd", "lz4", "snappy", "gzip":
		default:
			return fmt.Errorf("invalid NEOPUSH_KAFKA_COMPRESSION %q (want none|zstd|lz4|snappy|gzip)", c.KafkaCompression)
		}
	}
	activeKey, ok := c.MasterKeys[c.MasterKeyVersion]
	if !ok {
		return fmt.Errorf("active master key version %q not found in master keys", c.MasterKeyVersion)
	}
	if (c.TLSCertFile == "") != (c.TLSKeyFile == "") {
		return fmt.Errorf("both NEOPUSH_TLS_CERT_FILE and NEOPUSH_TLS_KEY_FILE must be set together")
	}

	if c.IsProduction() {
		if strings.EqualFold(activeKey, devFallbackMasterKey) {
			return fmt.Errorf("production forbids the development fallback master key")
		}
		if c.PostgresDSN == "" {
			return fmt.Errorf("production requires NEOPUSH_POSTGRES_DSN")
		}
		if len(c.RedisAddrs()) == 0 {
			return fmt.Errorf("production requires NEOPUSH_REDIS_ADDR")
		}
		if c.NodeIDAuto && len(c.RedisAddrs()) == 0 {
			return fmt.Errorf("production NEOPUSH_NODE_ID=auto requires NEOPUSH_REDIS_ADDR")
		}
		if c.RedisTLSInsecureSkipVerify {
			return fmt.Errorf("production forbids NEOPUSH_REDIS_TLS_INSECURE_SKIP_VERIFY=true")
		}
		if c.KafkaTLSInsecureSkipVerify {
			return fmt.Errorf("production forbids NEOPUSH_KAFKA_TLS_INSECURE_SKIP_VERIFY=true")
		}
		if effBus == "memory" {
			return fmt.Errorf("production forbids in-memory bus driver")
		}
		if c.AdminToken != "" {
			return fmt.Errorf("production forbids interim static NEOPUSH_ADMIN_TOKEN; use /admin session auth")
		}
		if c.GatewayID == "" {
			return fmt.Errorf("production requires NEOPUSH_GATEWAY_ID")
		}
		if c.DryRunVendors {
			return fmt.Errorf("production requires NEOPUSH_DRY_RUN_VENDORS=false")
		}
		if c.AllowCustomVendorEndpoints {
			return fmt.Errorf("production forbids NEOPUSH_ALLOW_CUSTOM_VENDOR_ENDPOINTS=true")
		}
		if c.BootstrapAppKey != "" || c.BootstrapSecret != "" {
			return fmt.Errorf("production forbids bootstrap demo app credentials")
		}
	}
	return nil
}

// ParseKeySpec parses comma-separated "version=hexkey" entries into a key map.
func ParseKeySpec(spec string) (map[string]string, error) {
	out := make(map[string]string)
	for part := range strings.SplitSeq(spec, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		ver, hexKey, ok := strings.Cut(part, "=")
		ver = strings.TrimSpace(ver)
		hexKey = strings.TrimSpace(hexKey)
		if !ok || ver == "" || hexKey == "" {
			return nil, fmt.Errorf("invalid key entry %q: expected version=hex", part)
		}
		if strings.Contains(ver, ":") {
			return nil, fmt.Errorf("key version %q must not contain ':'", ver)
		}
		out[ver] = hexKey
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no keys parsed from specification")
	}
	return out, nil
}

func resolveString(envKey string, fileVal *string, def string, allowEmptyFile bool) string {
	if v := strings.TrimSpace(os.Getenv(envKey)); v != "" {
		return v
	}
	if fileVal != nil {
		v := strings.TrimSpace(*fileVal)
		if allowEmptyFile || v != "" {
			return v
		}
	}
	return def
}

func resolveStringUntrimmed(envKey string, fileVal *string) string {
	if v := os.Getenv(envKey); v != "" {
		return v
	}
	if fileVal != nil {
		return *fileVal
	}
	return ""
}

func resolveInt64(envKey string, fileVal *int64, def int64) (int64, error) {
	if fileVal != nil {
		def = *fileVal
	}
	v, _, err := envInt64Strict(envKey, def)
	return v, err
}

func resolveFloat64(envKey string, fileVal *float64, def float64) (float64, error) {
	if fileVal != nil {
		def = *fileVal
	}
	v, _, err := envFloat64Strict(envKey, def)
	return v, err
}

func resolveBool(envKey string, fileVal *bool, def bool) (bool, error) {
	if fileVal != nil {
		def = *fileVal
	}
	v, _, err := envBoolStrict(envKey, def)
	return v, err
}

func resolveDuration(envKey string, fileVal *tomlDuration, def time.Duration) (time.Duration, error) {
	if fileVal != nil {
		def = time.Duration(*fileVal)
	}
	v, _, err := envDurationStrict(envKey, def)
	return v, err
}

func resolveStringSlice(envKey string, fileVal *[]string) []string {
	if raw := strings.TrimSpace(os.Getenv(envKey)); raw != "" {
		return splitCSV(raw)
	}
	if fileVal != nil {
		return trimStringSlice(*fileVal)
	}
	return nil
}

func envInt64Strict(key string, def int64) (int64, bool, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return def, false, nil
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, true, fmt.Errorf("parse %s=%q as int64: %w", key, raw, err)
	}
	return v, true, nil
}

func envDurationStrict(key string, def time.Duration) (time.Duration, bool, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return def, false, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		return 0, true, fmt.Errorf("parse %s=%q as duration: %w", key, raw, err)
	}
	return d, true, nil
}

func splitCSV(raw string) []string {
	var out []string
	for part := range strings.SplitSeq(raw, ",") {
		if v := strings.TrimSpace(part); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func envFloat64Strict(key string, def float64) (float64, bool, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return def, false, nil
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, true, fmt.Errorf("parse %s=%q as float64: %w", key, raw, err)
	}
	return v, true, nil
}

func envBoolStrict(key string, def bool) (bool, bool, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return def, false, nil
	}
	b, err := strconv.ParseBool(raw)
	if err != nil {
		return false, true, fmt.Errorf("parse %s=%q as bool: %w", key, raw, err)
	}
	return b, true, nil
}
