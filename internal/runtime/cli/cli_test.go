package cli

import (
	"errors"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/oatapp/neopush/internal/config"
)

func TestLoadServerConfigFixedMode(t *testing.T) {
	dir := t.TempDir()
	cfgFile := filepath.Join(dir, "gateway.toml")
	if err := os.WriteFile(cfgFile, []byte(`
mode = "logic"
[server]
http_addr = ":7080"
admin_addr = "127.0.0.1:7090"
`), 0o600); err != nil {
		t.Fatalf("write cfgFile: %v", err)
	}

	t.Run("locks mode to fixedMode", func(t *testing.T) {
		cfg, err := LoadServerConfig([]string{"--config=" + cfgFile}, config.ModeGateway)
		if err != nil {
			t.Fatalf("LoadServerConfig failed: %v", err)
		}
		if cfg.Mode != config.ModeGateway || cfg.HTTPAddr != ":7080" || cfg.AdminAddr != "127.0.0.1:7090" {
			t.Fatalf("unexpected config: mode=%q http=%q admin=%q", cfg.Mode, cfg.HTTPAddr, cfg.AdminAddr)
		}
	})

	t.Run("allows matching --mode", func(t *testing.T) {
		cfg, err := LoadServerConfig([]string{"--config=" + cfgFile, "--mode=gateway"}, config.ModeGateway)
		if err != nil {
			t.Fatalf("LoadServerConfig matching --mode failed: %v", err)
		}
		if cfg.Mode != config.ModeGateway {
			t.Fatalf("mode = %q, want gateway", cfg.Mode)
		}
	})

	t.Run("rejects mismatched --mode", func(t *testing.T) {
		if _, err := LoadServerConfig([]string{"--config=" + cfgFile, "--mode=logic"}, config.ModeGateway); err == nil {
			t.Fatalf("expected error for mismatched --mode")
		}
	})

	t.Run("--help returns flag.ErrHelp", func(t *testing.T) {
		if _, err := LoadServerConfig([]string{"--help"}, config.ModeGateway); !errors.Is(err, flag.ErrHelp) {
			t.Fatalf("got err=%v, want flag.ErrHelp", err)
		}
	})
}

func TestParseMigrateArgs(t *testing.T) {
	t.Run("config before and after action", func(t *testing.T) {
		t.Setenv("NEOPUSH_CONFIG", "env.toml")
		action, cfgPath, err := ParseMigrateArgs([]string{"--config=before.toml", "up"})
		if err != nil || action != "up" || cfgPath != "before.toml" {
			t.Fatalf("got (%q, %q, %v)", action, cfgPath, err)
		}
		action, cfgPath, err = ParseMigrateArgs([]string{"status", "--config=after.toml"})
		if err != nil || action != "status" || cfgPath != "after.toml" {
			t.Fatalf("got (%q, %q, %v)", action, cfgPath, err)
		}
	})

	t.Run("missing action fails", func(t *testing.T) {
		if _, _, err := ParseMigrateArgs(nil); err == nil {
			t.Fatalf("expected error for missing action")
		}
	})
}
