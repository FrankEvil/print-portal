package main

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/liuzhaojun/print-portal/internal/airprint"
	"github.com/liuzhaojun/print-portal/internal/api"
	"github.com/liuzhaojun/print-portal/internal/config"
	"github.com/liuzhaojun/print-portal/internal/convert"
	"github.com/liuzhaojun/print-portal/internal/cups"
	"github.com/liuzhaojun/print-portal/internal/discovery"
	"github.com/liuzhaojun/print-portal/internal/driver"
	"github.com/liuzhaojun/print-portal/internal/ippgateway"
	"github.com/liuzhaojun/print-portal/internal/job"
	"github.com/liuzhaojun/print-portal/internal/logging"
	"github.com/liuzhaojun/print-portal/internal/printer"
	"github.com/liuzhaojun/print-portal/internal/scan"
	"github.com/liuzhaojun/print-portal/internal/storage"
)

func main() {
	cfg := config.Load()
	if err := cfg.ValidateWeb(); err != nil {
		log.Fatalf("invalid web configuration: %v", err)
	}
	if err := cfg.EnsureDataDir(); err != nil {
		log.Fatalf("prepare data dir: %v", err)
	}
	if cfg.StaticDir == "" {
		if _, err := os.Stat("web/dist"); err == nil {
			cfg.StaticDir = "web/dist"
		}
	}

	logFile, err := logging.NewRotatingWriter(filepath.Join(cfg.DataDir, "logs", "printd.log"), 20<<20, 5)
	if err != nil {
		log.Fatalf("open log file: %v", err)
	}
	defer logFile.Close()
	logger := log.New(io.MultiWriter(os.Stdout, logFile), "", log.LstdFlags)

	os.Setenv("CUPS_SERVER", cfg.CUPSServer)

	store, err := storage.Open(filepath.Join(cfg.DataDir, "print-portal.db"))
	if err != nil {
		logger.Fatalf("open database: %v", err)
	}
	defer store.Close()
	if err := store.Migrate(); err != nil {
		logger.Fatalf("migrate database: %v", err)
	}
	if err := store.ResetOrphanJobs(); err != nil {
		logger.Printf("reset orphan jobs: %v", err)
	}

	cupsClient := cups.NewClient(cups.ExecRunner{}, cfg.CUPSServer)
	converter := convert.New(cfg.DataDir)
	jobManager := job.New(store, cupsClient, converter, cfg.DataDir, logger)
	printerService := printer.NewService(store, cupsClient)
	driverService := driver.NewService(store, cupsClient, cfg.DataDir)
	discoveryService := discovery.NewService(store, cupsClient)
	scanService := scan.NewService(store, cfg.DataDir, cups.ExecRunner{})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	jobManager.Start(ctx)
	airprintManager := airprint.New(store, cfg, cupsClient, logger)
	go airprintManager.Start(ctx)

	// Best-effort driver replay/refresh on startup.
	go func() {
		refreshCtx, refreshCancel := context.WithTimeout(ctx, 60*time.Second)
		defer refreshCancel()
		if err := driverService.ReplayInstalled(refreshCtx); err != nil {
			logger.Printf("driver replay: %v", err)
		}
		if err := driverService.Refresh(refreshCtx); err != nil {
			logger.Printf("driver refresh: %v", err)
		}
	}()

	// Recreate missing queues if the external CUPS config was reset.
	go func() {
		time.Sleep(2 * time.Second)
		ensureCtx, ensureCancel := context.WithTimeout(ctx, 60*time.Second)
		defer ensureCancel()
		if err := printerService.EnsureQueues(ensureCtx); err != nil {
			logger.Printf("ensure printer queues: %v", err)
		}
	}()

	// LAN clients only reach CUPS through the IPP gateway; queues with
	// is_shared=false are rejected there.
	go func() {
		gateway := ippgateway.New(cfg.IPPAddr, cfg.CUPSServer, store, logger)
		gateway.SetPublicAddress(airprintHost(cfg), ippPortOf(cfg.IPPAddr))
		if err := gateway.Start(ctx); err != nil {
			logger.Printf("IPP gateway: %v", err)
		}
	}()

	server := api.New(cfg, store, cupsClient, jobManager, printerService, driverService, discoveryService, scanService, logger)
	go server.AntiClog().Start(ctx)

	// Retention housekeeping. The first pass runs shortly after startup and
	// then hourly; settings are re-read on every pass so changes apply live.
	go func() {
		run := func() {
			cleanCtx, cleanCancel := context.WithTimeout(ctx, 5*time.Minute)
			defer cleanCancel()
			tempHours := store.SettingInt("temp_retention_hours", 24)
			historyDays := store.SettingInt("job_history_days", 30)
			if tempHours > 0 {
				server.SweepPreviewSessions(time.Duration(tempHours) * time.Hour)
			}
			if _, err := jobManager.CleanupRetention(cleanCtx); err != nil {
				logger.Printf("retention cleanup: %v", err)
			}
			if _, err := scanService.Cleanup(time.Duration(historyDays) * 24 * time.Hour); err != nil {
				logger.Printf("scan cleanup: %v", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Minute):
		}
		run()
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				run()
			}
		}
	}()

	// Both HTTP listeners share server and all its business services. Only
	// the socket is allowed to interpret identity asserted by the fnOS gateway.
	var socketServer *http.Server
	if cfg.SocketPath != "" {
		if err := os.MkdirAll(filepath.Dir(cfg.SocketPath), 0o755); err != nil {
			logger.Fatalf("gateway socket directory: %v", err)
		}
		if info, err := os.Lstat(cfg.SocketPath); err == nil {
			if info.Mode()&os.ModeSocket == 0 {
				logger.Fatal("gateway socket path is not a socket")
			}
			if err := os.Remove(cfg.SocketPath); err != nil {
				logger.Fatalf("remove stale gateway socket: %v", err)
			}
		}
		ln, err := net.Listen("unix", cfg.SocketPath)
		if err != nil {
			logger.Fatalf("gateway socket listen: %v", err)
		}
		socketServer = &http.Server{Handler: server.SocketHandler(), ReadHeaderTimeout: 10 * time.Second}
		logger.Printf("gateway socket listening on %s", cfg.SocketPath)
		go func() {
			if err := socketServer.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				logger.Fatalf("gateway socket serve: %v", err)
			}
		}()
	}
	httpServer := &http.Server{Addr: cfg.Addr, Handler: server.Handler(), ReadHeaderTimeout: 10 * time.Second}
	if active, reason := cfg.DirectStatus(); reason != "" {
		logger.Printf("fnOS direct entry disabled: %s", reason)
	} else if active {
		logger.Printf("fnOS direct token entry enabled at %s", cfg.Addr)
	}
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigCh)
	errCh := make(chan error, 1)
	go func() { errCh <- httpServer.ListenAndServe() }()
	logger.Printf("printd listening on %s (cups=%s)", cfg.Addr, cfg.CUPSServer)
	select {
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			if cfg.AuthMode != "fnos" {
				logger.Fatalf("web listen: %v", err)
			}
			// A bad TCP listener must not take down a functioning fnOS socket.
			logger.Printf("TCP listener unavailable (including HTTP health check); gateway remains available: %v", err)
			<-sigCh
		}
	case <-sigCh:
	}
	logger.Printf("shutting down")
	shutdownCtx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	cancel()
	jobManager.Stop()
	if socketServer != nil {
		_ = socketServer.Shutdown(shutdownCtx)
	}
	_ = httpServer.Shutdown(shutdownCtx)
}

// airprintHost returns the LAN host clients use to reach this instance.
func airprintHost(cfg config.Config) string {
	if v := strings.TrimSpace(cfg.PublicHost); v != "" {
		return v
	}
	return ""
}

// ippPortOf extracts the port from an address such as "0.0.0.0:8631".
func ippPortOf(addr string) string {
	if i := strings.LastIndex(addr, ":"); i >= 0 {
		return addr[i+1:]
	}
	return "8631"
}
