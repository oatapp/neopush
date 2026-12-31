// Command dispatcher runs the offline vendor push dispatcher workers consuming from the message bus.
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
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		cli.RunHealthcheckCmd(os.Args[2:])
		return
	}

	cfg, err := cli.LoadServerConfig(os.Args[1:], config.ModeDispatcher)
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
		BootstrapDemo:      false,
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

	var freq logic.FrequencyLimiter
	if inf.Redis != nil {
		freq = logic.NewRedisFrequencyLimiter(inf.Redis)
	} else {
		freq = logic.NewMemoryFrequencyLimiter()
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
	eng.SetAsyncVendorDispatch(true)

	var wg sync.WaitGroup
	if inf.Redis != nil {
		wg.Go(func() {
			base.SubscribeSecretInvalidations(bgCtx, inf.Redis, eng.InvalidateAppCache)
		})
	}
	wg.Go(func() {
		slog.Info("starting dispatcher bus workers", "concurrency", cfg.DispatcherConcurrency)
		eng.RunDispatcherWorkers(bgCtx, cfg.DispatcherConcurrency)
	})
	if cfg.AnalyticsViaBus {
		wg.Go(func() {
			slog.Info("starting analytics bus consumer")
			inf.Analytics.RunBusConsumer(bgCtx, inf.Bus)
		})
	}

	var adminServer *http.Server
	if cfg.AdminAddr != "" {
		adminMux := http.NewServeMux()
		probe.RegisterProbes(adminMux, inf.ReadyChecks, nil, nil)
		adminMux.Handle("GET /metrics", inf.Analytics.Metrics())
		adminTLS := cfg.AdminTLSCertFile != "" && cfg.AdminTLSKeyFile != ""
		adminServer = probe.NewHTTPServer(cfg.AdminAddr, probe.WithSecurityHeaders(adminMux, cfg.IsProduction() || adminTLS), cfg.AdminTLSCertFile, cfg.AdminTLSKeyFile, true)
		wg.Go(func() {
			probe.ServeHTTP(adminServer, cfg.AdminTLSCertFile, cfg.AdminTLSKeyFile, "dispatcher-admin", stop)
		})
	}

	<-sigCtx.Done()
	slog.Info("shutting down dispatcher gracefully")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.DrainTimeout)
	defer cancel()
	if adminServer != nil {
		if err := adminServer.Shutdown(shutdownCtx); err != nil {
			slog.Warn("dispatcher admin http server shutdown warning", "error", err)
		}
	}
	bgCancel()
	inf.Analytics.Shutdown()
	wg.Wait()
	slog.Info("dispatcher stopped cleanly")
}
