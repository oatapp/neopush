// Package cli provides lightweight CLI argument parsing, logging setup, and
// distroless healthcheck helpers shared by NeoPush binaries without pulling in
// storage, messaging, or web server dependencies.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/oatapp/neopush/internal/config"
	"github.com/oatapp/neopush/internal/netguard"
)

// FlagParseError wraps flag parsing failures so callers can exit with status 2.
type FlagParseError struct {
	err error
}

func (e *FlagParseError) Error() string { return e.err.Error() }
func (e *FlagParseError) Unwrap() error { return e.err }

// ConfigureLogger installs the global slog default handler using text or json formatting.
func ConfigureLogger(format string) {
	opts := &slog.HandlerOptions{Level: slog.LevelInfo}
	if format == "json" {
		slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, opts)))
		return
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, opts)))
}

// LoadServerConfig parses server flags, merges TOML/env config, and validates it.
// When fixedMode is non-empty (dedicated component binaries), --mode is optional
// and rejected if it specifies a different role.
func LoadServerConfig(args []string, fixedMode config.Mode) (config.Config, error) {
	name := "neopush"
	if fixedMode != "" {
		name = string(fixedMode)
	}
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	configFlag := fs.String("config", "", "path to TOML configuration file (overrides NEOPUSH_CONFIG)")
	modeFlag := fs.String("mode", "", "service role: all|gateway|logic|dispatcher|scheduler|admin|portal")
	addrFlag := fs.String("http-addr", "", "public HTTP/WS listen address")
	adminAddrFlag := fs.String("admin-addr", "", "internal admin and /metrics listen address")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return config.Config{}, err
		}
		return config.Config{}, &FlagParseError{err: err}
	}

	visited := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) {
		visited[f.Name] = true
	})

	if fixedMode != "" && visited["mode"] && config.Mode(*modeFlag) != fixedMode {
		return config.Config{}, fmt.Errorf("binary %s only supports mode %q (got %q)", name, fixedMode, *modeFlag)
	}

	configPath := strings.TrimSpace(os.Getenv("NEOPUSH_CONFIG"))
	if visited["config"] {
		configPath = strings.TrimSpace(*configFlag)
	}

	cfg, err := config.Load(configPath)
	if err != nil {
		return config.Config{}, err
	}
	if fixedMode != "" {
		cfg.Mode = fixedMode
	} else if visited["mode"] {
		cfg.Mode = config.Mode(*modeFlag)
	}
	if visited["http-addr"] {
		cfg.HTTPAddr = *addrFlag
	}
	if visited["admin-addr"] {
		cfg.AdminAddr = *adminAddrFlag
	}
	if err := cfg.Validate(); err != nil {
		return config.Config{}, err
	}
	return cfg, nil
}

// ParseMigrateArgs parses `migrate [--config=<path>] <up|status>` in either flag order.
func ParseMigrateArgs(args []string) (action, configPath string, err error) {
	fs := flag.NewFlagSet("migrate", flag.ContinueOnError)
	configFlag := fs.String("config", "", "path to TOML configuration file (overrides NEOPUSH_CONFIG)")
	if err := fs.Parse(args); err != nil {
		return "", "", err
	}
	visited := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) {
		visited[f.Name] = true
	})

	rest := fs.Args()
	if len(rest) == 0 {
		return "", "", errors.New("missing migrate action (want up|status)")
	}
	action = rest[0]

	if len(rest) > 1 {
		fs2 := flag.NewFlagSet("migrate", flag.ContinueOnError)
		configFlag2 := fs2.String("config", *configFlag, "path to TOML configuration file (overrides NEOPUSH_CONFIG)")
		if err := fs2.Parse(rest[1:]); err != nil {
			return "", "", err
		}
		if fs2.NArg() > 0 {
			return "", "", fmt.Errorf("unexpected argument(s): %s", strings.Join(fs2.Args(), " "))
		}
		fs2.Visit(func(f *flag.Flag) {
			if f.Name == "config" {
				visited["config"] = true
				*configFlag = *configFlag2
			}
		})
	}

	if visited["config"] {
		configPath = strings.TrimSpace(*configFlag)
	} else {
		configPath = strings.TrimSpace(os.Getenv("NEOPUSH_CONFIG"))
	}
	return action, configPath, nil
}

// RunHealthcheckCmd executes a shell-free HTTP/HTTPS liveness probe for distroless containers.
func RunHealthcheckCmd(args []string) {
	fs := flag.NewFlagSet("healthcheck", flag.ContinueOnError)
	targetURL := fs.String("url", "http://127.0.0.1:9090/livez", "healthcheck URL")
	timeout := fs.Duration("timeout", 3*time.Second, "request timeout")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
		os.Exit(2)
	}
	if _, err := netguard.ValidateHTTPOrHTTPSURL(*targetURL); err != nil {
		fmt.Fprintf(os.Stderr, "healthcheck: invalid url: %v\n", err)
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, *targetURL, nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "healthcheck: %v\n", err)
		os.Exit(1)
	}
	client := &http.Client{
		Timeout: *timeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		fmt.Fprintf(os.Stderr, "healthcheck failed: %v\n", err)
		os.Exit(1)
	}
	_ = resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		fmt.Fprintf(os.Stderr, "healthcheck returned status %d\n", resp.StatusCode)
		os.Exit(1)
	}
}
