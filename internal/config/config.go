// Package config loads runtime configuration and provides AES-GCM secret encryption with key rotation.
package config

import (
	"fmt"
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
	GatewayID                  string
	HTTPAddr                   string
	AdminAddr                  string
	AdminToken                 string
	WSAddr                     string
	PostgresDSN                string
	RedisAddr                  string
	RedisPassword              string
	RedisDB                    int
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

// LoadFromEnv loads NeoPush configuration from environment variables, failing fast on invalid values.
func LoadFromEnv() (Config, error) {
	env := strings.ToLower(envOrDefault("NEOPUSH_ENV", EnvDevelopment))
	isProd := env == EnvProduction

	nodeID, nodeIDSet, err := envInt64Strict("NEOPUSH_NODE_ID", 1)
	if err != nil {
		return Config{}, err
	}
	redisDB, _, err := envInt64Strict("NEOPUSH_REDIS_DB", 0)
	if err != nil {
		return Config{}, err
	}
	hbInterval, _, err := envDurationStrict("NEOPUSH_HEARTBEAT_INTERVAL", 30*time.Second)
	if err != nil {
		return Config{}, err
	}
	hbTimeout, _, err := envDurationStrict("NEOPUSH_HEARTBEAT_TIMEOUT", 90*time.Second)
	if err != nil {
		return Config{}, err
	}
	inflightTimeout, _, err := envDurationStrict("NEOPUSH_INFLIGHT_TIMEOUT", 5*time.Second)
	if err != nil {
		return Config{}, err
	}
	drainTimeout, _, err := envDurationStrict("NEOPUSH_DRAIN_TIMEOUT", 10*time.Second)
	if err != nil {
		return Config{}, err
	}
	partAhead, _, err := envInt64Strict("NEOPUSH_PARTITION_AHEAD_DAYS", 7)
	if err != nil {
		return Config{}, err
	}
	retentionDays, _, err := envInt64Strict("NEOPUSH_RETENTION_DAYS", 30)
	if err != nil {
		return Config{}, err
	}
	dispConc, _, err := envInt64Strict("NEOPUSH_DISPATCHER_CONCURRENCY", 32)
	if err != nil {
		return Config{}, err
	}
	schedWorkers, _, err := envInt64Strict("NEOPUSH_SCHEDULER_WORKERS", 4)
	if err != nil {
		return Config{}, err
	}
	dryRun, _, err := envBoolStrict("NEOPUSH_DRY_RUN_VENDORS", !isProd)
	if err != nil {
		return Config{}, err
	}
	allowCustomEndpoints, _, err := envBoolStrict("NEOPUSH_ALLOW_CUSTOM_VENDOR_ENDPOINTS", false)
	if err != nil {
		return Config{}, err
	}

	gwIDRaw := strings.TrimSpace(os.Getenv("NEOPUSH_GATEWAY_ID"))
	gwID := gwIDRaw
	if gwID == "" && !isProd {
		gwID = "gw-1"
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
		LogFormat:                  strings.ToLower(envOrDefault("NEOPUSH_LOG_FORMAT", defaultLogFmt)),
		Mode:                       Mode(envOrDefault("NEOPUSH_MODE", string(ModeAll))),
		NodeID:                     nodeID,
		GatewayID:                  gwID,
		HTTPAddr:                   envOrDefault("NEOPUSH_HTTP_ADDR", ":8080"),
		AdminAddr:                  envOrDefault("NEOPUSH_ADMIN_ADDR", "127.0.0.1:9090"),
		AdminToken:                 strings.TrimSpace(os.Getenv("NEOPUSH_ADMIN_TOKEN")),
		WSAddr:                     envOrDefault("NEOPUSH_WS_ADDR", ":8081"),
		PostgresDSN:                strings.TrimSpace(os.Getenv("NEOPUSH_POSTGRES_DSN")),
		RedisAddr:                  strings.TrimSpace(os.Getenv("NEOPUSH_REDIS_ADDR")),
		RedisPassword:              os.Getenv("NEOPUSH_REDIS_PASSWORD"),
		RedisDB:                    int(redisDB),
		MasterKeyVersion:           envOrDefault("NEOPUSH_MASTER_KEY_VERSION", "v1"),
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
		BootstrapAppKey:            envOrDefault("NEOPUSH_BOOTSTRAP_APP_KEY", defaultBootstrapKey),
		BootstrapSecret:            envOrDefault("NEOPUSH_BOOTSTRAP_APP_SECRET", defaultBootstrapSecret),
		PortalOIDCIssuer:           strings.TrimSpace(os.Getenv("NEOPUSH_PORTAL_OIDC_ISSUER")),
		PortalOIDCClientID:         strings.TrimSpace(os.Getenv("NEOPUSH_PORTAL_OIDC_CLIENT_ID")),
		PortalOIDCClientSecret:     strings.TrimSpace(os.Getenv("NEOPUSH_PORTAL_OIDC_CLIENT_SECRET")),
		PortalOIDCRedirectURL:      strings.TrimSpace(os.Getenv("NEOPUSH_PORTAL_OIDC_REDIRECT_URL")),
		TLSCertFile:                strings.TrimSpace(os.Getenv("NEOPUSH_TLS_CERT_FILE")),
		TLSKeyFile:                 strings.TrimSpace(os.Getenv("NEOPUSH_TLS_KEY_FILE")),
	}

	if keysSpec := strings.TrimSpace(os.Getenv("NEOPUSH_MASTER_KEYS")); keysSpec != "" {
		parsed, err := ParseKeySpec(keysSpec)
		if err != nil {
			return Config{}, fmt.Errorf("parse NEOPUSH_MASTER_KEYS: %w", err)
		}
		cfg.MasterKeys = parsed
	} else if single := strings.TrimSpace(os.Getenv("NEOPUSH_MASTER_KEY")); single != "" {
		cfg.MasterKeys[cfg.MasterKeyVersion] = single
	} else if !isProd {
		// Deterministic 32-byte development fallback key; forbidden in production.
		cfg.MasterKeys[cfg.MasterKeyVersion] = devFallbackMasterKey
	}

	if isProd {
		if !nodeIDSet {
			return Config{}, fmt.Errorf("production requires explicit NEOPUSH_NODE_ID")
		}
		if gwIDRaw == "" {
			return Config{}, fmt.Errorf("production requires explicit NEOPUSH_GATEWAY_ID")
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
	if c.NodeID < 0 || c.NodeID > 1023 {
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
		if c.RedisAddr == "" {
			return fmt.Errorf("production requires NEOPUSH_REDIS_ADDR")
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

func envOrDefault(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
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
