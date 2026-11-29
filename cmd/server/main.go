package main

import (
	"auth_service/internal/config"
	"auth_service/internal/observability"
	httpServer "auth_service/internal/transport"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/github.com/gin-gonic/gin/otelgin"
)

func main() {
	if err := run(); err != nil {
		os.Exit(1)
	}
}

func run() (runErr error) {
	cfg, err := config.GetConfig()
	if err != nil {
		slog.Error("failed to load configuration", "error", err)
		return fmt.Errorf("load configuration: %w", err)
	}

	telemetry, err := observability.New(context.Background(), observability.Config{
		ServiceName:    cfg.AppConfig.ServiceName,
		ServiceVersion: cfg.AppConfig.Version,
		Environment:    cfg.AppConfig.Environment,
	})
	if err != nil {
		slog.Error("failed to initialize observability", "error", err)
		return fmt.Errorf("initialize observability: %w", err)
	}

	slog.SetDefault(telemetry.SlogLogger)
	defer func() {
		if runErr != nil {
			slog.Error("Auth service stopped", "error", runErr)
		}
		shutdownContext, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := telemetry.Shutdown(shutdownContext); err != nil {
			slog.Error("failed to shut down observability", "error", err)
			runErr = errors.Join(runErr, fmt.Errorf("shutdown observability: %w", err))
		}
	}()

	httpMiddleware := otelgin.Middleware(
		cfg.AppConfig.ServiceName,
		otelgin.WithTracerProvider(telemetry.TracerProvider),
		otelgin.WithMeterProvider(telemetry.MeterProvider),
		otelgin.WithPropagators(telemetry.Propagator),
	)
	server, err := httpServer.NewServer(cfg, httpServer.Dependencies{
		Logger:         telemetry.Logger,
		SlogLogger:     telemetry.SlogLogger,
		HTTPMiddleware: httpMiddleware,
	})
	if err != nil {
		return fmt.Errorf("initialize server: %w", err)
	}
	defer func() {
		if err := server.Close(); err != nil {
			runErr = errors.Join(runErr, fmt.Errorf("close database: %w", err))
		}
	}()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := server.Run(ctx); err != nil {
		return fmt.Errorf("run Auth service: %w", err)
	}
	return nil
}
