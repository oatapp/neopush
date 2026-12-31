// Command gateway runs the standalone NeoPush WebSocket binary long-connection gateway.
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

	"github.com/oatapp/neopush/internal/config"
	"github.com/oatapp/neopush/internal/gateway"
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

	cfg, err := cli.LoadServerConfig(os.Args[1:], config.ModeGateway)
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
		BootstrapDemo:      true,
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

	eng := logic.NewEngine(inf.Store, inf.Router, inf.Bus, nil, inf.Analytics, inf.KeyRing, inf.IDGen, freq)
	eng.SetAppCacheTTL(30 * time.Second)
	eng.SetAsyncVendorDispatch(true)

	gw := gateway.New(gateway.Options{
		GatewayID:                   cfg.GatewayID,
		HeartbeatInterval:           cfg.HeartbeatInterval,
		HeartbeatTimeout:            cfg.HeartbeatTimeout,
		InflightTimeout:             cfg.InflightTimeout,
		DrainTimeout:                cfg.DrainTimeout,
		AllowedOrigins:              cfg.WSAllowedOrigins,
		AllowAnyOrigin:              !cfg.IsProduction() && len(cfg.WSAllowedOrigins) == 0,
		AuthTimeout:                 cfg.WSAuthTimeout,
		MaxConnections:              cfg.WSMaxConnections,
		MaxConnsPerUser:             cfg.WSMaxConnsPerUser,
		MaxConnsPerIP:               cfg.WSMaxConnsPerIP,
		MaxPendingAuth:              cfg.WSMaxPendingAuth,
		MaxUpgradesPerIPPerSec:      cfg.WSUpgradeRPSPerIP,
		MaxAuthFailuresPerIP:        cfg.WSMaxAuthFailuresPerIP,
		AuthBlockDuration:           cfg.WSAuthBlockDuration,
		MaxFramesPerSec:             cfg.WSMaxFramesPerSec,
		TrustedProxies:              inf.TrustedProxies,
		AllowUnsafeWebPushEndpoints: !cfg.IsProduction() && cfg.AllowCustomVendorEndpoints,
	}, inf.Router, eng)
	eng.SetOnlinePusher(gw)
	eng.SetLocalGatewayID(cfg.GatewayID)
	gw.Start(bgCtx)
	gw.StartBusConsumer(bgCtx, inf.Bus)

	var wg sync.WaitGroup
	if inf.Redis != nil {
		wg.Go(func() {
			base.SubscribeSecretInvalidations(bgCtx, inf.Redis, func(appID int64) {
				gw.InvalidateAppSecret(appID)
				eng.InvalidateAppCache(appID)
			})
		})
	}

	enableHSTS := cfg.IsProduction() || (cfg.TLSCertFile != "" && cfg.TLSKeyFile != "")
	adminTLS := cfg.AdminTLSCertFile != "" && cfg.AdminTLSKeyFile != ""

	publicMux := http.NewServeMux()
	publicMux.Handle("GET /ws", gw)
	probe.RegisterProbes(publicMux, inf.ReadyChecks, gw.IsDraining, gw.ConnectionCount)

	httpServer := probe.NewHTTPServer(cfg.HTTPAddr, probe.WithSecurityHeaders(publicMux, enableHSTS), cfg.TLSCertFile, cfg.TLSKeyFile, false)
	wg.Go(func() {
		probe.ServeHTTP(httpServer, cfg.TLSCertFile, cfg.TLSKeyFile, "gateway-ws", stop)
	})

	var adminServer *http.Server
	if cfg.AdminAddr != "" {
		adminMux := http.NewServeMux()
		probe.RegisterProbes(adminMux, inf.ReadyChecks, gw.IsDraining, gw.ConnectionCount)
		adminMux.Handle("GET /metrics", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			inf.Analytics.Metrics().ActiveConnections.Store(gw.ConnectionCount())
			inf.Analytics.Metrics().ServeHTTP(w, r)
		}))
		adminServer = probe.NewHTTPServer(cfg.AdminAddr, probe.WithSecurityHeaders(adminMux, enableHSTS || adminTLS), cfg.AdminTLSCertFile, cfg.AdminTLSKeyFile, true)
		wg.Go(func() {
			probe.ServeHTTP(adminServer, cfg.AdminTLSCertFile, cfg.AdminTLSKeyFile, "gateway-admin", stop)
		})
	}

	<-sigCtx.Done()
	slog.Info("shutting down gateway gracefully")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.DrainTimeout)
	defer cancel()

	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		slog.Warn("gateway public http server shutdown warning", "error", err)
	}
	if adminServer != nil {
		if err := adminServer.Shutdown(shutdownCtx); err != nil {
			slog.Warn("gateway admin http server shutdown warning", "error", err)
		}
	}
	if err := gw.Shutdown(shutdownCtx); err != nil {
		slog.Warn("gateway drain warning", "error", err)
	}
	bgCancel()
	inf.Analytics.Shutdown()
	wg.Wait()
	slog.Info("gateway stopped cleanly")
}
