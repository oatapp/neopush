package config

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

type tomlDuration time.Duration

func (d *tomlDuration) UnmarshalTOML(v any) error {
	s, ok := v.(string)
	if !ok {
		return fmt.Errorf("duration must be a string (e.g. \"30s\"), got %T", v)
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return fmt.Errorf("duration string must not be empty")
	}
	parsed, err := time.ParseDuration(s)
	if err != nil {
		return fmt.Errorf("parse duration %q: %w", s, err)
	}
	*d = tomlDuration(parsed)
	return nil
}

type tomlNodeID struct {
	id   int64
	auto bool
}

func (n *tomlNodeID) UnmarshalTOML(v any) error {
	switch val := v.(type) {
	case int64:
		n.id = val
		n.auto = false
		return nil
	case string:
		s := strings.TrimSpace(val)
		if s == "" {
			return fmt.Errorf("node_id string must not be empty")
		}
		if strings.EqualFold(s, "auto") {
			n.id = 0
			n.auto = true
			return nil
		}
		parsed, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return fmt.Errorf("parse node_id=%q as int64 or \"auto\": %w", s, err)
		}
		n.id = parsed
		n.auto = false
		return nil
	default:
		return fmt.Errorf("node_id must be an integer or \"auto\", got %T", v)
	}
}

type fileConfig struct {
	Env        *string              `toml:"env"`
	LogFormat  *string              `toml:"log_format"`
	Mode       *string              `toml:"mode"`
	NodeID     *tomlNodeID          `toml:"node_id"`
	GatewayID  *string              `toml:"gateway_id"`
	Server     fileServerConfig     `toml:"server"`
	WS         fileWSConfig         `toml:"ws"`
	Postgres   filePostgresConfig   `toml:"postgres"`
	Redis      fileRedisConfig      `toml:"redis"`
	Bus        fileBusConfig        `toml:"bus"`
	Kafka      fileKafkaConfig      `toml:"kafka"`
	Crypto     fileCryptoConfig     `toml:"crypto"`
	Scheduler  fileSchedulerConfig  `toml:"scheduler"`
	Dispatcher fileDispatcherConfig `toml:"dispatcher"`
	Bootstrap  fileBootstrapConfig  `toml:"bootstrap"`
	Portal     filePortalConfig     `toml:"portal"`
}

type fileServerConfig struct {
	HTTPAddr       *string             `toml:"http_addr"`
	AdminAddr      *string             `toml:"admin_addr"`
	AdminToken     *string             `toml:"admin_token"`
	WSAddr         *string             `toml:"ws_addr"`
	DrainTimeout   *tomlDuration       `toml:"drain_timeout"`
	TrustedProxies *[]string           `toml:"trusted_proxies"`
	TLS            fileServerTLSConfig `toml:"tls"`
	AdminTLS       fileServerTLSConfig `toml:"admin_tls"`
}

type fileServerTLSConfig struct {
	CertFile *string `toml:"cert_file"`
	KeyFile  *string `toml:"key_file"`
}

type fileWSConfig struct {
	AllowedOrigins       *[]string     `toml:"allowed_origins"`
	AuthTimeout          *tomlDuration `toml:"auth_timeout"`
	MaxConnections       *int64        `toml:"max_connections"`
	MaxConnsPerUser      *int64        `toml:"max_conns_per_user"`
	MaxConnsPerIP        *int64        `toml:"max_conns_per_ip"`
	MaxPendingAuth       *int64        `toml:"max_pending_auth"`
	UpgradeRPSPerIP      *float64      `toml:"upgrade_rps_per_ip"`
	MaxAuthFailuresPerIP *int64        `toml:"max_auth_failures_per_ip"`
	AuthBlockDuration    *tomlDuration `toml:"auth_block_duration"`
	MaxFramesPerSec      *float64      `toml:"max_frames_per_sec"`
	HeartbeatInterval    *tomlDuration `toml:"heartbeat_interval"`
	HeartbeatTimeout     *tomlDuration `toml:"heartbeat_timeout"`
	InflightTimeout      *tomlDuration `toml:"inflight_timeout"`
}

