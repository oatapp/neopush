package config

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestKeyRingEncryptDecryptAndRotation(t *testing.T) {
	t.Parallel()

	keyV1 := strings.Repeat("a1", 32)
	keyV2 := strings.Repeat("b2", 32)

	ringV1, err := NewKeyRing("v1", map[string]string{"v1": keyV1})
	if err != nil {
		t.Fatalf("NewKeyRing v1 failed: %v", err)
	}

	secret := []byte("super-secret-apns-p8-key")
	ct1, err := ringV1.Encrypt(secret)
	if err != nil {
		t.Fatalf("Encrypt failed: %v", err)
	}
	if !bytes.HasPrefix(ct1, []byte("v1:")) {
		t.Fatalf("expected v1: prefix, got %q", ct1[:min(4, len(ct1))])
	}

	got, err := ringV1.Decrypt(ct1)
	if err != nil {
		t.Fatalf("Decrypt failed: %v", err)
	}
	if !bytes.Equal(got, secret) {
		t.Fatalf("plaintext mismatch: got %q want %q", got, secret)
	}

	// Rotate to v2 while retaining v1 for decryption.
	ringV2, err := NewKeyRing("v2", map[string]string{"v1": keyV1, "v2": keyV2})
	if err != nil {
		t.Fatalf("NewKeyRing v2 failed: %v", err)
	}
	needRot, err := ringV2.NeedsRotation(ct1)
	if err != nil || !needRot {
		t.Fatalf("NeedsRotation = (%v, %v), want (true, nil)", needRot, err)
	}

	ct2, err := ringV2.ReEncrypt(ct1)
	if err != nil {
		t.Fatalf("ReEncrypt failed: %v", err)
	}
	if !bytes.HasPrefix(ct2, []byte("v2:")) {
		t.Fatalf("expected v2: prefix after rotation")
	}
	got2, err := ringV2.Decrypt(ct2)
	if err != nil || !bytes.Equal(got2, secret) {
		t.Fatalf("Decrypt after rotation = (%q, %v), want (%q, nil)", got2, err, secret)
	}

	// Tampered ciphertext must fail authentication.
	tampered := append([]byte(nil), ct2...)
	tampered[len(tampered)-1] ^= 0xFF
	if _, err := ringV2.Decrypt(tampered); !errors.Is(err, ErrDecryptFailed) {
		t.Fatalf("tampered decrypt error = %v, want ErrDecryptFailed", err)
	}

	// Unknown version must fail with ErrUnknownKeyVersion.
	if _, err := ringV1.Decrypt(ct2); !errors.Is(err, ErrUnknownKeyVersion) {
		t.Fatalf("unknown version decrypt error = %v, want ErrUnknownKeyVersion", err)
	}
}

func TestConfigLoadAndParseKeySpec(t *testing.T) {
	t.Setenv("NEOPUSH_MODE", "all")
	t.Setenv("NEOPUSH_NODE_ID", "7")
	t.Setenv("NEOPUSH_MASTER_KEY_VERSION", "v2")
	t.Setenv("NEOPUSH_MASTER_KEYS", "v1="+strings.Repeat("11", 32)+",v2="+strings.Repeat("22", 32))

	cfg, err := LoadFromEnv()
	if err != nil {
		t.Fatalf("LoadFromEnv failed: %v", err)
	}
	if cfg.NodeID != 7 || cfg.MasterKeyVersion != "v2" || len(cfg.MasterKeys) != 2 {
		t.Fatalf("unexpected config: %+v", cfg)
	}

	ring, err := NewKeyRing(cfg.MasterKeyVersion, cfg.MasterKeys)
	if err != nil {
		t.Fatalf("NewKeyRing from config failed: %v", err)
	}
	if ring.ActiveVersion() != "v2" {
		t.Fatalf("ActiveVersion = %q, want v2", ring.ActiveVersion())
	}
}

