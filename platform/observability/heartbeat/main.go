package main

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"
	"time"

	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	otelmetric "go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/resource"
	semconv "go.opentelemetry.io/otel/semconv/v1.37.0"
)

func run(ctx context.Context) error {
	if os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") == "" && os.Getenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT") == "" {
		return fmt.Errorf("set OTEL_EXPORTER_OTLP_ENDPOINT or OTEL_EXPORTER_OTLP_METRICS_ENDPOINT")
	}
	cadence := os.Getenv("HEARTBEAT_INTERVAL")
	if cadence == "" {
		cadence = "15s"
	}
	interval, err := time.ParseDuration(cadence)
	if err != nil || interval <= 0 {
		return fmt.Errorf("HEARTBEAT_INTERVAL must be a positive duration, got %q", cadence)
	}

	exporter, err := otlpmetrichttp.New(ctx)
	if err != nil {
		return err
	}
	defer func() {
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := exporter.Shutdown(shutdown); err != nil {
			log.Printf("shut down OTLP exporter: %v", err)
		}
	}()

	reader := metric.NewManualReader(metric.WithTemporalitySelector(exporter.Temporality))
	provider := metric.NewMeterProvider(
		metric.WithResource(resource.NewSchemaless(semconv.ServiceName("lab-heartbeat"))),
		metric.WithReader(reader),
	)
	defer provider.Shutdown(context.Background())
	heartbeat, err := provider.Meter("lab-tools/otel-heartbeat").Int64Gauge(
		"lab.heartbeat", otelmetric.WithDescription("A heartbeat emitted by the lab probe"),
	)
	if err != nil {
		return err
	}

	listener, err := net.Listen("tcp", ":8080")
	if err != nil {
		return err
	}
	var lastSuccess atomic.Int64
	mux := http.NewServeMux()
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) {
		if time.Since(time.Unix(0, lastSuccess.Load()))/3 > interval {
			http.Error(w, "no recent successful OTLP export", http.StatusServiceUnavailable)
			return
		}
		fmt.Fprintln(w, "ok")
	})
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	defer server.Close()
	go func() {
		if err := server.Serve(listener); err != nil && err != http.ErrServerClosed {
			log.Printf("serve readiness endpoint: %v", err)
		}
	}()

	emit := func() error {
		exportCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		heartbeat.Record(exportCtx, 1)
		var batch metricdata.ResourceMetrics
		if err := reader.Collect(exportCtx, &batch); err != nil {
			return err
		}
		if err := exporter.Export(exportCtx, &batch); err != nil {
			return err
		}
		lastSuccess.Store(time.Now().UnixNano())
		return nil
	}

	log.Printf("emitting lab.heartbeat every %s", interval)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if err := emit(); err != nil && ctx.Err() == nil {
			log.Printf("export heartbeat: %v", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		log.Fatal(err)
	}
}