type filePostgresConfig struct {
	Host     *string             `toml:"host"`
	Port     *int64              `toml:"port"`
	Username *string             `toml:"username"`
	Password *string             `toml:"password"`
	Database *string             `toml:"database"`
	SSLMode  *string             `toml:"sslmode"`
	TLS      fileClientTLSConfig `toml:"tls"`
	DSN      *string             `toml:"dsn"`
}

type fileRedisConfig struct {
	Addr             *string             `toml:"addr"`
	Addrs            *[]string           `toml:"addrs"`
	MasterName       *string             `toml:"master_name"`
	Username         *string             `toml:"username"`
	Password         *string             `toml:"password"`
	SentinelPassword *string             `toml:"sentinel_password"`
	DB               *int64              `toml:"db"`
	TLS              fileClientTLSConfig `toml:"tls"`
}

type fileClientTLSConfig struct {
	Enabled            *bool   `toml:"enabled"`
	CAFile             *string `toml:"ca_file"`
	InsecureSkipVerify *bool   `toml:"insecure_skip_verify"`
}

type fileBusConfig struct {
	Driver          *string `toml:"driver"`
	MaxPendingLag   *int64  `toml:"max_pending_lag"`
	AnalyticsViaBus *bool   `toml:"analytics_via_bus"`
}

type fileKafkaConfig struct {
	Brokers          *[]string           `toml:"brokers"`
	TopicPrefix      *string             `toml:"topic_prefix"`
	SASLMechanism    *string             `toml:"sasl_mechanism"`
	SASLUsername     *string             `toml:"sasl_username"`
	SASLPassword     *string             `toml:"sasl_password"`
	TLS              fileClientTLSConfig `toml:"tls"`
	Compression      *string             `toml:"compression"`
	AutoCreateTopics *bool               `toml:"auto_create_topics"`
}

type fileCryptoConfig struct {
	MasterKeyVersion *string           `toml:"master_key_version"`
	MasterKey        *string           `toml:"master_key"`
	MasterKeys       map[string]string `toml:"master_keys"`
}

type fileSchedulerConfig struct {
	Workers            *int64 `toml:"workers"`
	PartitionAheadDays *int64 `toml:"partition_ahead_days"`
	RetentionDays      *int64 `toml:"retention_days"`
}

type fileDispatcherConfig struct {
	Concurrency                *int64 `toml:"concurrency"`
	DryRunVendors              *bool  `toml:"dry_run_vendors"`
	AllowCustomVendorEndpoints *bool  `toml:"allow_custom_vendor_endpoints"`
}

type fileBootstrapConfig struct {
	AppKey    *string `toml:"app_key"`
	AppSecret *string `toml:"app_secret"`
}

type filePortalConfig struct {
	OIDC filePortalOIDCConfig `toml:"oidc"`
}

type filePortalOIDCConfig struct {
	Issuer       *string `toml:"issuer"`
	ClientID     *string `toml:"client_id"`
	ClientSecret *string `toml:"client_secret"`
	RedirectURL  *string `toml:"redirect_url"`
}

