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
)

func main() {
	configPath := flag.String("config", "config.yaml", "path to the config file")
	flag.Parse()

	cfg, err := config.Load(*configPath)
	if err != nil {
		log.Fatalf("infergate: %v", err)
	}

	// No WriteTimeout: it would cut off long generations. Per-request
	// deadlines come from each backend's configured timeout instead.
	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           proxy.New(cfg, nil).Handler(),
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
}