func TestConfigProductionGuardsAndStrictParsing(t *testing.T) {
	t.Run("malformed env fails fast", func(t *testing.T) {
		t.Setenv("NEOPUSH_NODE_ID", "not-a-number")
		if _, err := LoadFromEnv(); err == nil {
			t.Fatalf("expected parse error for malformed NEOPUSH_NODE_ID")
		}
	})

	t.Run("production rejects missing required settings", func(t *testing.T) {
		t.Setenv("NEOPUSH_ENV", "production")
		if _, err := LoadFromEnv(); err == nil {
			t.Fatalf("expected production config without required vars to fail")
		}
	})

	t.Run("production rejects dev fallback master key", func(t *testing.T) {
		t.Setenv("NEOPUSH_ENV", "production")
		t.Setenv("NEOPUSH_NODE_ID", "2")
		t.Setenv("NEOPUSH_GATEWAY_ID", "gw-prod-2")
		t.Setenv("NEOPUSH_POSTGRES_DSN", "postgres://user:pass@pg:5432/neopush")
		t.Setenv("NEOPUSH_REDIS_ADDR", "redis:6379")
		t.Setenv("NEOPUSH_MASTER_KEY", devFallbackMasterKey)
		if _, err := LoadFromEnv(); err == nil {
			t.Fatalf("expected production to reject dev fallback master key")
		}
	})

	t.Run("production accepts full explicit config", func(t *testing.T) {
		t.Setenv("NEOPUSH_ENV", "production")
		t.Setenv("NEOPUSH_NODE_ID", "2")
		t.Setenv("NEOPUSH_GATEWAY_ID", "gw-prod-2")
		t.Setenv("NEOPUSH_POSTGRES_DSN", "postgres://user:pass@pg:5432/neopush")
		t.Setenv("NEOPUSH_REDIS_ADDR", "redis:6379")
		t.Setenv("NEOPUSH_MASTER_KEY", strings.Repeat("ab", 32))
		cfg, err := LoadFromEnv()
		if err != nil {
			t.Fatalf("expected valid production config, got %v", err)
		}
		if cfg.DryRunVendors {
			t.Fatalf("production DryRunVendors must default to false")
		}
		if cfg.BootstrapAppKey != "" || cfg.BootstrapSecret != "" {
			t.Fatalf("production must not set bootstrap demo credentials")
		}
	})

	t.Run("auto node id and kafka bus validation", func(t *testing.T) {
		t.Setenv("NEOPUSH_ENV", "production")
		t.Setenv("NEOPUSH_NODE_ID", "auto")
		t.Setenv("NEOPUSH_GATEWAY_ID", "gw-prod-auto")
		t.Setenv("NEOPUSH_POSTGRES_DSN", "postgres://user:pass@pg:5432/neopush?sslmode=verify-full")
		t.Setenv("NEOPUSH_REDIS_ADDR", "r1:6379,r2:6379")
		t.Setenv("NEOPUSH_REDIS_MASTER_NAME", "mymaster")
		t.Setenv("NEOPUSH_REDIS_TLS_ENABLED", "true")
		t.Setenv("NEOPUSH_MASTER_KEY", strings.Repeat("cd", 32))
		t.Setenv("NEOPUSH_KAFKA_BROKERS", "k1:9092, k2:9092")
		t.Setenv("NEOPUSH_KAFKA_SASL_MECHANISM", "scram-sha-256")
		t.Setenv("NEOPUSH_KAFKA_SASL_USERNAME", "neopush")
		t.Setenv("NEOPUSH_KAFKA_SASL_PASSWORD", "secret")
		t.Setenv("NEOPUSH_WS_ALLOWED_ORIGINS", "https://app.example.com, https://admin.example.com")
		cfg, err := LoadFromEnv()
		if err != nil {
			t.Fatalf("expected valid auto-node/kafka config, got %v", err)
		}
		if !cfg.NodeIDAuto {
			t.Fatalf("expected NodeIDAuto=true")
		}
		if got := cfg.EffectiveBusDriver(); got != "kafka" {
			t.Fatalf("EffectiveBusDriver = %q, want kafka", got)
		}
		if !cfg.AnalyticsViaBus {
			t.Fatalf("expected AnalyticsViaBus=true by default for kafka")
		}
		if len(cfg.RedisAddrs()) != 2 || len(cfg.KafkaBrokers) != 2 || len(cfg.WSAllowedOrigins) != 2 {
			t.Fatalf("expected 2 entries each for redis/kafka/origins")
		}
	})

	t.Run("production rejects static admin token and insecure tls", func(t *testing.T) {
		t.Setenv("NEOPUSH_ENV", "production")
		t.Setenv("NEOPUSH_NODE_ID", "2")
		t.Setenv("NEOPUSH_GATEWAY_ID", "gw-prod-2")
		t.Setenv("NEOPUSH_POSTGRES_DSN", "postgres://user:pass@pg:5432/neopush")
		t.Setenv("NEOPUSH_REDIS_ADDR", "redis:6379")
		t.Setenv("NEOPUSH_MASTER_KEY", strings.Repeat("ab", 32))

		t.Setenv("NEOPUSH_ADMIN_TOKEN", "static-secret")
		if _, err := LoadFromEnv(); err == nil {
			t.Fatalf("expected production to reject NEOPUSH_ADMIN_TOKEN")
		}
		t.Setenv("NEOPUSH_ADMIN_TOKEN", "")

		t.Setenv("NEOPUSH_REDIS_TLS_INSECURE_SKIP_VERIFY", "true")
		if _, err := LoadFromEnv(); err == nil {
			t.Fatalf("expected production to reject NEOPUSH_REDIS_TLS_INSECURE_SKIP_VERIFY")
		}
		t.Setenv("NEOPUSH_REDIS_TLS_INSECURE_SKIP_VERIFY", "false")

		t.Setenv("NEOPUSH_KAFKA_TLS_INSECURE_SKIP_VERIFY", "true")
		if _, err := LoadFromEnv(); err == nil {
			t.Fatalf("expected production to reject NEOPUSH_KAFKA_TLS_INSECURE_SKIP_VERIFY")
		}
		t.Setenv("NEOPUSH_KAFKA_TLS_INSECURE_SKIP_VERIFY", "false")

		t.Setenv("NEOPUSH_BUS_DRIVER", "memory")
		if _, err := LoadFromEnv(); err == nil {
			t.Fatalf("expected production to reject memory bus driver")
		}
		t.Setenv("NEOPUSH_BUS_DRIVER", "kafka")
		if _, err := LoadFromEnv(); err == nil {
			t.Fatalf("expected kafka driver without brokers to fail")
		}
	})
}

