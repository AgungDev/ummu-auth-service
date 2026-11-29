package observability

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	loggerpkg "auth_service/pkg/logger"
	"go.opentelemetry.io/contrib/bridges/otelslog"
	"go.opentelemetry.io/otel/attribute"
	otlploghttp "go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	otlpmetrichttp "go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	otlptracehttp "go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	logsdk "go.opentelemetry.io/otel/sdk/log"
	metricsdk "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	tracesdk "go.opentelemetry.io/otel/sdk/trace"
)

type Config struct {
	ServiceName    string
	ServiceVersion string
	Environment    string
}

type Stack struct {
	SlogLogger     *slog.Logger
	Logger         loggerpkg.Logger
	TracerProvider *tracesdk.TracerProvider
	MeterProvider  *metricsdk.MeterProvider
	Propagator     propagation.TextMapPropagator

	loggerProvider *logsdk.LoggerProvider
}

func New(ctx context.Context, cfg Config) (*Stack, error) {
	cfg.ServiceName = strings.TrimSpace(cfg.ServiceName)
	if cfg.ServiceName == "" {
		return nil, errors.New("service name is required")
	}

	logsEnabled, err := signalEnabled("OTEL_LOGS_EXPORTER")
	if err != nil {
		return nil, err
	}
	tracesEnabled, err := signalEnabled("OTEL_TRACES_EXPORTER")
	if err != nil {
		return nil, err
	}
	metricsEnabled, err := signalEnabled("OTEL_METRICS_EXPORTER")
	if err != nil {
		return nil, err
	}

	res, err := resource.New(ctx,
		resource.WithFromEnv(),
		resource.WithTelemetrySDK(),
		resource.WithAttributes(
			attribute.String("service.name", cfg.ServiceName),
			attribute.String("service.version", cfg.ServiceVersion),
			attribute.String("deployment.environment.name", cfg.Environment),
		),
	)
	if err != nil {
		return nil, fmt.Errorf("create OpenTelemetry resource: %w", err)
	}

	var logExporter logsdk.Exporter
	var metricExporter metricsdk.Exporter
	var traceExporter tracesdk.SpanExporter
	shutdownExporters := func() error {
		var shutdownErrors []error
		if logExporter != nil {
			if err := logExporter.Shutdown(ctx); err != nil {
				shutdownErrors = append(shutdownErrors, fmt.Errorf("shutdown OTLP logs exporter: %w", err))
			}
		}
		if metricExporter != nil {
			if err := metricExporter.Shutdown(ctx); err != nil {
				shutdownErrors = append(shutdownErrors, fmt.Errorf("shutdown OTLP metrics exporter: %w", err))
			}
		}
		if traceExporter != nil {
			if err := traceExporter.Shutdown(ctx); err != nil {
				shutdownErrors = append(shutdownErrors, fmt.Errorf("shutdown OTLP traces exporter: %w", err))
			}
		}
		return errors.Join(shutdownErrors...)
	}

	if logsEnabled {
		logExporter, err = otlploghttp.New(ctx)
		if err != nil {
			return nil, errors.Join(fmt.Errorf("create OTLP logs exporter: %w", err), shutdownExporters())
		}
	}
	if metricsEnabled {
		metricExporter, err = otlpmetrichttp.New(ctx)
		if err != nil {
			return nil, errors.Join(fmt.Errorf("create OTLP metrics exporter: %w", err), shutdownExporters())
		}
	}
	if tracesEnabled {
		traceExporter, err = otlptracehttp.New(ctx)
		if err != nil {
			return nil, errors.Join(fmt.Errorf("create OTLP traces exporter: %w", err), shutdownExporters())
		}
	}

	logOptions := []logsdk.LoggerProviderOption{logsdk.WithResource(res)}
	if logExporter != nil {
		logOptions = append(logOptions, logsdk.WithProcessor(logsdk.NewBatchProcessor(logExporter)))
	}
	loggerProvider := logsdk.NewLoggerProvider(logOptions...)

	metricOptions := []metricsdk.Option{metricsdk.WithResource(res)}
	if metricExporter != nil {
		reader := metricsdk.NewPeriodicReader(metricExporter, metricsdk.WithInterval(15*time.Second))
		metricOptions = append(metricOptions, metricsdk.WithReader(reader))
	}
	meterProvider := metricsdk.NewMeterProvider(metricOptions...)

	traceOptions := []tracesdk.TracerProviderOption{tracesdk.WithResource(res)}
	if traceExporter != nil {
		traceOptions = append(traceOptions, tracesdk.WithBatcher(traceExporter))
	}
	tracerProvider := tracesdk.NewTracerProvider(traceOptions...)

	handlers := []slog.Handler{
		slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
			AddSource: false,
			Level:     logLevel(cfg.Environment),
		}),
	}
	if logExporter != nil {
		handlers = append(handlers, otelslog.NewHandler(
			cfg.ServiceName,
			otelslog.WithLoggerProvider(loggerProvider),
		))
	}
	structuredLogger := slog.New(&multiHandler{handlers: handlers})
	appLogger, err := loggerpkg.NewLoggerWithSlog(
		structuredLogger,
		cfg.ServiceName,
		cfg.ServiceVersion,
		cfg.Environment,
	)
	if err != nil {
		stack := &Stack{
			loggerProvider: loggerProvider,
			MeterProvider:  meterProvider,
			TracerProvider: tracerProvider,
		}
		return nil, errors.Join(fmt.Errorf("create application logger: %w", err), stack.Shutdown(ctx))
	}

	return &Stack{
		SlogLogger:     structuredLogger,
		Logger:         appLogger,
		TracerProvider: tracerProvider,
		MeterProvider:  meterProvider,
		Propagator: propagation.NewCompositeTextMapPropagator(
			propagation.TraceContext{},
			propagation.Baggage{},
		),
		loggerProvider: loggerProvider,
	}, nil
}

