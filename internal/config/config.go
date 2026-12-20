// Package config loads runtime configuration and provides AES-GCM secret encryption with key rotation.
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Mode selects which NeoPush service roles run in the current process.
type Mode string

const (
	// ModeAll runs API, gateway, logic, dispatcher, and scheduler in a single binary.
	ModeAll Mode = "all"
	// ModeGateway runs only the WebSocket/TCP long-connection gateway.
	ModeGateway Mode = "gateway"
	// ModeLogic runs only the push logic engine and REST API server.
	ModeLogic Mode = "logic"
	// ModeDispatcher runs only the offline vendor dispatcher workers.
	ModeDispatcher Mode = "dispatcher"
	// ModeScheduler runs only the scheduled push, retry, and partition maintenance workers.
	ModeScheduler Mode = "scheduler"
)

// Config holds process-wide NeoPush configuration parsed from environment variables and flags.
type Config struct {
	Mode              Mode
	NodeID            int64
	GatewayID         string
	HTTPAddr          string
	WSAddr            string
	PostgresDSN       string
	RedisAddr         string
	RedisPassword     string
	RedisDB           int
	MasterKeyVersion  string
	MasterKeys        map[string]string
	HeartbeatInterval time.Duration
	HeartbeatTimeout  time.Duration
	InflightTimeout   time.Duration
	DrainTimeout      time.Duration
	PartitionAhead    int
	RetentionDays     int
	DryRunVendors     bool
	BootstrapAppKey   string
	BootstrapSecret   string
	TLSCertFile       string
	TLSKeyFile        string
}

// LoadFromEnv loads NeoPush configuration from environment variables with safe development defaults.
func LoadFromEnv() (Config, error) {
	cfg := Config{
		Mode:              Mode(envOrDefault("NEOPUSH_MODE", string(ModeAll))),
		NodeID:            envInt64("NEOPUSH_NODE_ID", 1),
		GatewayID:         envOrDefault("NEOPUSH_GATEWAY_ID", "gw-1"),
		HTTPAddr:          envOrDefault("NEOPUSH_HTTP_ADDR", ":8080"),
		WSAddr:            envOrDefault("NEOPUSH_WS_ADDR", ":8081"),
		PostgresDSN:       os.Getenv("NEOPUSH_POSTGRES_DSN"),
		RedisAddr:         os.Getenv("NEOPUSH_REDIS_ADDR"),
		RedisPassword:     os.Getenv("NEOPUSH_REDIS_PASSWORD"),
		RedisDB:           int(envInt64("NEOPUSH_REDIS_DB", 0)),
		MasterKeyVersion:  envOrDefault("NEOPUSH_MASTER_KEY_VERSION", "v1"),
		MasterKeys:        make(map[string]string),
		HeartbeatInterval: envDuration("NEOPUSH_HEARTBEAT_INTERVAL", 30*time.Second),
		HeartbeatTimeout:  envDuration("NEOPUSH_HEARTBEAT_TIMEOUT", 90*time.Second),
		InflightTimeout:   envDuration("NEOPUSH_INFLIGHT_TIMEOUT", 5*time.Second),
		DrainTimeout:      envDuration("NEOPUSH_DRAIN_TIMEOUT", 10*time.Second),
		PartitionAhead:    int(envInt64("NEOPUSH_PARTITION_AHEAD_DAYS", 7)),
		RetentionDays:     int(envInt64("NEOPUSH_RETENTION_DAYS", 30)),
		DryRunVendors:     envBool("NEOPUSH_DRY_RUN_VENDORS", true),
		BootstrapAppKey:   envOrDefault("NEOPUSH_BOOTSTRAP_APP_KEY", "demo_app_key"),
		BootstrapSecret:   envOrDefault("NEOPUSH_BOOTSTRAP_APP_SECRET", "demo_app_secret_change_me_32bytes"),
		TLSCertFile:       os.Getenv("NEOPUSH_TLS_CERT_FILE"),
		TLSKeyFile:        os.Getenv("NEOPUSH_TLS_KEY_FILE"),
	}

	if keysSpec := strings.TrimSpace(os.Getenv("NEOPUSH_MASTER_KEYS")); keysSpec != "" {
		parsed, err := ParseKeySpec(keysSpec)
		if err != nil {
			return Config{}, fmt.Errorf("parse NEOPUSH_MASTER_KEYS: %w", err)
		}
		cfg.MasterKeys = parsed
	} else if single := strings.TrimSpace(os.Getenv("NEOPUSH_MASTER_KEY")); single != "" {
		cfg.MasterKeys[cfg.MasterKeyVersion] = single
	} else {
		// Deterministic 32-byte development fallback key; production deployments must set NEOPUSH_MASTER_KEY(S).
		cfg.MasterKeys[cfg.MasterKeyVersion] = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	}

	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Validate verifies that the configuration values are well-formed.
func (c Config) Validate() error {
	switch c.Mode {
	case ModeAll, ModeGateway, ModeLogic, ModeDispatcher, ModeScheduler:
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
	if _, ok := c.MasterKeys[c.MasterKeyVersion]; !ok {
		return fmt.Errorf("active master key version %q not found in master keys", c.MasterKeyVersion)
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

func envInt64(key string, def int64) int64 {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return def
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return def
	}
	return v
}

func envDuration(key string, def time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return def
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		return def
	}
	return d
}

func envBool(key string, def bool) bool {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return def
	}
	b, err := strconv.ParseBool(raw)
	if err != nil {
		return def
	}
	return b
}