func TestBuildTLSConfig(t *testing.T) {
	t.Parallel()
	cfg, err := BuildTLSConfig("", false)
	if err != nil {
		t.Fatalf("BuildTLSConfig default failed: %v", err)
	}
	if cfg.MinVersion == 0 || cfg.InsecureSkipVerify {
		t.Fatalf("unexpected TLS config: %+v", cfg)
	}
	if _, err := BuildTLSConfig("/nonexistent/ca.pem", false); err == nil {
		t.Fatalf("expected error for missing CA file")
	}
}

func TestConfigLoadFromTOMLFull(t *testing.T) {
	t.Parallel()

	keyV1 := strings.Repeat("11", 32)
	keyV2 := strings.Repeat("22", 32)
	tomlSrc := `
env = "production"
log_format = "json"
mode = "logic"
node_id = "auto"
gateway_id = "gw-toml-1"

[server]
http_addr = ":18080"
admin_addr = "127.0.0.1:19090"
ws_addr = ":18081"
drain_timeout = "25s"

[server.tls]
cert_file = "/etc/tls/cert.pem"
key_file = "/etc/tls/key.pem"

[ws]
allowed_origins = [" https://a.example.com ", "https://b.example.com", ""]
auth_timeout = "8s"
max_connections = 50000
max_conns_per_user = 8
max_pending_auth = 512
upgrade_rps_per_ip = 35.5
heartbeat_interval = "20s"
heartbeat_timeout = "60s"
inflight_timeout = "7s"

[postgres]
dsn = "postgres://user:pass@pg.internal:5432/neopush?sslmode=verify-full"

[redis]
addrs = ["r1:6379", " r2:6379 "]
master_name = "mymaster"
username = "redis-user"
password = "  redis pass  "
sentinel_password = "  sent pass "
db = 2

[redis.tls]
enabled = true
ca_file = "/etc/tls/redis-ca.pem"
insecure_skip_verify = false

[bus]
driver = "kafka"
max_pending_lag = 123456
analytics_via_bus = false

[kafka]
brokers = ["k1:9092", "k2:9092"]
topic_prefix = "npprod"
sasl_mechanism = "SCRAM-SHA-256"
sasl_username = "kafka-user"
sasl_password = " kafka-pass "
compression = "lz4"
auto_create_topics = false

[kafka.tls]
enabled = true
ca_file = "/etc/tls/kafka-ca.pem"
insecure_skip_verify = false

[crypto]
master_key_version = "v2"

[crypto.master_keys]
v1 = "` + keyV1 + `"
v2 = "` + keyV2 + `"

[scheduler]
workers = 6
partition_ahead_days = 10
retention_days = 45

[dispatcher]
concurrency = 64
dry_run_vendors = false
allow_custom_vendor_endpoints = false

[bootstrap]
app_key = ""
app_secret = ""

[portal.oidc]
issuer = "https://idp.example.com"
client_id = "neopush-portal"
client_secret = "oidc-secret"
redirect_url = "https://push.example.com/portal/v1/auth/callback"
`

	cfg, err := LoadFromReader(strings.NewReader(tomlSrc))
	if err != nil {
		t.Fatalf("LoadFromReader failed: %v", err)
	}
	if cfg.Env != EnvProduction || cfg.LogFormat != "json" || cfg.Mode != ModeLogic {
		t.Fatalf("unexpected core fields: env=%q log=%q mode=%q", cfg.Env, cfg.LogFormat, cfg.Mode)
	}
	if !cfg.NodeIDAuto || cfg.NodeID != 0 || cfg.GatewayID != "gw-toml-1" {
		t.Fatalf("unexpected node/gateway: auto=%v id=%d gw=%q", cfg.NodeIDAuto, cfg.NodeID, cfg.GatewayID)
	}
	if cfg.HTTPAddr != ":18080" || cfg.AdminAddr != "127.0.0.1:19090" || cfg.WSAddr != ":18081" || cfg.DrainTimeout != 25*time.Second {
		t.Fatalf("unexpected server config: %+v", cfg)
	}
	if cfg.TLSCertFile != "/etc/tls/cert.pem" || cfg.TLSKeyFile != "/etc/tls/key.pem" {
		t.Fatalf("unexpected server tls config: cert=%q key=%q", cfg.TLSCertFile, cfg.TLSKeyFile)
	}
	if want := []string{"https://a.example.com", "https://b.example.com"}; !reflect.DeepEqual(cfg.WSAllowedOrigins, want) {
		t.Fatalf("WSAllowedOrigins = %v, want %v", cfg.WSAllowedOrigins, want)
	}
	if cfg.WSAuthTimeout != 8*time.Second || cfg.WSMaxConnections != 50000 || cfg.WSMaxConnsPerUser != 8 ||
		cfg.WSMaxPendingAuth != 512 || cfg.WSUpgradeRPSPerIP != 35.5 ||
		cfg.HeartbeatInterval != 20*time.Second || cfg.HeartbeatTimeout != 60*time.Second || cfg.InflightTimeout != 7*time.Second {
		t.Fatalf("unexpected ws config: %+v", cfg)
	}
	if cfg.PostgresDSN != "postgres://user:pass@pg.internal:5432/neopush?sslmode=verify-full" {
		t.Fatalf("unexpected PostgresDSN: %q", cfg.PostgresDSN)
	}
	if want := []string{"r1:6379", "r2:6379"}; !reflect.DeepEqual(cfg.RedisAddrs(), want) {
		t.Fatalf("RedisAddrs = %v, want %v", cfg.RedisAddrs(), want)
	}
	if cfg.RedisMasterName != "mymaster" || cfg.RedisUsername != "redis-user" ||
		cfg.RedisPassword != "  redis pass  " || cfg.RedisSentinelPassword != "  sent pass " ||
		cfg.RedisDB != 2 || !cfg.RedisTLSEnabled || cfg.RedisTLSCAFile != "/etc/tls/redis-ca.pem" {
		t.Fatalf("unexpected redis config: %+v", cfg)
	}
	if cfg.BusDriver != "kafka" || cfg.BusMaxPendingLag != 123456 || cfg.AnalyticsViaBus {
		t.Fatalf("unexpected bus config: driver=%q lag=%d analytics=%v", cfg.BusDriver, cfg.BusMaxPendingLag, cfg.AnalyticsViaBus)
	}
	if want := []string{"k1:9092", "k2:9092"}; !reflect.DeepEqual(cfg.KafkaBrokers, want) {
		t.Fatalf("KafkaBrokers = %v, want %v", cfg.KafkaBrokers, want)
	}
	if cfg.KafkaTopicPrefix != "npprod" || cfg.KafkaSASLMechanism != "scram-sha-256" ||
		cfg.KafkaSASLUsername != "kafka-user" || cfg.KafkaSASLPassword != " kafka-pass " ||
		cfg.KafkaCompression != "lz4" || cfg.KafkaAutoCreateTopics ||
		!cfg.KafkaTLSEnabled || cfg.KafkaTLSCAFile != "/etc/tls/kafka-ca.pem" {
		t.Fatalf("unexpected kafka config: %+v", cfg)
	}
	if cfg.MasterKeyVersion != "v2" || cfg.MasterKeys["v1"] != keyV1 || cfg.MasterKeys["v2"] != keyV2 {
		t.Fatalf("unexpected crypto config: ver=%q keys=%v", cfg.MasterKeyVersion, cfg.MasterKeys)
	}
	if cfg.SchedulerWorkers != 6 || cfg.PartitionAhead != 10 || cfg.RetentionDays != 45 {
		t.Fatalf("unexpected scheduler config: workers=%d ahead=%d ret=%d", cfg.SchedulerWorkers, cfg.PartitionAhead, cfg.RetentionDays)
	}
	if cfg.DispatcherConcurrency != 64 || cfg.DryRunVendors || cfg.AllowCustomVendorEndpoints {
		t.Fatalf("unexpected dispatcher config: conc=%d dry=%v custom=%v", cfg.DispatcherConcurrency, cfg.DryRunVendors, cfg.AllowCustomVendorEndpoints)
	}
	if cfg.BootstrapAppKey != "" || cfg.BootstrapSecret != "" {
		t.Fatalf("unexpected bootstrap config: key=%q secret=%q", cfg.BootstrapAppKey, cfg.BootstrapSecret)
	}
	if cfg.PortalOIDCIssuer != "https://idp.example.com" || cfg.PortalOIDCClientID != "neopush-portal" ||
		cfg.PortalOIDCClientSecret != "oidc-secret" || cfg.PortalOIDCRedirectURL != "https://push.example.com/portal/v1/auth/callback" {
		t.Fatalf("unexpected portal oidc config: %+v", cfg)
	}
}

