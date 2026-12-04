package telemetry

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	otelmetric "go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/resource"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
)

// Metric instrument names emitted to OpenTelemetry.
// See doc.go for the exact Prometheus series names produced by the OTel
// Collector prometheus_remote_write exporter.
const (
	MetricRuns                       = "labexp_runs"
	MetricSeedsExecuted              = "labexp_seeds_executed"
	MetricRunDurationSeconds         = "labexp_run_duration_seconds"
	MetricRunPeakMemoryBytes         = "labexp_run_peak_memory_bytes"
	MetricRunCPUSeconds              = "labexp_run_cpu_seconds"
	MetricExperimentLastStatus       = "labexp_experiment_last_status"
	MetricExperimentLastRunTimestamp = "labexp_experiment_last_run_timestamp_seconds"
	MetricExperimentSeedCursor       = "labexp_experiment_seed_cursor"
	MetricQueueDepth                 = "labexp_queue_depth"
	MetricItemQuarantined            = "labexp_item_quarantined"
	MetricRotationCycle              = "labexp_rotation_cycle"
	MetricBudgetUtilizationRatio     = "labexp_budget_utilization_ratio"
	MetricDaemonHeartbeat            = "labexp_daemon_heartbeat"
)

const (
	defaultServiceName   = "labexp"
	defaultExportTimeout = 10 * time.Second
	defaultMeterName     = "github.com/nickstrad/lab-tools/labexp/internal/telemetry"
	maxRedactedErrorLen  = 512
)

var durationBuckets = []float64{
	0.1, 0.5, 1, 5, 15, 30, 60, 120, 300, 600, 1800, 3600, 14400, 28800,
}

// DurationBuckets returns a defensive copy of the explicit histogram bucket
// boundaries (in seconds) used for labexp_run_duration_seconds.
func DurationBuckets() []float64 {
	out := make([]float64, len(durationBuckets))
	copy(out, durationBuckets)
	return out
}

// OTELConfig configures OTELEmitter.
type OTELConfig struct {
	// Endpoint is the OTLP/HTTP endpoint URL, e.g. "http://127.0.0.1:4318" or
	// "http://127.0.0.1:4318/v1/metrics". Must use http or https with a non-empty
	// host and no userinfo, query, or fragment.
	Endpoint string
	// ServiceName sets the OTel service.name resource attribute (default "labexp").
	ServiceName string
	// ExportInterval enables periodic background exports when > 0. When 0,
	// metrics are exported only when Flush or Close is called.
	ExportInterval time.Duration
	// ExportTimeout bounds each OTLP HTTP export call (default 10s).
	ExportTimeout time.Duration
	// Headers optionally attaches static HTTP headers to OTLP requests. Header
	// values are redacted from returned transport errors.
	Headers map[string]string
	// Now optionally supplies a clock for defaulting zero RunRecord.FinishedAt.
	Now func() time.Time
}

// ValidateEndpointURL validates an OTLP/HTTP endpoint URL and normalizes its
// path to "/v1/metrics" when empty or "/".
func ValidateEndpointURL(raw string) (*url.URL, error) {
	if raw == "" {
		return nil, fmt.Errorf("%w: endpoint URL is required", ErrInvalidConfig)
	}
	if strings.ContainsAny(raw, " \t\r\n\x00") {
		return nil, fmt.Errorf("%w: endpoint URL contains whitespace or control characters", ErrInvalidConfig)
	}
	if strings.Contains(raw, "?") {
		return nil, fmt.Errorf("%w: endpoint URL must not contain a query string", ErrInvalidConfig)
	}
	if strings.Contains(raw, "#") {
		return nil, fmt.Errorf("%w: endpoint URL must not contain a fragment", ErrInvalidConfig)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid endpoint URL: %v", ErrInvalidConfig, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("%w: endpoint scheme must be http or https, got %q", ErrInvalidConfig, u.Scheme)
	}
	u.Scheme = scheme
	if u.User != nil {
		return nil, fmt.Errorf("%w: endpoint URL must not contain userinfo", ErrInvalidConfig)
	}
	if u.Host == "" || u.Hostname() == "" {
		return nil, fmt.Errorf("%w: endpoint URL must include a non-empty host", ErrInvalidConfig)
	}
	if portStr := u.Port(); portStr != "" {
		port, err := strconv.Atoi(portStr)
		if err != nil || port < 1 || port > 65535 {
			return nil, fmt.Errorf("%w: endpoint URL has invalid port %q", ErrInvalidConfig, portStr)
		}
	}
	if u.RawQuery != "" {
		return nil, fmt.Errorf("%w: endpoint URL must not contain a query string", ErrInvalidConfig)
	}
	if u.Fragment != "" {
		return nil, fmt.Errorf("%w: endpoint URL must not contain a fragment", ErrInvalidConfig)
	}
	if u.Path == "" || u.Path == "/" {
		u.Path = "/v1/metrics"
	}
	return u, nil
}

