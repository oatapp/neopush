// Command admin runs the isolated NeoPush Admin Dashboard, Prometheus /metrics
// endpoint, and `create-user` / `healthcheck` CLI subcommands.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"github.com/oatapp/neopush/internal/admin"
	"github.com/oatapp/neopush/internal/authn"
	"github.com/oatapp/neopush/internal/config"
	"github.com/oatapp/neopush/internal/runtime/admincmd"
	"github.com/oatapp/neopush/internal/runtime/base"
	"github.com/oatapp/neopush/internal/runtime/cli"
	"github.com/oatapp/neopush/internal/runtime/probe"
	adminui "github.com/oatapp/neopush/web/admin"
)

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "healthcheck":
			cli.RunHealthcheckCmd(os.Args[2:])
			return
		case "create-user":
			admincmd.RunCreateUser(os.Args[2:])
			return
		case "admin":
			if len(os.Args) < 3 || os.Args[2] != "create-user" {
				fmt.Fprintln(os.Stderr, "usage: admin create-user [--config=<path>] --username=<name> --password=<pass> [--email=<email>]")
				os.Exit(2)
			}
			admincmd.RunCreateUser(os.Args[3:])
			return
		}
	}

	cfg, err := cli.LoadServerConfig(os.Args[1:], config.ModeAdmin)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
		var fErr *cli.FlagParseError
		if errors.As(err, &fErr) {
			os.Exit(2)
		}
		slog.Error("load config failed", "error", err)
		os.Exit(1)
	}
	cli.ConfigureLogger(cfg.LogFormat)

	sigCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	bgCtx, bgCancel := context.WithCancel(context.Background())
	defer bgCancel()

	inf, err := base.Init(bgCtx, &cfg, base.InitOptions{
		EnableBus:          false,
		EnableRouter:       false,
		EnableAnalyticsBus: false,
		BootstrapDemo:      false,
	}, stop)
	if err != nil {
		slog.Error("init runtime failed", "error", err)
		os.Exit(1)
	}
	defer inf.Close()

	inf.Analytics.Start(bgCtx)

	var sessStore authn.SessionStore
	if inf.Redis != nil {
		sessStore = authn.NewRedisSessionStore(inf.Redis)
	} else {
		sessStore = authn.NewMemorySessionStore()
	}

	adminTLS := cfg.AdminTLSCertFile != "" && cfg.AdminTLSKeyFile != ""
	secureCookies := cfg.IsProduction() || adminTLS || (cfg.TLSCertFile != "" && cfg.TLSKeyFile != "")

	adminSvc := admin.New(inf.Store, sessStore, inf.KeyRing, inf.IDGen, inf.Analytics, nil, adminui.Handler(), admin.Options{
		SecureCookies:      secureCookies,
		EnableHSTS:         secureCookies,
		AllowUnsafeURLs:    !cfg.IsProduction() && cfg.AllowCustomVendorEndpoints,
		TrustedProxies:     inf.TrustedProxies,
		OnInvalidateSecret: func(appID int64) { base.BroadcastSecretInvalidation(inf.Redis, appID, nil) },
	})

	adminMux := http.NewServeMux()
	probe.RegisterProbes(adminMux, inf.ReadyChecks, nil, nil)
	adminMux.Handle("GET /metrics", inf.Analytics.Metrics())
	adminMux.Handle("/admin/", adminSvc.Handler())
	adminMux.Handle("/admin", adminSvc.Handler())

	var adminServer *http.Server
	var wg sync.WaitGroup
	if cfg.AdminAddr != "" {
		adminServer = probe.NewHTTPServer(cfg.AdminAddr, probe.WithSecurityHeaders(adminMux, secureCookies), cfg.AdminTLSCertFile, cfg.AdminTLSKeyFile, true)
		wg.Go(func() {
			probe.ServeHTTP(adminServer, cfg.AdminTLSCertFile, cfg.AdminTLSKeyFile, "admin", stop)
		})
	} else {
		slog.Error("admin mode requires non-empty server.admin_addr / NEOPUSH_ADMIN_ADDR")
		os.Exit(1)
	}

	<-sigCtx.Done()
	slog.Info("shutting down admin gracefully")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.DrainTimeout)
	defer cancel()
	if adminServer != nil {
		if err := adminServer.Shutdown(shutdownCtx); err != nil {
			slog.Warn("admin http server shutdown warning", "error", err)
		}
	}
	bgCancel()
	inf.Analytics.Shutdown()
	wg.Wait()
	slog.Info("admin stopped cleanly")
}
