package observability

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/contrib/instrumentation/github.com/gin-gonic/gin/otelgin"
)

func TestNewExportsLogsTracesAndMetricsOverOTLP(t *testing.T) {
	var mu sync.Mutex
	requests := make(map[string]string)
	collector := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		payload, err := io.ReadAll(request.Body)
		if err != nil {
			t.Errorf("read OTLP request: %v", err)
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		requests[request.URL.Path] = string(payload)
		mu.Unlock()
		writer.WriteHeader(http.StatusOK)
	}))
	defer collector.Close()

	t.Setenv("OTEL_LOGS_EXPORTER", "otlp")
	t.Setenv("OTEL_TRACES_EXPORTER", "otlp")
	t.Setenv("OTEL_METRICS_EXPORTER", "otlp")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", collector.URL)

	stack, err := New(context.Background(), Config{
		ServiceName:    "auth-service-test",
		ServiceVersion: "test",
		Environment:    "test",
	})
	if err != nil {
		t.Fatalf("initialize OpenTelemetry: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := stack.Shutdown(ctx); err != nil {
			t.Errorf("shutdown OpenTelemetry: %v", err)
		}
	})

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(otelgin.Middleware(
		"auth-service-test",
		otelgin.WithTracerProvider(stack.TracerProvider),
		otelgin.WithMeterProvider(stack.MeterProvider),
		otelgin.WithPropagators(stack.Propagator),
	))
	router.GET("/api/v1/health", func(ctx *gin.Context) {
		ctx.Status(http.StatusOK)
	})
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/health", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("GET health status = %d, want %d", response.Code, http.StatusOK)
	}

	stack.SlogLogger.Info("auth-telemetry-test-log")
	shutdownContext, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := stack.Shutdown(shutdownContext); err != nil {
		t.Fatalf("flush OpenTelemetry signals: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	for _, path := range []string{"/v1/logs", "/v1/traces", "/v1/metrics"} {
		payload, ok := requests[path]
		if !ok {
			t.Errorf("Collector did not receive %s", path)
			continue
		}
		if !strings.Contains(payload, "auth-service-test") {
			t.Errorf("OTLP payload at %s is missing the service name", path)
		}
	}
	if !strings.Contains(requests["/v1/logs"], "auth-telemetry-test-log") {
		t.Error("OTLP logs payload is missing the test record")
	}
	if !strings.Contains(requests["/v1/metrics"], "http.server.request.duration") {
		t.Error("OTLP metrics payload is missing the HTTP request duration histogram")
	}
}

func TestSignalEnabledRejectsUnsupportedExporters(t *testing.T) {
	t.Setenv("OTEL_LOGS_EXPORTER", "console")
	if _, err := signalEnabled("OTEL_LOGS_EXPORTER"); err == nil {
		t.Fatal("expected unsupported exporter value to fail")
	}
}