func cumulativeTemporality(sdkmetric.InstrumentKind) metricdata.Temporality {
	return metricdata.CumulativeTemporality
}

// OTELEmitter exports labexp metrics through the OpenTelemetry Go SDK over
// OTLP/HTTP using cumulative temporality and strictly bounded labels.
type OTELEmitter struct {
	mu            sync.RWMutex
	exportMu      sync.Mutex
	closed        bool
	exportTimeout time.Duration
	headers       map[string]string
	now           func() time.Time

	provider     *sdkmetric.MeterProvider
	manualReader *sdkmetric.ManualReader
	exporter     sdkmetric.Exporter

	runsCounter           otelmetric.Int64Counter
	seedsCounter          otelmetric.Int64Counter
	durationHistogram     otelmetric.Float64Histogram
	peakMemoryGauge       otelmetric.Int64Gauge
	cpuSecondsCounter     otelmetric.Float64Counter
	lastStatusGauge       otelmetric.Int64Gauge
	lastRunTimestampGauge otelmetric.Float64Gauge
	seedCursorGauge       otelmetric.Int64Gauge
	queueDepthGauge       otelmetric.Int64Gauge
	itemQuarantinedGauge  otelmetric.Int64Gauge
	rotationCycleGauge    otelmetric.Int64Gauge
	budgetUtilGauge       otelmetric.Float64Gauge
	heartbeatGauge        otelmetric.Int64Gauge
}

// NewOTELEmitter constructs an OTELEmitter configured to export cumulative
// metrics to an OTLP/HTTP endpoint.
func NewOTELEmitter(ctx context.Context, cfg OTELConfig) (*OTELEmitter, error) {
	u, err := ValidateEndpointURL(cfg.Endpoint)
	if err != nil {
		return nil, err
	}
	if cfg.ExportInterval < 0 {
		return nil, fmt.Errorf("%w: export interval must be >= 0", ErrInvalidConfig)
	}
	if cfg.ExportTimeout < 0 {
		return nil, fmt.Errorf("%w: export timeout must be >= 0", ErrInvalidConfig)
	}

	serviceName := strings.TrimSpace(cfg.ServiceName)
	if serviceName == "" {
		serviceName = defaultServiceName
	}
	if _, err := domain.CleanLine("service_name", serviceName, MaxAttrValueLen); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}

	exportTimeout := cfg.ExportTimeout
	if exportTimeout == 0 {
		exportTimeout = defaultExportTimeout
	}
	httpClient, err := newOTELHTTPClient(u.Scheme, exportTimeout)
	if err != nil {
		return nil, err
	}

	var headers map[string]string
	if len(cfg.Headers) > 0 {
		headers = make(map[string]string, len(cfg.Headers))
		for k, v := range cfg.Headers {
			if _, err := domain.CleanLine("header key", k, MaxAttrValueLen); err != nil || strings.TrimSpace(k) == "" {
				return nil, fmt.Errorf("%w: invalid header key", ErrInvalidConfig)
			}
			if _, err := domain.CleanLine("header value", v, domain.MaxLineLen); err != nil {
				return nil, fmt.Errorf("%w: invalid header value for %q", ErrInvalidConfig, k)
			}
			headers[k] = v
		}
	}

	opts := []otlpmetrichttp.Option{
		otlpmetrichttp.WithEndpoint(u.Host),
		otlpmetrichttp.WithURLPath(u.Path),
		otlpmetrichttp.WithHTTPClient(httpClient),
		otlpmetrichttp.WithTemporalitySelector(cumulativeTemporality),
		// Disable SDK-internal retry storms so telemetry backpressure cannot
		// stall core runs; daemon periodic export or caller retries handle
		// transient collector downtime cleanly.
		otlpmetrichttp.WithRetry(otlpmetrichttp.RetryConfig{Enabled: false}),
	}
	if u.Scheme == "http" {
		opts = append(opts, otlpmetrichttp.WithInsecure())
	}
	if len(headers) > 0 {
		opts = append(opts, otlpmetrichttp.WithHeaders(maps.Clone(headers)))
	}

	exporter, err := otlpmetrichttp.New(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("create OTLP HTTP metric exporter: %w", redactError(err, headers))
	}

	var reader sdkmetric.Reader
	var manualReader *sdkmetric.ManualReader
	if cfg.ExportInterval > 0 {
		reader = sdkmetric.NewPeriodicReader(
			exporter,
			sdkmetric.WithInterval(cfg.ExportInterval),
			sdkmetric.WithTimeout(exportTimeout),
		)
	} else {
		manualReader = sdkmetric.NewManualReader(
			sdkmetric.WithTemporalitySelector(cumulativeTemporality),
		)
		reader = manualReader
	}

	emitter, err := newOTELEmitter(reader, manualReader, exporter, serviceName, exportTimeout, headers, cfg.Now)
	if err != nil {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = exporter.Shutdown(shutdownCtx)
		return nil, err
	}
	return emitter, nil
}

