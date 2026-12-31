// Command scheduler runs the leased scheduled/timezone task, retry queue,
// dead-gateway reaper, and UTC daily partition maintenance workers.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/oatapp/neopush/internal/bus"
	"github.com/oatapp/neopush/internal/config"
	"github.com/oatapp/neopush/internal/logic"
	"github.com/oatapp/neopush/internal/runtime/base"
	"github.com/oatapp/neopush/internal/runtime/cli"
	"github.com/oatapp/neopush/internal/runtime/probe"
	"github.com/oatapp/neopush/internal/scheduler"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		cli.RunHealthcheckCmd(os.Args[2:])
		return
	}

	cfg, err := cli.LoadServerConfig(os.Args[1:], config.ModeScheduler)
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
		freq       logic.FrequencyLimiter
		delayQueue *scheduler.RedisDelayQueue
	)
	if inf.Redis != nil {
		freq = logic.NewRedisFrequencyLimiter(inf.Redis)
		delayQueue = scheduler.NewRedisDelayQueue(inf.Redis, 8)
	} else {
		freq = logic.NewMemoryFrequencyLimiter()
	}

	eng := logic.NewEngine(inf.Store, inf.Router, inf.Bus, nil, inf.Analytics, inf.KeyRing, inf.IDGen, freq)
	eng.SetAppCacheTTL(30 * time.Second)
	eng.SetAsyncBulk(true)
	eng.SetAsyncVendorDispatch(true)

	schedOpts := scheduler.Options{
		OwnerID:        cfg.GatewayID,
		PollInterval:   time.Second,
		PartitionAhead: cfg.PartitionAhead,
		RetentionDays:  cfg.RetentionDays,
		Workers:        cfg.SchedulerWorkers,
		DelayQueue:     delayQueue,
		RetryHandler: func(c context.Context, item scheduler.RetryItem) error {
			return inf.Bus.Publish(c, bus.LaneBatch, bus.Envelope{
				Kind:     "vendor_push",
				AppID:    item.AppID,
				TaskID:   item.TaskID,
				MsgID:    item.MsgID,
				DeviceID: item.DeviceID,
				Attempt:  item.Attempt,
				Payload:  item.Payload,
			})
		},
	}
	if inf.RedisBus != nil {
		schedOpts.DeadGatewayReaper = func(c context.Context) (int, error) {
			return inf.RedisBus.ReapDeadGatewayLanes(c, inf.Router.IsGatewayAlive, func(rc context.Context, env bus.Envelope) error {
				if env.Kind != "online_push" {
					return nil
				}
				var p logic.OnlinePushEnvelopePayload
				if err := json.Unmarshal(env.Payload, &p); err != nil {
					return nil
				}
				eng.OnOfflineFallback(rc, env.AppID, env.UserID, env.DeviceID, p.Message)
				return nil
			})
		}
	}

	sched := scheduler.New(schedOpts, inf.Store, eng)
	sched.Start(bgCtx)

	var wg sync.WaitGroup
	var adminServer *http.Server
	if cfg.AdminAddr != "" {
		adminMux := http.NewServeMux()
		probe.RegisterProbes(adminMux, inf.ReadyChecks, nil, nil)
		adminMux.Handle("GET /metrics", inf.Analytics.Metrics())
		adminTLS := cfg.AdminTLSCertFile != "" && cfg.AdminTLSKeyFile != ""
		adminServer = probe.NewHTTPServer(cfg.AdminAddr, probe.WithSecurityHeaders(adminMux, cfg.IsProduction() || adminTLS), cfg.AdminTLSCertFile, cfg.AdminTLSKeyFile, true)
		wg.Go(func() {
			probe.ServeHTTP(adminServer, cfg.AdminTLSCertFile, cfg.AdminTLSKeyFile, "scheduler-admin", stop)
		})
	}

	<-sigCtx.Done()
	slog.Info("shutting down scheduler gracefully")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.DrainTimeout)
	defer cancel()
	if adminServer != nil {
		if err := adminServer.Shutdown(shutdownCtx); err != nil {
			slog.Warn("scheduler admin http server shutdown warning", "error", err)
		}
	}
	sched.Shutdown()
	bgCancel()
	inf.Analytics.Shutdown()
	wg.Wait()
	slog.Info("scheduler stopped cleanly")
}