func TestConfigTOMLZeroFalseEmptyAndPrecedence(t *testing.T) {
	t.Run("explicit zero false and empty values in TOML are preserved", func(t *testing.T) {
		tomlSrc := `
env = "development"
node_id = 0

[server]
admin_addr = ""

[dispatcher]
dry_run_vendors = false

[bootstrap]
app_key = ""
app_secret = ""

[bus]
driver = "kafka"
analytics_via_bus = false

[kafka]
brokers = ["k1:9092"]
`
		cfg, err := LoadFromReader(strings.NewReader(tomlSrc))
		if err != nil {
			t.Fatalf("LoadFromReader failed: %v", err)
		}
		if cfg.NodeID != 0 || cfg.NodeIDAuto {
			t.Fatalf("expected node_id=0 auto=false, got id=%d auto=%v", cfg.NodeID, cfg.NodeIDAuto)
		}
		if cfg.AdminAddr != "" {
			t.Fatalf("expected explicit empty admin_addr, got %q", cfg.AdminAddr)
		}
		if cfg.DryRunVendors {
			t.Fatalf("expected explicit dry_run_vendors=false in dev")
		}
		if cfg.BootstrapAppKey != "" || cfg.BootstrapSecret != "" {
			t.Fatalf("expected explicit empty bootstrap credentials, got %q/%q", cfg.BootstrapAppKey, cfg.BootstrapSecret)
		}
		if cfg.AnalyticsViaBus {
			t.Fatalf("expected explicit analytics_via_bus=false even for kafka")
		}
	})

	t.Run("numeric node_id=0 satisfies production explicit requirement", func(t *testing.T) {
		tomlSrc := `
env = "production"
node_id = 0
gateway_id = "gw-0"

[postgres]
dsn = "postgres://u:p@pg:5432/neopush"

[redis]
addr = "redis:6379"

[crypto]
master_key = "` + strings.Repeat("aa", 32) + `"
`
		cfg, err := LoadFromReader(strings.NewReader(tomlSrc))
		if err != nil {
			t.Fatalf("LoadFromReader failed: %v", err)
		}
		if cfg.NodeID != 0 || cfg.NodeIDAuto {
			t.Fatalf("expected node_id=0 auto=false, got id=%d auto=%v", cfg.NodeID, cfg.NodeIDAuto)
		}
	})

	t.Run("env vars override TOML values", func(t *testing.T) {
		tomlSrc := `
env = "development"
mode = "all"
node_id = "auto"
gateway_id = "gw-toml"

[server]
http_addr = ":8080"

[redis]
addrs = ["r1:6379", "r2:6379"]

[crypto]
master_key = "` + strings.Repeat("11", 32) + `"
`
		envKey := strings.Repeat("ef", 32)
		t.Setenv("NEOPUSH_ENV", "production")
		t.Setenv("NEOPUSH_NODE_ID", "9")
		t.Setenv("NEOPUSH_POSTGRES_DSN", "postgres://u:p@env-pg:5432/neopush")
		t.Setenv("NEOPUSH_REDIS_ADDR", "env-redis:6379")
		t.Setenv("NEOPUSH_MASTER_KEY", envKey)
		t.Setenv("NEOPUSH_HTTP_ADDR", ":9999")

		cfg, err := LoadFromReader(strings.NewReader(tomlSrc))
		if err != nil {
			t.Fatalf("LoadFromReader failed: %v", err)
		}
		if cfg.Env != EnvProduction || cfg.NodeIDAuto || cfg.NodeID != 9 || cfg.HTTPAddr != ":9999" {
			t.Fatalf("unexpected overridden config: env=%q auto=%v id=%d http=%q", cfg.Env, cfg.NodeIDAuto, cfg.NodeID, cfg.HTTPAddr)
		}
		if cfg.RedisAddr != "env-redis:6379" || cfg.MasterKeys["v1"] != envKey {
			t.Fatalf("expected env redis/master_key override, got redis=%q key=%q", cfg.RedisAddr, cfg.MasterKeys["v1"])
		}
	})

	t.Run("env NEOPUSH_NODE_ID=auto overrides numeric TOML node_id", func(t *testing.T) {
		tomlSrc := `node_id = 5`
		t.Setenv("NEOPUSH_NODE_ID", "auto")
		cfg, err := LoadFromReader(strings.NewReader(tomlSrc))
		if err != nil {
			t.Fatalf("LoadFromReader failed: %v", err)
		}
		if !cfg.NodeIDAuto || cfg.NodeID != 0 {
			t.Fatalf("expected auto=true id=0, got auto=%v id=%d", cfg.NodeIDAuto, cfg.NodeID)
		}
	})

	t.Run("env NEOPUSH_MASTER_KEYS overrides TOML crypto.master_keys", func(t *testing.T) {
		tomlSrc := `
[crypto]
master_key_version = "v2"

[crypto.master_keys]
v2 = "` + strings.Repeat("11", 32) + `"
`
		envV2 := strings.Repeat("99", 32)
		t.Setenv("NEOPUSH_MASTER_KEYS", "v2="+envV2)
		cfg, err := LoadFromReader(strings.NewReader(tomlSrc))
		if err != nil {
			t.Fatalf("LoadFromReader failed: %v", err)
		}
		if cfg.MasterKeys["v2"] != envV2 || len(cfg.MasterKeys) != 1 {
			t.Fatalf("unexpected MasterKeys: %v", cfg.MasterKeys)
		}
	})
}