// newOTELEmitterWithManualReader creates an OTELEmitter backed exclusively by
// an in-memory ManualReader for deterministic unit and property tests.
func newOTELEmitterWithManualReader(reader *sdkmetric.ManualReader, serviceName string, now func() time.Time) (*OTELEmitter, error) {
	if reader == nil {
		return nil, fmt.Errorf("%w: manual reader is required", ErrInvalidConfig)
	}
	if strings.TrimSpace(serviceName) == "" {
		serviceName = defaultServiceName
	}
	return newOTELEmitter(reader, reader, nil, serviceName, defaultExportTimeout, nil, now)
}

func newOTELEmitter(
	reader sdkmetric.Reader,
	manualReader *sdkmetric.ManualReader,
	exporter sdkmetric.Exporter,
	serviceName string,
	exportTimeout time.Duration,
	headers map[string]string,
	now func() time.Time,
) (*OTELEmitter, error) {
	if now == nil {
		now = time.Now
	}
	res := resource.NewSchemaless(attribute.String("service.name", serviceName))
	provider := sdkmetric.NewMeterProvider(
		sdkmetric.WithResource(res),
		sdkmetric.WithReader(reader),
	)
	meter := provider.Meter(defaultMeterName)

	runsCounter, err := meter.Int64Counter(
		MetricRuns,
		otelmetric.WithDescription("Total completed experiment runs by repo, experiment, kind, backend, and outcome"),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricRuns, err)
	}
	seedsCounter, err := meter.Int64Counter(
		MetricSeedsExecuted,
		otelmetric.WithDescription("Total parsed experiment seeds executed by repo, experiment, and outcome"),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricSeedsExecuted, err)
	}
	durationHistogram, err := meter.Float64Histogram(
		MetricRunDurationSeconds,
		otelmetric.WithDescription("Completed experiment run duration in seconds"),
		otelmetric.WithExplicitBucketBoundaries(durationBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricRunDurationSeconds, err)
	}
	peakMemoryGauge, err := meter.Int64Gauge(
		MetricRunPeakMemoryBytes,
		otelmetric.WithDescription("Latest measured peak RSS in bytes for an experiment run"),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricRunPeakMemoryBytes, err)
	}
	cpuSecondsCounter, err := meter.Float64Counter(
		MetricRunCPUSeconds,
		otelmetric.WithDescription("Cumulative CPU seconds consumed by experiment runs"),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricRunCPUSeconds, err)
	}
	lastStatusGauge, err := meter.Int64Gauge(
		MetricExperimentLastStatus,
		otelmetric.WithDescription("Latest experiment run status (1=passed, 0=failed, -1=incomplete/canceled/infra_error)"),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricExperimentLastStatus, err)
	}
	lastRunTimestampGauge, err := meter.Float64Gauge(
		MetricExperimentLastRunTimestamp,
		otelmetric.WithDescription("Unix timestamp in seconds when the experiment last finished"),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricExperimentLastRunTimestamp, err)
	}
	seedCursorGauge, err := meter.Int64Gauge(
		MetricExperimentSeedCursor,
		otelmetric.WithDescription("Contiguous seed cursor reached for an experiment"),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricExperimentSeedCursor, err)
	}
	queueDepthGauge, err := meter.Int64Gauge(
		MetricQueueDepth,
		otelmetric.WithDescription("Current scheduler queue depth by state"),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricQueueDepth, err)
	}
	itemQuarantinedGauge, err := meter.Int64Gauge(
		MetricItemQuarantined,
		otelmetric.WithDescription("1 while an item is quarantined or on probation, else 0"),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricItemQuarantined, err)
	}
	rotationCycleGauge, err := meter.Int64Gauge(
		MetricRotationCycle,
		otelmetric.WithDescription("Current rotation cycle number of the cycle scheduler"),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricRotationCycle, err)
	}
	budgetUtilGauge, err := meter.Float64Gauge(
		MetricBudgetUtilizationRatio,
		otelmetric.WithDescription("Scheduler budget utilization ratio by resource"),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricBudgetUtilizationRatio, err)
	}
	heartbeatGauge, err := meter.Int64Gauge(
		MetricDaemonHeartbeat,
		otelmetric.WithDescription("Daemon liveness heartbeat (always 1)"),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricDaemonHeartbeat, err)
	}

	return &OTELEmitter{
		exportTimeout:         exportTimeout,
		headers:               headers,
		now:                   now,
		provider:              provider,
		manualReader:          manualReader,
		exporter:              exporter,
		runsCounter:           runsCounter,
		seedsCounter:          seedsCounter,
		durationHistogram:     durationHistogram,
		peakMemoryGauge:       peakMemoryGauge,
		cpuSecondsCounter:     cpuSecondsCounter,
		lastStatusGauge:       lastStatusGauge,
		lastRunTimestampGauge: lastRunTimestampGauge,
		seedCursorGauge:       seedCursorGauge,
		queueDepthGauge:       queueDepthGauge,
		itemQuarantinedGauge:  itemQuarantinedGauge,
		rotationCycleGauge:    rotationCycleGauge,
		budgetUtilGauge:       budgetUtilGauge,
		heartbeatGauge:        heartbeatGauge,
	}, nil
}

