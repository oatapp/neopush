// Command portal runs the public multi-tenant NeoPush Tenant Portal UI and /portal/v1 API.
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/oatapp/neopush/internal/authn"
	"github.com/oatapp/neopush/internal/config"
	"github.com/oatapp/neopush/internal/logic"
	"github.com/oatapp/neopush/internal/portal"
	"github.com/oatapp/neopush/internal/runtime/base"
	"github.com/oatapp/neopush/internal/runtime/cli"
	"github.com/oatapp/neopush/internal/runtime/probe"
	portalui "github.com/oatapp/neopush/web/portal"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		cli.RunHealthcheckCmd(os.Args[2:])
		return
	}

	cfg, err := cli.LoadServerConfig(os.Args[1:], config.ModePortal)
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
		EnableBus:          true,
		EnableRouter:       true,
		EnableAnalyticsBus: true,
		BootstrapDemo:      false,
	}, stop)
	if err != nil {
		slog.Error("init runtime failed", "error", err)
		os.Exit(1)
	}
	defer inf.Close()

	inf.Analytics.Start(bgCtx)

	var (
		freq      logic.FrequencyLimiter
		sessStore authn.SessionStore
	)
	if inf.Redis != nil {
		freq = logic.NewRedisFrequencyLimiter(inf.Redis)
		sessStore = authn.NewRedisSessionStore(inf.Redis)
	} else {
		freq = logic.NewMemoryFrequencyLimiter()
		sessStore = authn.NewMemorySessionStore()
	}

	eng := logic.NewEngine(inf.Store, inf.Router, inf.Bus, nil, inf.Analytics, inf.KeyRing, inf.IDGen, freq)
	eng.SetAppCacheTTL(30 * time.Second)
	eng.SetAsyncBulk(true)
	eng.SetAsyncVendorDispatch(true)

	var wg sync.WaitGroup
	if inf.Redis != nil {
		wg.Go(func() {
			base.SubscribeSecretInvalidations(bgCtx, inf.Redis, eng.InvalidateAppCache)
		})
	}

	var defaultOIDC *authn.OIDCConfig
	if cfg.PortalOIDCIssuer != "" && cfg.PortalOIDCClientID != "" {
		defaultOIDC = &authn.OIDCConfig{
			IssuerURL:    cfg.PortalOIDCIssuer,
			ClientID:     cfg.PortalOIDCClientID,
			ClientSecret: cfg.PortalOIDCClientSecret,
			RedirectURL:  cfg.PortalOIDCRedirectURL,
		}
	}

	secureCookies := cfg.IsProduction() || (cfg.TLSCertFile != "" && cfg.TLSKeyFile != "")
	adminTLS := cfg.AdminTLSCertFile != "" && cfg.AdminTLSKeyFile != ""

	portalSvc := portal.New(inf.Store, eng, inf.Analytics, sessStore, inf.KeyRing, inf.IDGen, portalui.Handler(), portal.Options{
		DefaultOIDC:           defaultOIDC,
		SecureCookies:         secureCookies,
		EnableHSTS:            secureCookies,
		AllowUnsafeWebhookURL: !cfg.IsProduction() && cfg.AllowCustomVendorEndpoints,
		TrustedProxies:        inf.TrustedProxies,
		OnInvalidateSecret:    func(appID int64) { base.BroadcastSecretInvalidation(inf.Redis, appID, eng.InvalidateAppCache) },
	})

	publicMux := http.NewServeMux()
	probe.RegisterProbes(publicMux, inf.ReadyChecks, nil, nil)
	publicMux.Handle("/portal/", portalSvc.Handler())
	publicMux.Handle("/portal", portalSvc.Handler())

	httpServer := probe.NewHTTPServer(cfg.HTTPAddr, probe.WithSecurityHeaders(publicMux, secureCookies), cfg.TLSCertFile, cfg.TLSKeyFile, false)
	wg.Go(func() {
		probe.ServeHTTP(httpServer, cfg.TLSCertFile, cfg.TLSKeyFile, "portal", stop)
	})

	var adminServer *http.Server
	if cfg.AdminAddr != "" {
		adminMux := http.NewServeMux()
		probe.RegisterProbes(adminMux, inf.ReadyChecks, nil, nil)
		adminMux.Handle("GET /metrics", inf.Analytics.Metrics())
		adminServer = probe.NewHTTPServer(cfg.AdminAddr, probe.WithSecurityHeaders(adminMux, secureCookies || adminTLS), cfg.AdminTLSCertFile, cfg.AdminTLSKeyFile, true)
		wg.Go(func() {
			probe.ServeHTTP(adminServer, cfg.AdminTLSCertFile, cfg.AdminTLSKeyFile, "portal-admin", stop)
		})
	}

	<-sigCtx.Done()
	slog.Info("shutting down portal gracefully")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.DrainTimeout)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		slog.Warn("portal public http server shutdown warning", "error", err)
	}
	if adminServer != nil {
		if err := adminServer.Shutdown(shutdownCtx); err != nil {
			slog.Warn("portal admin http server shutdown warning", "error", err)
		}
	}
	bgCancel()
	inf.Analytics.Shutdown()
	wg.Wait()
	slog.Info("portal stopped cleanly")
}
