package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"os/signal"
	"syscall"
	"time"

	"github.com/ykhrustalev/device-watch/internal/config"
	"github.com/ykhrustalev/device-watch/internal/probe"
	"github.com/ykhrustalev/device-watch/internal/store"
	"github.com/ykhrustalev/device-watch/internal/watcher"
	"github.com/ykhrustalev/device-watch/internal/web"
)

func main() {
	cfgPath := flag.String("config", "/etc/device-watch/config.json", "Path to JSON config file")
	flag.Parse()

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		log.Fatalf("load config: %v", err)
	}

	st, err := store.Open(cfg.DBPath)
	if err != nil {
		log.Fatalf("open db: %v", err)
	}
	defer st.Close()

	if err := st.SyncConfigDevices(cfg.Devices, time.Now().UTC()); err != nil {
		log.Fatalf("sync devices: %v", err)
	}

	var lanProber watcher.LANProber
	if cfg.Interface != "" {
		lanProber = &probe.ARPProber{IfaceName: cfg.Interface}
	}
	var tsProber watcher.TSProber
	if cfg.TailscaleBin != "" {
		tsProber = &probe.TailscaleProber{Bin: cfg.TailscaleBin}
	}

	w := watcher.New(cfg, st, lanProber, tsProber)
	srvHandler, err := web.NewServer(cfg, st, w)
	if err != nil {
		log.Fatalf("init web server: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	go w.Run(ctx)

	httpSrv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           srvHandler,
		ReadHeaderTimeout: 5 * time.Second,
	}

	go func() {
		<-ctx.Done()
		shCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shCtx)
	}()

	log.Printf("device-watch listening on %s (interface=%s poll=%ds db=%s)",
		cfg.Listen, cfg.Interface, cfg.PollIntervalSec, cfg.DBPath)
	if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("http server: %v", err)
	}
}