type attrPair struct {
	key string
	val string
}

func buildAllowedAttributes(pairs ...attrPair) []attribute.KeyValue {
	m := make(map[string]string, len(pairs))
	out := make([]attribute.KeyValue, 0, len(pairs))
	for _, p := range pairs {
		domain.Assertf(IsAllowedAttributeKey(p.key), "attribute key %q not in static allowlist", p.key)
		trimmed := strings.TrimSpace(p.val)
		m[p.key] = trimmed
		out = append(out, attribute.String(p.key, trimmed))
	}
	err := ValidateAttributes(m)
	domain.Assertf(err == nil, "validated attributes invariant failed: %v", err)
	return out
}

// RecordRun records all run-scoped metrics for a completed experiment run.
func (e *OTELEmitter) RecordRun(ctx context.Context, rec RunRecord) error {
	if err := rec.Validate(); err != nil {
		return err
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.closed {
		return ErrClosed
	}

	repo := strings.TrimSpace(rec.Repo)
	exp := strings.TrimSpace(rec.Experiment)
	kind := string(rec.Kind)
	backend := string(rec.Backend)
	outcome := string(rec.Status)

	finishedAt := rec.FinishedAt
	if finishedAt.IsZero() {
		finishedAt = e.now()
	}
	finishedAt = finishedAt.UTC()
	tsSec := float64(finishedAt.Unix()) + float64(finishedAt.Nanosecond())/1e9

	runAttrs := buildAllowedAttributes(
		attrPair{AttrRepo, repo},
		attrPair{AttrExperiment, exp},
		attrPair{AttrKind, kind},
		attrPair{AttrBackend, backend},
		attrPair{AttrOutcome, outcome},
	)
	e.runsCounter.Add(ctx, 1, otelmetric.WithAttributes(runAttrs...))

	if rec.SeedsPassed > 0 {
		seedAttrs := buildAllowedAttributes(
			attrPair{AttrRepo, repo},
			attrPair{AttrExperiment, exp},
			attrPair{AttrOutcome, SeedOutcomePassed},
		)
		e.seedsCounter.Add(ctx, rec.SeedsPassed, otelmetric.WithAttributes(seedAttrs...))
	}
	if rec.SeedsFailed > 0 {
		seedAttrs := buildAllowedAttributes(
			attrPair{AttrRepo, repo},
			attrPair{AttrExperiment, exp},
			attrPair{AttrOutcome, SeedOutcomeFailed},
		)
		e.seedsCounter.Add(ctx, rec.SeedsFailed, otelmetric.WithAttributes(seedAttrs...))
	}
	if rec.SeedsSkipped > 0 {
		seedAttrs := buildAllowedAttributes(
			attrPair{AttrRepo, repo},
			attrPair{AttrExperiment, exp},
			attrPair{AttrOutcome, SeedOutcomeSkipped},
		)
		e.seedsCounter.Add(ctx, rec.SeedsSkipped, otelmetric.WithAttributes(seedAttrs...))
	}

	durAttrs := buildAllowedAttributes(
		attrPair{AttrRepo, repo},
		attrPair{AttrExperiment, exp},
		attrPair{AttrKind, kind},
		attrPair{AttrOutcome, outcome},
	)
	e.durationHistogram.Record(ctx, rec.Duration.Seconds(), otelmetric.WithAttributes(durAttrs...))

	expKindAttrs := buildAllowedAttributes(
		attrPair{AttrRepo, repo},
		attrPair{AttrExperiment, exp},
		attrPair{AttrKind, kind},
	)
	e.peakMemoryGauge.Record(ctx, rec.PeakRSSBytes, otelmetric.WithAttributes(expKindAttrs...))
	e.cpuSecondsCounter.Add(ctx, rec.CPUSeconds, otelmetric.WithAttributes(expKindAttrs...))
	e.lastStatusGauge.Record(ctx, StatusCode(rec.Status), otelmetric.WithAttributes(expKindAttrs...))
	e.lastRunTimestampGauge.Record(ctx, tsSec, otelmetric.WithAttributes(expKindAttrs...))

	cursorAttrs := buildAllowedAttributes(
		attrPair{AttrRepo, repo},
		attrPair{AttrExperiment, exp},
	)
	e.seedCursorGauge.Record(ctx, rec.SeedCursor, otelmetric.WithAttributes(cursorAttrs...))

	return nil
}

// RecordScheduler records queue depth and budget utilization gauges from a
// scheduler snapshot.
func (e *OTELEmitter) RecordScheduler(ctx context.Context, snap SchedulerSnapshot) error {
	if err := snap.Validate(); err != nil {
		return err
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.closed {
		return ErrClosed
	}

	e.queueDepthGauge.Record(ctx, int64(snap.Queued), otelmetric.WithAttributes(
		buildAllowedAttributes(attrPair{AttrState, StateQueued})...,
	))
	e.queueDepthGauge.Record(ctx, int64(snap.Running), otelmetric.WithAttributes(
		buildAllowedAttributes(attrPair{AttrState, StateRunning})...,
	))
	e.queueDepthGauge.Record(ctx, int64(snap.PausedFailures), otelmetric.WithAttributes(
		buildAllowedAttributes(attrPair{AttrState, StatePausedFailures})...,
	))

	for _, q := range snap.Quarantine {
		var v int64
		if q.Quarantined {
			v = 1
		}
		e.itemQuarantinedGauge.Record(ctx, v, otelmetric.WithAttributes(
			buildAllowedAttributes(attrPair{AttrRepo, strings.TrimSpace(q.Repo)}, attrPair{AttrExperiment, strings.TrimSpace(q.Experiment)})...,
		))
	}

	if snap.RotationCycle > 0 {
		e.rotationCycleGauge.Record(ctx, snap.RotationCycle)
	}

	e.budgetUtilGauge.Record(ctx, snap.CPUBudgetRatio, otelmetric.WithAttributes(
		buildAllowedAttributes(attrPair{AttrResource, ResourceCPU})...,
	))
	e.budgetUtilGauge.Record(ctx, snap.MemBudgetRatio, otelmetric.WithAttributes(
		buildAllowedAttributes(attrPair{AttrResource, ResourceMemory})...,
	))

	return nil
}

// RecordHeartbeat records a daemon liveness heartbeat (value 1) for instance.
func (e *OTELEmitter) RecordHeartbeat(ctx context.Context, instance string) error {
	if err := validateAttrValue(AttrInstance, instance); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidRecord, err)
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.closed {
		return ErrClosed
	}

	e.heartbeatGauge.Record(ctx, 1, otelmetric.WithAttributes(
		buildAllowedAttributes(attrPair{AttrInstance, strings.TrimSpace(instance)})...,
	))
	return nil
}

// Flush forces an immediate OTLP export bounded by ctx and ExportTimeout.
func (e *OTELEmitter) Flush(ctx context.Context) error {
	e.mu.RLock()
	if e.closed {
		e.mu.RUnlock()
		return ErrClosed
	}
	defer e.mu.RUnlock()

	if err := ctx.Err(); err != nil {
		return fmt.Errorf("flush telemetry: %w", err)
	}

	exportCtx, cancel := e.boundedContext(ctx)
	defer cancel()

	return e.flushLocked(exportCtx)
}

func (e *OTELEmitter) flushLocked(ctx context.Context) error {
	if e.manualReader != nil {
		if e.exporter == nil {
			return nil
		}
		e.exportMu.Lock()
		defer e.exportMu.Unlock()

		var batch metricdata.ResourceMetrics
		if err := e.manualReader.Collect(ctx, &batch); err != nil {
			return fmt.Errorf("collect OTel metrics: %w", redactError(err, e.headers))
		}
		if len(batch.ScopeMetrics) == 0 {
			return nil
		}
		if err := e.exporter.Export(ctx, &batch); err != nil {
			return fmt.Errorf("export OTLP metrics: %w", redactError(err, e.headers))
		}
		return nil
	}

	if err := e.provider.ForceFlush(ctx); err != nil {
		return fmt.Errorf("force flush OTel metrics: %w", redactError(err, e.headers))
	}
	return nil
}

// Close flushes pending metrics and shuts down the MeterProvider and exporter.
// Close is idempotent.
func (e *OTELEmitter) Close(ctx context.Context) error {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil
	}
	e.closed = true
	e.mu.Unlock()

	shutdownCtx, cancel := e.boundedContext(ctx)
	defer cancel()

	var errs []error
	if e.manualReader != nil && e.exporter != nil {
		if err := e.flushLocked(shutdownCtx); err != nil {
			errs = append(errs, err)
		}
	}
	if err := e.provider.Shutdown(shutdownCtx); err != nil {
		errs = append(errs, fmt.Errorf("shutdown OTel provider: %w", redactError(err, e.headers)))
	}
	if e.manualReader != nil && e.exporter != nil {
		if err := e.exporter.Shutdown(shutdownCtx); err != nil {
			errs = append(errs, fmt.Errorf("shutdown OTLP exporter: %w", redactError(err, e.headers)))
		}
	}
	return errors.Join(errs...)
}