func TestConfigTOMLStrictErrorsAndProductionGuards(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		toml string
	}{
		{
			name: "unknown top-level key",
			toml: `bogus_key = "nope"`,
		},
		{
			name: "unknown nested key",
			toml: "[server]\nhtp_addr = \":8080\"\n",
		},
		{
			name: "bare integer duration",
			toml: "[ws]\nheartbeat_interval = 30\n",
		},
		{
			name: "empty duration string",
			toml: "[ws]\nheartbeat_interval = \"\"\n",
		},
		{
			name: "invalid duration string",
			toml: "[ws]\nheartbeat_interval = \"forever\"\n",
		},
		{
			name: "invalid node_id bool",
			toml: `node_id = true`,
		},
		{
			name: "invalid node_id float",
			toml: `node_id = 1.5`,
		},
		{
			name: "invalid node_id string",
			toml: `node_id = "abc"`,
		},
		{
			name: "redis addr and addrs both set",
			toml: "[redis]\naddr = \"r1:6379\"\naddrs = [\"r2:6379\"]\n",
		},
		{
			name: "crypto master_key and master_keys both set",
			toml: "[crypto]\nmaster_key = \"" + strings.Repeat("11", 32) + "\"\n[crypto.master_keys]\nv1 = \"" + strings.Repeat("22", 32) + "\"\n",
		},
		{
			name: "crypto master_keys version contains colon",
			toml: "[crypto.master_keys]\n\"v1:bad\" = \"" + strings.Repeat("11", 32) + "\"\n",
		},
		{
			name: "explicit empty mode rejected",
			toml: `mode = ""`,
		},
		{
			name: "production missing node_id",
			toml: `
env = "production"
gateway_id = "gw-1"
[postgres]
dsn = "postgres://u:p@pg:5432/neopush"
[redis]
addr = "redis:6379"
[crypto]
master_key = "` + strings.Repeat("ab", 32) + `"
`,
		},
		{
			name: "production missing gateway_id",
			toml: `
env = "production"
node_id = 1
[postgres]
dsn = "postgres://u:p@pg:5432/neopush"
[redis]
addr = "redis:6379"
[crypto]
master_key = "` + strings.Repeat("ab", 32) + `"
`,
		},
		{
			name: "production rejects dev fallback key",
			toml: `
env = "production"
node_id = 1
gateway_id = "gw-1"
[postgres]
dsn = "postgres://u:p@pg:5432/neopush"
[redis]
addr = "redis:6379"
`,
		},
		{
			name: "production rejects dry_run_vendors=true",
			toml: `
env = "production"
node_id = 1
gateway_id = "gw-1"
[postgres]
dsn = "postgres://u:p@pg:5432/neopush"
[redis]
addr = "redis:6379"
[crypto]
master_key = "` + strings.Repeat("ab", 32) + `"
[dispatcher]
dry_run_vendors = true
`,
		},
		{
			name: "production rejects memory bus",
			toml: `
env = "production"
node_id = 1
gateway_id = "gw-1"
[postgres]
dsn = "postgres://u:p@pg:5432/neopush"
[redis]
addr = "redis:6379"
[bus]
driver = "memory"
[crypto]
master_key = "` + strings.Repeat("ab", 32) + `"
`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := LoadFromReader(strings.NewReader(tc.toml)); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}

	t.Run("missing config file", func(t *testing.T) {
		t.Parallel()
		if _, err := LoadFromFile(filepath.Join(t.TempDir(), "missing.toml")); err == nil {
			t.Fatalf("expected error for missing config file")
		}
	})
}

