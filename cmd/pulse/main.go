package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/souzavinny/pulse/internal/api"
	"github.com/souzavinny/pulse/internal/config"
	"github.com/souzavinny/pulse/internal/monitor"
	"github.com/souzavinny/pulse/internal/store"
)

const shutdownTimeout = 10 * time.Second

func main() {
	if err := run(); err != nil {
		slog.Error("pulse: fatal", "err", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	slog.SetDefault(logger)

	st := store.New(cfg.HistorySize, cfg.MaxTargets)
	checker := monitor.NewChecker(cfg.AllowInternalTargets, cfg.WorkerCount)
	svc := monitor.NewService(st, checker, monitor.Options{
		Workers:         cfg.WorkerCount,
		Tick:            cfg.SchedulerTick,
		DefaultInterval: cfg.DefaultInterval,
		DefaultTimeout:  cfg.DefaultTimeout,
		Logger:          logger,
	})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	svc.Start(ctx)
	defer svc.Stop()

	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           api.NewServer(svc, logger),
		ReadHeaderTimeout: 5 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("pulse: listening", "addr", srv.Addr, "allow_internal", cfg.AllowInternalTargets)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case <-ctx.Done():
		logger.Info("pulse: signal received, shutting down")
	case err := <-errCh:
		return fmt.Errorf("http server: %w", err)
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("server shutdown: %w", err)
	}
	return nil
}
