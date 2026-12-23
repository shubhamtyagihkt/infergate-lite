// Command infergate is an OpenAI-compatible gateway for local inference backends.
package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/shubhamtyagihkt/infergate-lite/internal/config"
	"github.com/shubhamtyagihkt/infergate-lite/internal/proxy"
	"github.com/shubhamtyagihkt/infergate-lite/internal/reqlog"
)

func main() {
	configPath := flag.String("config", "config.yaml", "path to the config file")
	flag.Parse()

	cfg, err := config.Load(*configPath)
	if err != nil {
		log.Fatalf("infergate: %v", err)
	}

	store, err := reqlog.Open(cfg.LogDB)
	if err != nil {
		log.Fatalf("infergate: open request log %q: %v", cfg.LogDB, err)
	}
	logger := reqlog.NewLogger(store, cfg.LogBuffer)

	// No WriteTimeout: it would cut off long generations. Per-request
	// deadlines come from each backend's configured timeout instead.
	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           proxy.New(cfg, nil, logger).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			log.Printf("infergate: shutdown: %v", err)
		}
	}()

	log.Printf("infergate: listening on %s", cfg.Listen)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("infergate: %v", err)
	}
	// ListenAndServe returns as soon as Shutdown starts; wait for in-flight
	// requests to drain before exiting.
	<-shutdownDone

	// Requests have drained, so everything they logged is queued: write it out.
	flushCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := logger.Close(flushCtx); err != nil {
		log.Printf("infergate: flushing request log: %v", err)
	}
	if n := logger.Dropped(); n > 0 {
		log.Printf("infergate: %d request log rows were dropped (buffer full)", n)
	}
	if err := store.Close(); err != nil {
		log.Printf("infergate: closing request log: %v", err)
	}
}