func decodeTOML(r io.Reader) (*fileConfig, error) {
	var fc fileConfig
	md, err := toml.NewDecoder(r).Decode(&fc)
	if err != nil {
		return nil, fmt.Errorf("parse TOML config: %w", err)
	}
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, 0, len(undecoded))
		for _, k := range undecoded {
			keys = append(keys, k.String())
		}
		return nil, fmt.Errorf("unknown config key(s): %s", strings.Join(keys, ", "))
	}

	if fc.Postgres.DSN != nil && strings.TrimSpace(*fc.Postgres.DSN) != "" && hasActivePostgresSplitTOML(fc.Postgres) {
		return nil, fmt.Errorf("postgres.dsn cannot be combined with split postgres.* fields")
	}
	if fc.Redis.Addr != nil && strings.TrimSpace(*fc.Redis.Addr) != "" &&
		fc.Redis.Addrs != nil && len(trimStringSlice(*fc.Redis.Addrs)) > 0 {
		return nil, fmt.Errorf("redis.addr and redis.addrs cannot both be set")
	}
	if fc.Crypto.MasterKey != nil && strings.TrimSpace(*fc.Crypto.MasterKey) != "" &&
		len(fc.Crypto.MasterKeys) > 0 {
		return nil, fmt.Errorf("crypto.master_key and crypto.master_keys cannot both be set")
	}
	if len(fc.Crypto.MasterKeys) > 0 {
		cleaned := make(map[string]string, len(fc.Crypto.MasterKeys))
		for ver, hexKey := range fc.Crypto.MasterKeys {
			ver = strings.TrimSpace(ver)
			hexKey = strings.TrimSpace(hexKey)
			if ver == "" || hexKey == "" {
				return nil, fmt.Errorf("invalid crypto.master_keys entry %q: version and key must be non-empty", ver)
			}
			if strings.Contains(ver, ":") {
				return nil, fmt.Errorf("crypto.master_keys version %q must not contain ':'", ver)
			}
			if _, exists := cleaned[ver]; exists {
				return nil, fmt.Errorf("duplicate crypto.master_keys version %q", ver)
			}
			cleaned[ver] = hexKey
		}
		fc.Crypto.MasterKeys = cleaned
	}

	return &fc, nil
}

func decodeTOMLFile(path string) (*fileConfig, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("load config file %q: %w", path, err)
	}
	defer f.Close()

	fc, err := decodeTOML(f)
	if err != nil {
		return nil, fmt.Errorf("load config file %q: %w", path, err)
	}
	return fc, nil
}

// LoadPostgresDSN resolves the PostgreSQL DSN from NEOPUSH_POSTGRES_* env vars or
// the [postgres] section of the TOML file at configPath. When configPath is non-empty,
// the file is always decoded and validated so missing files or syntax errors fail fast.
func LoadPostgresDSN(configPath string) (string, error) {
	var fc *fileConfig
	configPath = strings.TrimSpace(configPath)
	if configPath != "" {
		var err error
		fc, err = decodeTOMLFile(configPath)
		if err != nil {
			return "", err
		}
	}
	pg, err := resolvePostgresConfig(fc)
	if err != nil {
		return "", err
	}
	if err := pg.validate(false); err != nil {
		return "", err
	}
	return pg.effectiveDSN(), nil
}

func hasActivePostgresSplitTOML(pg filePostgresConfig) bool {
	if pg.Host != nil && strings.TrimSpace(*pg.Host) != "" {
		return true
	}
	if pg.Port != nil && *pg.Port != 5432 {
		return true
	}
	if pg.Username != nil && strings.TrimSpace(*pg.Username) != "" {
		return true
	}
	if pg.Password != nil && *pg.Password != "" {
		return true
	}
	if pg.Database != nil && strings.TrimSpace(*pg.Database) != "" {
		return true
	}
	if pg.SSLMode != nil && strings.TrimSpace(*pg.SSLMode) != "" {
		return true
	}
	if pg.TLS.Enabled != nil && *pg.TLS.Enabled {
		return true
	}
	if pg.TLS.CAFile != nil && strings.TrimSpace(*pg.TLS.CAFile) != "" {
		return true
	}
	if pg.TLS.InsecureSkipVerify != nil && *pg.TLS.InsecureSkipVerify {
		return true
	}
	return false
}

func trimStringSlice(in []string) []string {
	var out []string
	for _, s := range in {
		if v := strings.TrimSpace(s); v != "" {
			out = append(out, v)
		}
	}
	return out
}