func (stack *Stack) Shutdown(ctx context.Context) error {
	return errors.Join(
		stack.loggerProvider.Shutdown(ctx),
		stack.MeterProvider.Shutdown(ctx),
		stack.TracerProvider.Shutdown(ctx),
	)
}

func signalEnabled(name string) (bool, error) {
	value := strings.ToLower(strings.TrimSpace(os.Getenv(name)))
	switch value {
	case "", "none":
		return false, nil
	case "otlp":
		return true, nil
	default:
		return false, fmt.Errorf("unsupported %s value %q: expected otlp or none", name, value)
	}
}

func logLevel(environment string) slog.Level {
	if strings.EqualFold(strings.TrimSpace(environment), "production") {
		return slog.LevelWarn
	}
	return slog.LevelDebug
}

type multiHandler struct {
	handlers []slog.Handler
}

func (handler *multiHandler) Enabled(ctx context.Context, level slog.Level) bool {
	for _, wrapped := range handler.handlers {
		if wrapped.Enabled(ctx, level) {
			return true
		}
	}
	return false
}

func (handler *multiHandler) Handle(ctx context.Context, record slog.Record) error {
	var handlerErrors []error
	for _, wrapped := range handler.handlers {
		if wrapped.Enabled(ctx, record.Level) {
			if err := wrapped.Handle(ctx, record.Clone()); err != nil {
				handlerErrors = append(handlerErrors, err)
			}
		}
	}
	return errors.Join(handlerErrors...)
}

func (handler *multiHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	handlers := make([]slog.Handler, 0, len(handler.handlers))
	for _, wrapped := range handler.handlers {
		handlers = append(handlers, wrapped.WithAttrs(attrs))
	}
	return &multiHandler{handlers: handlers}
}

func (handler *multiHandler) WithGroup(name string) slog.Handler {
	handlers := make([]slog.Handler, 0, len(handler.handlers))
	for _, wrapped := range handler.handlers {
		handlers = append(handlers, wrapped.WithGroup(name))
	}
	return &multiHandler{handlers: handlers}
}
