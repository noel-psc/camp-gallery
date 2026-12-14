package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		client := http.Client{Timeout: 4 * time.Second}
		response, err := client.Get("http://127.0.0.1:8000/healthz")
		if err != nil {
			os.Exit(1)
		}
		response.Body.Close()
		if response.StatusCode != 200 {
			os.Exit(1)
		}
		return
	}
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)
	cfg, err := loadConfig()
	if err != nil {
		logger.Error("configuration invalid", "error", err)
		os.Exit(1)
	}
	if len(os.Args) > 1 && os.Args[1] == "works-oss" {
		if len(os.Args) != 3 {
			logger.Error("works-oss upgrade|inventory|copy|verify")
			os.Exit(2)
		}
		if os.Args[2] == "upgrade" {
			db, _, err := openStore(cfg)
			if err != nil {
				logger.Error("升级失败", "error", err)
				os.Exit(1)
			}
			db.Close()
			return
		}
		o, materials, err := configuredObjects()
		if err == nil && os.Args[2] != "inventory" {
			err = o.checkPrivate()
			if err == nil {
				err = materials.checkPrivate()
			}
		}
		if err == nil {
			err = migrateWorks(context.Background(), cfg.DataDir, os.Args[2], o, materials)
		}
		if err != nil {
			logger.Error("作品迁移未完成", "error", err)
			os.Exit(1)
		}
		return
	}
	app, err := NewApp(cfg, logger)
	if err != nil {
		logger.Error("startup failed", "error", err)
		os.Exit(1)
	}
	defer app.Close()
	if strings.HasPrefix(cfg.PublicBaseURL, "http://") {
		logger.Warn("PUBLIC_BASE_URL uses HTTP; traffic is not encrypted", "public_base_url", cfg.PublicBaseURL)
	}
	server := &http.Server{Addr: cfg.Addr, Handler: app, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 60 * time.Second, WriteTimeout: 60 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10}
	server.RegisterOnShutdown(app.live.stop)
	stopping, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-stopping.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := server.Shutdown(ctx); err != nil {
			logger.Warn("forced shutdown", "error", err)
			server.Close()
		}
	}()
	logger.Info("SWEET camp started", "version", version, "listen", cfg.Addr, "require_https", cfg.RequireHTTPS, "upload_slots", cfg.MaxConcurrentUploads, "queue_capacity", cfg.MaxQueuedUploads, "upload_mbps", cfg.UploadBytesPerSecond*8/1000000, "download_mbps", cfg.DownloadBytesPerSecond*8/1000000)
	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		logger.Error("server stopped", "error", err)
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	<-shutdownDone
}