func (e *OTELEmitter) boundedContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	timeout := e.exportTimeout
	if timeout <= 0 {
		timeout = defaultExportTimeout
	}
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= timeout {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, timeout)
}

// redactError strips secret header values, bearer/basic tokens, and raw
// upstream response bodies from transport errors while preserving context
// sentinels.
func redactError(err error, headers map[string]string) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	if idx := strings.Index(msg, "(body:"); idx >= 0 {
		msg = strings.TrimSpace(msg[:idx]) + " (upstream body redacted)"
	}
	for _, v := range headers {
		if v == "" {
			continue
		}
		msg = strings.ReplaceAll(msg, v, "[REDACTED]")
		for _, tok := range strings.Fields(v) {
			if len(tok) >= 6 && !strings.EqualFold(tok, "bearer") && !strings.EqualFold(tok, "basic") {
				msg = strings.ReplaceAll(msg, tok, "[REDACTED]")
			}
		}
	}
	msg = redactAuthTokens(msg, "bearer ")
	msg = redactAuthTokens(msg, "basic ")
	if len(msg) > maxRedactedErrorLen {
		msg = msg[:maxRedactedErrorLen] + "...[truncated]"
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("%w: %s", context.DeadlineExceeded, msg)
	case errors.Is(err, context.Canceled):
		return fmt.Errorf("%w: %s", context.Canceled, msg)
	default:
		return errors.New(msg)
	}
}

func redactAuthTokens(s, prefix string) string {
	lower := strings.ToLower(s)
	if !strings.Contains(lower, prefix) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	rest := s
	for {
		low := strings.ToLower(rest)
		i := strings.Index(low, prefix)
		if i < 0 {
			b.WriteString(rest)
			break
		}
		b.WriteString(rest[:i+len(prefix)])
		b.WriteString("[REDACTED]")
		after := rest[i+len(prefix):]
		end := strings.IndexAny(after, " \t\r\n,;\"'")
		if end < 0 {
			break
		}
		rest = after[end:]
	}
	return b.String()
}
