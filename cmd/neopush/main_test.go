package main

import (
	"errors"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/oatapp/neopush/internal/config"
)

func TestLoadServerConfigPrecedence(t *testing.T) {
	dir := t.TempDir()
	envCfg := filepath.Join(dir, "env.toml")
	flagCfg := filepath.Join(dir, "flag.toml")

	if err := os.WriteFile(envCfg, []byte(`
mode = "gateway"
[server]
http_addr = ":7001"
admin_addr = "127.0.0.1:7002"
`), 0o600); err != nil {
		t.Fatalf("write envCfg: %v", err)
	}
	if err := os.WriteFile(flagCfg, []byte(`
mode = "logic"
[server]
http_addr = ":8001"
admin_addr = "127.0.0.1:8002"
`), 0o600); err != nil {
		t.Fatalf("write flagCfg: %v", err)
	}

	t.Run("NEOPUSH_CONFIG used when --config omitted", func(t *testing.T) {
		t.Setenv("NEOPUSH_CONFIG", envCfg)
		cfg, err := loadServerConfig(nil)
		if err != nil {
			t.Fatalf("loadServerConfig failed: %v", err)
		}
		if cfg.Mode != config.ModeGateway || cfg.HTTPAddr != ":7001" || cfg.AdminAddr != "127.0.0.1:7002" {
			t.Fatalf("unexpected config: mode=%q http=%q admin=%q", cfg.Mode, cfg.HTTPAddr, cfg.AdminAddr)
		}
	})

	t.Run("--config overrides NEOPUSH_CONFIG and preserves omitted flags", func(t *testing.T) {
		t.Setenv("NEOPUSH_CONFIG", envCfg)
		cfg, err := loadServerConfig([]string{"--config=" + flagCfg})
		if err != nil {
			t.Fatalf("loadServerConfig failed: %v", err)
		}
		if cfg.Mode != config.ModeLogic || cfg.HTTPAddr != ":8001" || cfg.AdminAddr != "127.0.0.1:8002" {
			t.Fatalf("unexpected config: mode=%q http=%q admin=%q", cfg.Mode, cfg.HTTPAddr, cfg.AdminAddr)
		}
	})

	t.Run("explicit CLI flags override TOML and env", func(t *testing.T) {
		t.Setenv("NEOPUSH_CONFIG", flagCfg)
		t.Setenv("NEOPUSH_MODE", "scheduler")
		t.Setenv("NEOPUSH_HTTP_ADDR", ":9001")
		cfg, err := loadServerConfig([]string{"--mode=portal", "--http-addr=:9999", "--admin-addr="})
		if err != nil {
			t.Fatalf("loadServerConfig failed: %v", err)
		}
		if cfg.Mode != config.ModePortal || cfg.HTTPAddr != ":9999" || cfg.AdminAddr != "" {
			t.Fatalf("unexpected config: mode=%q http=%q admin=%q", cfg.Mode, cfg.HTTPAddr, cfg.AdminAddr)
		}
	})

	t.Run("--config empty ignores NEOPUSH_CONFIG", func(t *testing.T) {
		t.Setenv("NEOPUSH_CONFIG", filepath.Join(dir, "nonexistent.toml"))
		cfg, err := loadServerConfig([]string{"--config="})
		if err != nil {
			t.Fatalf("loadServerConfig failed: %v", err)
		}
		if cfg.Mode != config.ModeAll {
			t.Fatalf("got mode=%q, want all", cfg.Mode)
		}
	})

	t.Run("--help returns flag.ErrHelp", func(t *testing.T) {
		if _, err := loadServerConfig([]string{"--help"}); !errors.Is(err, flag.ErrHelp) {
			t.Fatalf("got err=%v, want flag.ErrHelp", err)
		}
	})
}

func TestParseMigrateArgs(t *testing.T) {
	t.Run("config before action", func(t *testing.T) {
		t.Setenv("NEOPUSH_CONFIG", "from-env.toml")
		action, cfgPath, err := parseMigrateArgs([]string{"--config=before.toml", "up"})
		if err != nil {
			t.Fatalf("parseMigrateArgs failed: %v", err)
		}
		if action != "up" || cfgPath != "before.toml" {
			t.Fatalf("got action=%q cfg=%q, want up/before.toml", action, cfgPath)
		}
	})

	t.Run("config after action", func(t *testing.T) {
		t.Setenv("NEOPUSH_CONFIG", "from-env.toml")
		action, cfgPath, err := parseMigrateArgs([]string{"status", "--config=after.toml"})
		if err != nil {
			t.Fatalf("parseMigrateArgs failed: %v", err)
		}
		if action != "status" || cfgPath != "after.toml" {
			t.Fatalf("got action=%q cfg=%q, want status/after.toml", action, cfgPath)
		}
	})

	t.Run("NEOPUSH_CONFIG fallback", func(t *testing.T) {
		t.Setenv("NEOPUSH_CONFIG", "from-env.toml")
		action, cfgPath, err := parseMigrateArgs([]string{"up"})
		if err != nil {
			t.Fatalf("parseMigrateArgs failed: %v", err)
		}
		if action != "up" || cfgPath != "from-env.toml" {
			t.Fatalf("got action=%q cfg=%q, want up/from-env.toml", action, cfgPath)
		}
	})

	t.Run("explicit empty config overrides NEOPUSH_CONFIG", func(t *testing.T) {
		t.Setenv("NEOPUSH_CONFIG", "from-env.toml")
		action, cfgPath, err := parseMigrateArgs([]string{"up", "--config="})
		if err != nil {
			t.Fatalf("parseMigrateArgs failed: %v", err)
		}
		if action != "up" || cfgPath != "" {
			t.Fatalf("got action=%q cfg=%q, want up/empty", action, cfgPath)
		}
	})
}
