package config

import (
	"bytes"
	"errors"
	"strings"
	"testing"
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
