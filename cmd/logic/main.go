// Command logic runs the NeoPush push engine and /v1 S2S REST API server.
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

	"github.com/oatapp/neopush/internal/analytics"
	"github.com/oatapp/neopush/internal/config"
	"github.com/oatapp/neopush/internal/dispatcher"
	"github.com/oatapp/neopush/internal/logic"
	"github.com/oatapp/neopush/internal/runtime/base"
	"github.com/oatapp/neopush/internal/runtime/cli"
	"github.com/oatapp/neopush/internal/runtime/probe"
	"github.com/oatapp/neopush/internal/server"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		cli.RunHealthcheckCmd(os.Args[2:])
		return
	}

	cfg, err := cli.LoadServerConfig(os.Args[1:], config.ModeLogic)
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

	var eng *logic.Engine
	inf, err := base.Init(bgCtx, &cfg, base.InitOptions{
		EnableBus:          true,
		EnableRouter:       true,
		EnableAnalyticsBus: true,
		BootstrapDemo:      true,
		WebhookResolver: func(c context.Context, appID int64) (analytics.WebhookTarget, bool) {
			if eng == nil {
				return analytics.WebhookTarget{}, false
			}
			return eng.ResolveWebhookTarget(c, appID)
		},
	}, stop)
	if err != nil {
		slog.Error("init runtime failed", "error", err)
		os.Exit(1)
	}
	defer inf.Close()

	inf.Analytics.Start(bgCtx)

	var (
		freq       logic.FrequencyLimiter
		nonceStore server.NonceStore
		qpsLimiter server.QPSLimiter
	)
	if inf.Redis != nil {
		freq = logic.NewRedisFrequencyLimiter(inf.Redis)
		nonceStore = server.NewRedisNonceStore(inf.Redis, 10*time.Minute)
		qpsLimiter = server.NewRedisQPSLimiter(inf.Redis)
	} else {
		freq = logic.NewMemoryFrequencyLimiter()
		nonceStore = server.NewNonceCache(5 * time.Minute)
		qpsLimiter = server.NewMemoryQPSLimiter()
	}

	disp := dispatcher.NewDispatcherWithOptions(dispatcher.Options{
		DryRun:               cfg.DryRunVendors,
		AllowCustomEndpoints: cfg.AllowCustomVendorEndpoints,
		Hooks: dispatcher.Hooks{
			OnInvalidDevice: func(c context.Context, appID int64, deviceID, vendor string) {
				if err := inf.Store.ClearDevicePushToken(c, appID, deviceID); err != nil {
					slog.WarnContext(c, "clear invalid device push token failed", "app_id", appID, "device_id", deviceID, "vendor", vendor, "error", err)
				}
			},
		},
	})

	eng = logic.NewEngine(inf.Store, inf.Router, inf.Bus, disp, inf.Analytics, inf.KeyRing, inf.IDGen, freq)
	eng.SetAppCacheTTL(30 * time.Second)
	eng.SetAsyncBulk(true)
	eng.SetAsyncVendorDispatch(true)

	var wg sync.WaitGroup
	if inf.Redis != nil {
		wg.Go(func() {
			base.SubscribeSecretInvalidations(bgCtx, inf.Redis, eng.InvalidateAppCache)
		})
	}

	readyChecks := make([]server.ReadinessCheck, 0, len(inf.ReadyChecks))
	for _, rc := range inf.ReadyChecks {
		if rc.Name == "storage" {
			continue // server.handleReadyz pings store directly.
		}
		readyChecks = append(readyChecks, server.ReadinessCheck{Name: rc.Name, Check: rc.Check})
	}

	enableHSTS := cfg.IsProduction() || (cfg.TLSCertFile != "" && cfg.TLSKeyFile != "")
	apiSrv := server.NewWithOptions(inf.Store, eng, nil, inf.Analytics, inf.KeyRing, inf.IDGen, nil, server.Options{
		AdminToken:            cfg.AdminToken,
		NonceStore:            nonceStore,
		QPSLimiter:            qpsLimiter,
		AllowUnsafeWebhookURL: !cfg.IsProduction() && cfg.AllowCustomVendorEndpoints,
		DisablePublicAPI:      false,
		DisableWS:             true,
		RetentionDays:         cfg.RetentionDays,
		TrustedProxies:        inf.TrustedProxies,
		EnableHSTS:            enableHSTS,
		ReadinessChecks:       readyChecks,
	})

	httpServer := probe.NewHTTPServer(cfg.HTTPAddr, apiSrv.Handler(), cfg.TLSCertFile, cfg.TLSKeyFile, false)
	wg.Go(func() {
		probe.ServeHTTP(httpServer, cfg.TLSCertFile, cfg.TLSKeyFile, "logic-api", stop)
	})

	var adminServer *http.Server
	if cfg.AdminAddr != "" {
		adminServer = probe.NewHTTPServer(cfg.AdminAddr, apiSrv.AdminHandler(), cfg.AdminTLSCertFile, cfg.AdminTLSKeyFile, true)
		wg.Go(func() {
			probe.ServeHTTP(adminServer, cfg.AdminTLSCertFile, cfg.AdminTLSKeyFile, "logic-admin", stop)
		})
	}

	<-sigCtx.Done()
	slog.Info("shutting down logic gracefully")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.DrainTimeout)
	defer cancel()

	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		slog.Warn("logic public http server shutdown warning", "error", err)
	}
	if adminServer != nil {
		if err := adminServer.Shutdown(shutdownCtx); err != nil {
			slog.Warn("logic admin http server shutdown warning", "error", err)
		}
	}
	bgCancel()
	inf.Analytics.Shutdown()
	wg.Wait()
	slog.Info("logic stopped cleanly")
}
