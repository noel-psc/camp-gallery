package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"sweet-camp/internal/app"
	"sweet-camp/internal/cli"
	"sweet-camp/internal/config"
)

func keyring(ctx context.Context, site, user string) (string, error) {
	value, err := exec.CommandContext(ctx, "secret-tool", "lookup", "application", "camp-gallery", "site", site, "user", user).Output()
	if err != nil {
		return "", fmt.Errorf("无法读取 %s 的 %s 密码，请按 README 的在线管理说明配置并解锁系统密钥环", site, user)
	}
	return strings.TrimSuffix(string(value), "\n"), nil
}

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
	if len(os.Args) > 1 && os.Args[1] != "works-oss" {
		if err := cli.Run(context.Background(), os.Args[1:], os.Stdin, os.Stdout, keyring); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)
	cfg, err := config.Load()
	if err != nil {
		logger.Error("configuration invalid", "error", err)
		os.Exit(1)
	}
	if len(os.Args) > 1 && os.Args[1] == "works-oss" {
		if len(os.Args) < 3 || len(os.Args) > 4 || (os.Args[2] == "upgrade" && len(os.Args) != 3) {
			logger.Error(app.WorksOSSUsage)
			os.Exit(2)
		}
		if err := app.ManageWorks(context.Background(), cfg, os.Args[2], os.Args[3:]...); err != nil {
			logger.Error("文件迁移未完成", "error", err)
			os.Exit(1)
		}
		return
	}
	site, err := app.NewApp(cfg, logger)
	if err != nil {
		logger.Error("startup failed", "error", err)
		os.Exit(1)
	}
	defer site.Close()
	if strings.HasPrefix(cfg.PublicBaseURL, "http://") {
		logger.Warn("PUBLIC_BASE_URL uses HTTP; traffic is not encrypted", "public_base_url", cfg.PublicBaseURL)
	}
	server := &http.Server{Addr: cfg.Addr, Handler: site, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 60 * time.Second, WriteTimeout: 60 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10}
	server.RegisterOnShutdown(site.StopLive)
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
	logger.Info("SWEET camp started", "version", app.Version, "listen", cfg.Addr, "require_https", cfg.RequireHTTPS, "upload_slots", cfg.MaxConcurrentUploads, "queue_capacity", cfg.MaxQueuedUploads, "upload_mbps", cfg.UploadBytesPerSecond*8/1000000, "download_mbps", cfg.DownloadBytesPerSecond*8/1000000)
	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		logger.Error("server stopped", "error", err)
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	<-shutdownDone
}