func TestLoadPostgresDSN(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "neopush.toml")
	if err := os.WriteFile(cfgPath, []byte("[postgres]\ndsn = \"postgres://from-file/db\"\n"), 0o600); err != nil {
		t.Fatalf("write config file: %v", err)
	}

	t.Run("reads from TOML when env unset", func(t *testing.T) {
		t.Setenv("NEOPUSH_POSTGRES_DSN", "")
		got, err := LoadPostgresDSN(cfgPath)
		if err != nil {
			t.Fatalf("LoadPostgresDSN failed: %v", err)
		}
		if got != "postgres://from-file/db" {
			t.Fatalf("got %q, want postgres://from-file/db", got)
		}
	})

	t.Run("env overrides TOML", func(t *testing.T) {
		t.Setenv("NEOPUSH_POSTGRES_DSN", "postgres://from-env/db")
		got, err := LoadPostgresDSN(cfgPath)
		if err != nil {
			t.Fatalf("LoadPostgresDSN failed: %v", err)
		}
		if got != "postgres://from-env/db" {
			t.Fatalf("got %q, want postgres://from-env/db", got)
		}
	})

	t.Run("missing TOML fails fast even when env set", func(t *testing.T) {
		t.Setenv("NEOPUSH_POSTGRES_DSN", "postgres://from-env/db")
		if _, err := LoadPostgresDSN(filepath.Join(dir, "missing.toml")); err == nil {
			t.Fatalf("expected error for missing TOML file")
		}
	})
}

func TestExampleTOMLConfigIsValid(t *testing.T) {
	t.Parallel()
	cfg, err := LoadFromFile(filepath.Join("..", "..", "deploy", "neopush.example.toml"))
	if err != nil {
		t.Fatalf("deploy/neopush.example.toml failed to load: %v", err)
	}
	if cfg.Env != EnvDevelopment || cfg.Mode != ModeAll {
		t.Fatalf("unexpected example config: env=%q mode=%q", cfg.Env, cfg.Mode)
	}
}
