package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/cffa-as/xfetch-social/internal/browser"
	"github.com/cffa-as/xfetch-social/internal/config"
	"github.com/cffa-as/xfetch-social/internal/fetch"
	"github.com/cffa-as/xfetch-social/internal/httpapi"
	"github.com/cffa-as/xfetch-social/internal/session"
)

func main() {
	var configPath string
	flag.StringVar(&configPath, "config", "", "path to YAML config file")
	flag.Parse()
	if configPath == "" {
		log.Fatal("-config is required")
	}

	cfg, err := config.Load(configPath)
	if err != nil {
		log.Fatal(err)
	}

	browserManager := browser.New(cfg)
	if err := browserManager.Start(); err != nil {
		log.Fatal(err)
	}

	sessions := session.New(cfg)
	sessions.StartCleanup()

	svc := fetch.New(cfg, browserManager, sessions)
	handler := httpapi.NewHandler(svc, cfg.Token)
	server := &http.Server{
		Addr:              cfg.Bind,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		errCh <- server.ListenAndServe()
	}()
	logJSON("info", "xfetch-social started", map[string]interface{}{"bind": cfg.Bind})

	watchdogErr := browserManager.Watch(ctx, 15*time.Second, 3*time.Second, 2)
	var serveErr error
	var watchdogFailure error
	select {
	case <-ctx.Done():
	case serveErr = <-errCh:
		if !errors.Is(serveErr, http.ErrServerClosed) {
			logJSON("error", "http server stopped", map[string]interface{}{"error": serveErr.Error()})
		}
	case watchdogFailure = <-watchdogErr:
		logJSON("error", "browser watchdog failed", map[string]interface{}{"error": watchdogFailure.Error()})
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	_ = server.Shutdown(shutdownCtx)
	cancel()
	sessions.Stop()
	_ = browserManager.Close()

	if watchdogFailure != nil || (serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed)) {
		os.Exit(1)
	}
}

func logJSON(level, msg string, fields map[string]interface{}) {
	entry := map[string]interface{}{
		"ts":    time.Now().UTC().Format(time.RFC3339Nano),
		"level": level,
		"msg":   msg,
	}
	for k, v := range fields {
		entry[k] = v
	}
	if line, err := json.Marshal(entry); err == nil {
		fmt.Fprintln(os.Stderr, string(line))
	}
}
