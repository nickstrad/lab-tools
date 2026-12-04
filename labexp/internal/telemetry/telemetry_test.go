package telemetry

import (
	"compress/gzip"
	"context"
	"encoding/csv"
	"errors"
	"io"
	"math"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	colmetricspb "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	metricspb "go.opentelemetry.io/proto/otlp/metrics/v1"
	"google.golang.org/protobuf/proto"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
)

func sampleRunRecord() RunRecord {
	return RunRecord{
		Repo:         "object-store",
		Experiment:   "dst-e1-put-get",
		Kind:         domain.KindDST,
		Backend:      domain.BackendLocal,
		Status:       domain.RunPassed,
		Duration:     42500 * time.Millisecond,
		CPUSeconds:   38.25,
		PeakRSSBytes: 512 * 1024 * 1024,
		SeedsPassed:  9,
		SeedsFailed:  1,
		SeedsSkipped: 2,
		SeedCursor:   101,
		FinishedAt:   time.Date(2026, 12, 3, 15, 0, 0, 500_000_000, time.UTC),
	}
}

func TestValidateAttributes(t *testing.T) {
	// All 8 static allowlist keys must succeed.
	valid := map[string]string{
		AttrRepo:       "object-store",
		AttrExperiment: "dst-e1",
		AttrKind:       "dst",
		AttrBackend:    "local",
		AttrOutcome:    "passed",
		AttrState:      "queued",
		AttrResource:   "cpu",
		AttrInstance:   "nickstradlab",
	}
	if err := ValidateAttributes(valid); err != nil {
		t.Fatalf("expected valid allowlist attributes, got error: %v", err)
	}

	// Defensive copy check on AllowedAttributeKeys.
	keys := AllowedAttributeKeys()
	if len(keys) != 8 {
		t.Fatalf("expected 8 allowed keys, got %d", len(keys))
	}
	keys[0] = "mutated"
	if !IsAllowedAttributeKey(AttrRepo) {
		t.Fatal("mutating returned AllowedAttributeKeys slice corrupted internal allowlist")
	}

	// Boundary: exact MaxAttrValueLen passes, +1 fails.
	if err := ValidateAttributes(map[string]string{AttrRepo: strings.Repeat("a", MaxAttrValueLen)}); err != nil {
		t.Fatalf("expected exact MaxAttrValueLen to pass, got %v", err)
	}
	if err := ValidateAttributes(map[string]string{AttrRepo: strings.Repeat("a", MaxAttrValueLen+1)}); !errors.Is(err, ErrDisallowedAttribute) {
		t.Fatalf("expected ErrDisallowedAttribute for >MaxAttrValueLen, got %v", err)
	}

	// High-cardinality and malformed attributes must fail.
	disallowedCases := []struct {
		name  string
		attrs map[string]string
	}{
		{"run_id", map[string]string{"run_id": "12345"}},
		{"seed", map[string]string{"seed": "42"}},
		{"commit", map[string]string{"commit": "deadbeef"}},
		{"commit_sha", map[string]string{"commit_sha": "deadbeef"}},
		{"pod_uid", map[string]string{"pod_uid": "abc-123"}},
		{"error", map[string]string{"error": "boom"}},
		{"empty_key", map[string]string{"": "val"}},
		{"empty_val", map[string]string{AttrRepo: ""}},
		{"whitespace_val", map[string]string{AttrRepo: "   "}},
		{"newline_val", map[string]string{AttrRepo: "a\nb"}},
		{"nul_val", map[string]string{AttrRepo: "a\x00b"}},
		{"invalid_utf8", map[string]string{AttrRepo: string([]byte{0xff, 0xfe})}},
	}
	for _, tc := range disallowedCases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateAttributes(tc.attrs)
			if !errors.Is(err, ErrDisallowedAttribute) {
				t.Fatalf("case %s: expected ErrDisallowedAttribute, got %v", tc.name, err)
			}
		})
	}
}

func TestValidateEndpointURL(t *testing.T) {
	validCases := []struct {
		raw      string
		wantHost string
		wantPath string
	}{
		{"http://127.0.0.1:4318", "127.0.0.1:4318", "/v1/metrics"},
		{"http://127.0.0.1:4318/", "127.0.0.1:4318", "/v1/metrics"},
		{"http://127.0.0.1:4318/v1/metrics", "127.0.0.1:4318", "/v1/metrics"},
		{"HTTPS://otel-collector.observability.svc:4318/custom/metrics", "otel-collector.observability.svc:4318", "/custom/metrics"},
	}
	for _, tc := range validCases {
		u, err := ValidateEndpointURL(tc.raw)
		if err != nil {
			t.Fatalf("ValidateEndpointURL(%q) unexpected error: %v", tc.raw, err)
		}
		if u.Host != tc.wantHost || u.Path != tc.wantPath {
			t.Fatalf("ValidateEndpointURL(%q) = host=%q path=%q, want host=%q path=%q", tc.raw, u.Host, u.Path, tc.wantHost, tc.wantPath)
		}
	}

	invalidCases := []string{
		"",
		"127.0.0.1:4318",
		"ftp://127.0.0.1:4318/v1/metrics",
		"grpc://127.0.0.1:4317",
		"http://",
		"http:///v1/metrics",
		"http://user:secret@127.0.0.1:4318/v1/metrics",
		"http://user@127.0.0.1:4318",
		"http://127.0.0.1:4318/v1/metrics?token=abc",
		"http://127.0.0.1:4318/v1/metrics?",
		"http://127.0.0.1:4318/v1/metrics#frag",
		"http://127.0.0.1:4318/v1/metrics#",
		"http://127.0.0.1:4318 /v1/metrics",
		"http://127.0.0.1:4318\n/v1/metrics",
		"http://127.0.0.1:99999/v1/metrics",
	}
	for _, raw := range invalidCases {
		if _, err := ValidateEndpointURL(raw); !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("ValidateEndpointURL(%q): expected ErrInvalidConfig, got %v", raw, err)
		}
	}
}

func TestRecordValidationAndStatusCode(t *testing.T) {
	base := sampleRunRecord()
	if err := base.Validate(); err != nil {
		t.Fatalf("valid sample RunRecord failed: %v", err)
	}

	// StatusCode mapping
	wantCodes := map[domain.RunStatus]int64{
		domain.RunPassed:     1,
		domain.RunFailed:     0,
		domain.RunIncomplete: -1,
		domain.RunCanceled:   -1,
		domain.RunInfraError: -1,
	}
	for st, want := range wantCodes {
		if got := StatusCode(st); got != want {
			t.Fatalf("StatusCode(%q) = %d, want %d", st, got, want)
		}
	}

	badRuns := []func(*RunRecord){
		func(r *RunRecord) { r.Repo = "" },
		func(r *RunRecord) { r.Experiment = "" },
		func(r *RunRecord) { r.Kind = "invalid" },
		func(r *RunRecord) { r.Backend = "invalid" },
		func(r *RunRecord) { r.Status = domain.RunRunning },
		func(r *RunRecord) { r.Status = "bogus" },
		func(r *RunRecord) { r.Duration = -time.Millisecond },
		func(r *RunRecord) { r.CPUSeconds = -0.1 },
		func(r *RunRecord) { r.CPUSeconds = math.NaN() },
		func(r *RunRecord) { r.CPUSeconds = math.Inf(1) },
		func(r *RunRecord) { r.PeakRSSBytes = -1 },
		func(r *RunRecord) { r.SeedsPassed = -1 },
		func(r *RunRecord) { r.SeedsFailed = -1 },
		func(r *RunRecord) { r.SeedsSkipped = -1 },
		func(r *RunRecord) { r.SeedCursor = -1 },
	}
	for i, mutate := range badRuns {
		r := base
		mutate(&r)
		if err := r.Validate(); !errors.Is(err, ErrInvalidRecord) {
			t.Fatalf("badRun[%d]: expected ErrInvalidRecord, got %v", i, err)
		}
	}

	badSnaps := []SchedulerSnapshot{
		{Queued: -1},
		{Running: -1},
		{PausedFailures: -1},
		{CPUBudgetRatio: -0.01},
		{CPUBudgetRatio: math.NaN()},
		{MemBudgetRatio: math.Inf(1)},
		{Accepted: -1},
		{Processed: -1},
		{Rejected: -1},
		{Dropped: -1},
	}
	for i, snap := range badSnaps {
		if err := snap.Validate(); !errors.Is(err, ErrInvalidRecord) {
			t.Fatalf("badSnap[%d]: expected ErrInvalidRecord, got %v", i, err)
		}
	}
}

type stubEmitter struct {
	runs       int
	schedulers int
	heartbeats int
	flushes    int
	closes     int
	err        error
}

func (s *stubEmitter) RecordRun(context.Context, RunRecord) error {
	s.runs++
	return s.err
}
func (s *stubEmitter) RecordScheduler(context.Context, SchedulerSnapshot) error {
	s.schedulers++
	return s.err
}
func (s *stubEmitter) RecordHeartbeat(context.Context, string) error {
	s.heartbeats++
	return s.err
}
func (s *stubEmitter) Flush(context.Context) error {
	s.flushes++
	return s.err
}
func (s *stubEmitter) Close(context.Context) error {
	s.closes++
	return s.err
}

func TestNoopAndMultiEmitter(t *testing.T) {
	ctx := context.Background()
	var noop NoopEmitter
	rec := sampleRunRecord()
	snap := SchedulerSnapshot{Queued: 3, Running: 1, CPUBudgetRatio: 0.5, MemBudgetRatio: 0.25}

	if err := noop.RecordRun(ctx, rec); err != nil {
		t.Fatalf("NoopEmitter.RecordRun: %v", err)
	}
	if err := noop.RecordScheduler(ctx, snap); err != nil {
		t.Fatalf("NoopEmitter.RecordScheduler: %v", err)
	}
	if err := noop.RecordHeartbeat(ctx, "node-1"); err != nil {
		t.Fatalf("NoopEmitter.RecordHeartbeat: %v", err)
	}
	if err := noop.Flush(ctx); err != nil {
		t.Fatalf("NoopEmitter.Flush: %v", err)
	}
	if err := noop.Close(ctx); err != nil {
		t.Fatalf("NoopEmitter.Close: %v", err)
	}

	errSink := errors.New("sink boom")
	s1 := &stubEmitter{err: errSink}
	s2 := &stubEmitter{}
	multi := NewMultiEmitter(nil, s1, s2)

	if err := multi.RecordRun(ctx, rec); !errors.Is(err, errSink) {
		t.Fatalf("expected joined errSink on RecordRun, got %v", err)
	}
	if err := multi.RecordScheduler(ctx, snap); !errors.Is(err, errSink) {
		t.Fatalf("expected joined errSink on RecordScheduler, got %v", err)
	}
	if err := multi.RecordHeartbeat(ctx, "node-1"); !errors.Is(err, errSink) {
		t.Fatalf("expected joined errSink on RecordHeartbeat, got %v", err)
	}
	if err := multi.Flush(ctx); !errors.Is(err, errSink) {
		t.Fatalf("expected joined errSink on Flush, got %v", err)
	}
	if err := multi.Close(ctx); !errors.Is(err, errSink) {
		t.Fatalf("expected joined errSink on Close, got %v", err)
	}

	// Healthy second sink MUST still receive every call even though first failed.
	if s2.runs != 1 || s2.schedulers != 1 || s2.heartbeats != 1 || s2.flushes != 1 || s2.closes != 1 {
		t.Fatalf("healthy child sink missed fan-out calls: %+v", s2)
	}
}

func TestOTELEmitterAll11MetricsManualReader(t *testing.T) {
	ctx := context.Background()
	reader := sdkmetric.NewManualReader(sdkmetric.WithTemporalitySelector(cumulativeTemporality))
	fixedNow := time.Date(2026, 12, 3, 16, 0, 0, 0, time.UTC)
	em, err := newOTELEmitterWithManualReader(reader, "labexp-test", func() time.Time { return fixedNow })
	if err != nil {
		t.Fatalf("newOTELEmitterWithManualReader: %v", err)
	}

	rec1 := sampleRunRecord()
	if err := em.RecordRun(ctx, rec1); err != nil {
		t.Fatalf("RecordRun 1: %v", err)
	}
	rec2 := sampleRunRecord()
	rec2.Status = domain.RunInfraError
	rec2.Duration = 10 * time.Second
	rec2.CPUSeconds = 1.75
	rec2.PeakRSSBytes = 128 * 1024 * 1024
	rec2.SeedsPassed = 0
	rec2.SeedsFailed = 0
	rec2.SeedsSkipped = 3
	rec2.SeedCursor = 105
	rec2.FinishedAt = time.Time{} // defaults to fixedNow
	if err := em.RecordRun(ctx, rec2); err != nil {
		t.Fatalf("RecordRun 2: %v", err)
	}

	snap := SchedulerSnapshot{
		Queued:         7,
		Running:        2,
		PausedFailures: 1,
		CPUBudgetRatio: 0.75,
		MemBudgetRatio: 0.40,
		Accepted:       10,
		Processed:      8,
		Rejected:       1,
		Dropped:        0,
		CapturedAt:     fixedNow,
	}
	if err := em.RecordScheduler(ctx, snap); err != nil {
		t.Fatalf("RecordScheduler: %v", err)
	}
	if err := em.RecordHeartbeat(ctx, "nickstradlab"); err != nil {
		t.Fatalf("RecordHeartbeat: %v", err)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("reader.Collect: %v", err)
	}

	byName := indexMetrics(rm)
	expectedNames := []string{
		MetricRuns,
		MetricSeedsExecuted,
		MetricRunDurationSeconds,
		MetricRunPeakMemoryBytes,
		MetricRunCPUSeconds,
		MetricExperimentLastStatus,
		MetricExperimentLastRunTimestamp,
		MetricExperimentSeedCursor,
		MetricQueueDepth,
		MetricBudgetUtilizationRatio,
		MetricDaemonHeartbeat,
	}
	for _, name := range expectedNames {
		if _, ok := byName[name]; !ok {
			t.Fatalf("missing expected metric %q; got metrics: %v", name, metricNames(byName))
		}
	}
	if len(byName) != 11 {
		t.Fatalf("expected exactly 11 metrics, got %d: %v", len(byName), metricNames(byName))
	}

	// Verify cumulative temporality & explicit histogram buckets.
	runsSum, ok := byName[MetricRuns].Data.(metricdata.Sum[int64])
	if !ok || runsSum.Temporality != metricdata.CumulativeTemporality || !runsSum.IsMonotonic {
		t.Fatalf("%s must be cumulative monotonic Int64 Sum, got %#v", MetricRuns, byName[MetricRuns].Data)
	}
	var totalRuns int64
	for _, dp := range runsSum.DataPoints {
		totalRuns += dp.Value
	}
	if totalRuns != 2 {
		t.Fatalf("expected total runs = 2, got %d", totalRuns)
	}

	hist, ok := byName[MetricRunDurationSeconds].Data.(metricdata.Histogram[float64])
	if !ok || hist.Temporality != metricdata.CumulativeTemporality {
		t.Fatalf("%s must be cumulative Float64 Histogram", MetricRunDurationSeconds)
	}
	wantBuckets := DurationBuckets()
	for _, dp := range hist.DataPoints {
		if len(dp.Bounds) != len(wantBuckets) {
			t.Fatalf("duration bounds len=%d, want %d", len(dp.Bounds), len(wantBuckets))
		}
		for i := range wantBuckets {
			if dp.Bounds[i] != wantBuckets[i] {
				t.Fatalf("duration bound[%d]=%v, want %v", i, dp.Bounds[i], wantBuckets[i])
			}
		}
	}

	cpuSum, ok := byName[MetricRunCPUSeconds].Data.(metricdata.Sum[float64])
	if !ok || !cpuSum.IsMonotonic || cpuSum.Temporality != metricdata.CumulativeTemporality {
		t.Fatalf("%s must be cumulative monotonic Float64 Sum", MetricRunCPUSeconds)
	}
	if len(cpuSum.DataPoints) != 1 || math.Abs(cpuSum.DataPoints[0].Value-40.0) > 1e-9 {
		t.Fatalf("expected cumulative cpu seconds = 40.0, got %+v", cpuSum.DataPoints)
	}

	lastStatus := byName[MetricExperimentLastStatus].Data.(metricdata.Gauge[int64])
	if len(lastStatus.DataPoints) != 1 || lastStatus.DataPoints[0].Value != -1 {
		t.Fatalf("expected last_status = -1 (infra_error), got %+v", lastStatus.DataPoints)
	}

	lastTS := byName[MetricExperimentLastRunTimestamp].Data.(metricdata.Gauge[float64])
	if len(lastTS.DataPoints) != 1 || math.Abs(lastTS.DataPoints[0].Value-float64(fixedNow.Unix())) > 1e-6 {
		t.Fatalf("expected last_run_timestamp = %d, got %+v", fixedNow.Unix(), lastTS.DataPoints)
	}

	seedCursor := byName[MetricExperimentSeedCursor].Data.(metricdata.Gauge[int64])
	if len(seedCursor.DataPoints) != 1 || seedCursor.DataPoints[0].Value != 105 {
		t.Fatalf("expected seed_cursor = 105, got %+v", seedCursor.DataPoints)
	}

	hb := byName[MetricDaemonHeartbeat].Data.(metricdata.Gauge[int64])
	if len(hb.DataPoints) != 1 || hb.DataPoints[0].Value != 1 {
		t.Fatalf("expected daemon_heartbeat = 1, got %+v", hb.DataPoints)
	}

	// Verify Close idempotency and post-Close ErrClosed.
	if err := em.Close(ctx); err != nil {
		t.Fatalf("Close 1: %v", err)
	}
	if err := em.Close(ctx); err != nil {
		t.Fatalf("Close 2 (idempotent): %v", err)
	}
	if err := em.RecordRun(ctx, rec1); !errors.Is(err, ErrClosed) {
		t.Fatalf("expected ErrClosed after Close on RecordRun, got %v", err)
	}
	if err := em.RecordScheduler(ctx, snap); !errors.Is(err, ErrClosed) {
		t.Fatalf("expected ErrClosed after Close on RecordScheduler, got %v", err)
	}
	if err := em.RecordHeartbeat(ctx, "nickstradlab"); !errors.Is(err, ErrClosed) {
		t.Fatalf("expected ErrClosed after Close on RecordHeartbeat, got %v", err)
	}
	if err := em.Flush(ctx); !errors.Is(err, ErrClosed) {
		t.Fatalf("expected ErrClosed after Close on Flush, got %v", err)
	}
}

func decodeOTLPRequest(r *http.Request) (*colmetricspb.ExportMetricsServiceRequest, error) {
	var reader io.Reader = r.Body
	if strings.EqualFold(r.Header.Get("Content-Encoding"), "gzip") {
		gz, err := gzip.NewReader(r.Body)
		if err != nil {
			return nil, err
		}
		defer gz.Close()
		reader = gz
	}
	body, err := io.ReadAll(io.LimitReader(reader, 4<<20))
	if err != nil {
		return nil, err
	}
	var req colmetricspb.ExportMetricsServiceRequest
	if err := proto.Unmarshal(body, &req); err != nil {
		return nil, err
	}
	return &req, nil
}

func TestOTELEmitterHTTPEndToEndProtobuf(t *testing.T) {
	var (
		mu       sync.Mutex
		received []*colmetricspb.ExportMetricsServiceRequest
		gotPath  string
		gotHdr   string
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req, err := decodeOTLPRequest(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		mu.Lock()
		gotPath = r.URL.Path
		gotHdr = r.Header.Get("X-Lab-Client")
		received = append(received, req)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	ctx := context.Background()
	em, err := NewOTELEmitter(ctx, OTELConfig{
		Endpoint:      srv.URL, // tests automatic "/v1/metrics" path normalization
		ServiceName:   "labexp-e2e",
		ExportTimeout: 3 * time.Second,
		Headers:       map[string]string{"X-Lab-Client": "unit-test"},
	})
	if err != nil {
		t.Fatalf("NewOTELEmitter: %v", err)
	}

	if err := em.RecordRun(ctx, sampleRunRecord()); err != nil {
		t.Fatalf("RecordRun: %v", err)
	}
	if err := em.RecordScheduler(ctx, SchedulerSnapshot{
		Queued: 4, Running: 2, PausedFailures: 1, CPUBudgetRatio: 0.6, MemBudgetRatio: 0.3,
	}); err != nil {
		t.Fatalf("RecordScheduler: %v", err)
	}
	if err := em.RecordHeartbeat(ctx, "nickstradlab"); err != nil {
		t.Fatalf("RecordHeartbeat: %v", err)
	}
	if err := em.Flush(ctx); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if err := em.Close(ctx); err != nil {
		t.Fatalf("Close: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()

	if gotPath != "/v1/metrics" {
		t.Fatalf("expected OTLP POST path /v1/metrics, got %q", gotPath)
	}
	if gotHdr != "unit-test" {
		t.Fatalf("expected custom header unit-test, got %q", gotHdr)
	}
	if len(received) == 0 {
		t.Fatal("expected at least one OTLP ExportMetricsServiceRequest")
	}

	seenMetrics := make(map[string]bool)
	for _, req := range received {
		for _, rm := range req.GetResourceMetrics() {
			for _, sm := range rm.GetScopeMetrics() {
				for _, m := range sm.GetMetrics() {
					seenMetrics[m.GetName()] = true
					assertProtoAttributesAllowed(t, m)
				}
			}
		}
	}

	expected := []string{
		MetricRuns,
		MetricSeedsExecuted,
		MetricRunDurationSeconds,
		MetricRunPeakMemoryBytes,
		MetricRunCPUSeconds,
		MetricExperimentLastStatus,
		MetricExperimentLastRunTimestamp,
		MetricExperimentSeedCursor,
		MetricQueueDepth,
		MetricBudgetUtilizationRatio,
		MetricDaemonHeartbeat,
	}
	for _, name := range expected {
		if !seenMetrics[name] {
			t.Fatalf("wire OTLP payload missing metric %q; seen=%v", name, seenMetrics)
		}
	}
}

func TestOTELEmitterPeriodicReaderFlush(t *testing.T) {
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	ctx := context.Background()
	em, err := NewOTELEmitter(ctx, OTELConfig{
		Endpoint:       srv.URL + "/v1/metrics",
		ExportInterval: 10 * time.Second, // long interval; ForceFlush triggers immediate export
		ExportTimeout:  2 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewOTELEmitter periodic: %v", err)
	}
	if err := em.RecordHeartbeat(ctx, "daemon-1"); err != nil {
		t.Fatalf("RecordHeartbeat: %v", err)
	}
	if err := em.Flush(ctx); err != nil {
		t.Fatalf("Flush periodic: %v", err)
	}
	if err := em.Close(ctx); err != nil {
		t.Fatalf("Close periodic: %v", err)
	}
	if hits.Load() == 0 {
		t.Fatal("expected at least one OTLP HTTP request from PeriodicReader ForceFlush")
	}
}

func TestOTELEmitterNastyFaults(t *testing.T) {
	t.Run("http_500_redacts_secrets_and_bounds_body", func(t *testing.T) {
		secretVal := "super-secret-bearer-token-99999"
		oversizedBody := "Bearer leaked-token-12345 " + secretVal + " " + strings.Repeat("X", 4096)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(oversizedBody))
		}))
		defer srv.Close()

		em, err := NewOTELEmitter(context.Background(), OTELConfig{
			Endpoint:      srv.URL + "/v1/metrics",
			ExportTimeout: 2 * time.Second,
			Headers:       map[string]string{"Authorization": "Bearer " + secretVal},
		})
		if err != nil {
			t.Fatalf("NewOTELEmitter: %v", err)
		}
		defer func() { _ = em.Close(context.Background()) }()

		if err := em.RecordHeartbeat(context.Background(), "node-500"); err != nil {
			t.Fatalf("RecordHeartbeat: %v", err)
		}
		err = em.Flush(context.Background())
		if err == nil {
			t.Fatal("expected error on HTTP 500 response")
		}
		if strings.Contains(err.Error(), secretVal) || strings.Contains(err.Error(), "leaked-token-12345") {
			t.Fatalf("error leaked secret token: %v", err)
		}
		if len(err.Error()) > maxRedactedErrorLen+128 {
			t.Fatalf("error length %d not bounded", len(err.Error()))
		}
	})

	t.Run("http_429_returns_promptly", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		defer srv.Close()

		em, err := NewOTELEmitter(context.Background(), OTELConfig{
			Endpoint:      srv.URL,
			ExportTimeout: 2 * time.Second,
		})
		if err != nil {
			t.Fatalf("NewOTELEmitter: %v", err)
		}
		defer func() { _ = em.Close(context.Background()) }()

		_ = em.RecordHeartbeat(context.Background(), "node-429")
		start := time.Now()
		err = em.Flush(context.Background())
		elapsed := time.Since(start)
		if err == nil {
			t.Fatal("expected error on HTTP 429")
		}
		if elapsed > 2*time.Second {
			t.Fatalf("HTTP 429 Flush took too long (%s); retry storm suspected", elapsed)
		}
	})

	t.Run("slow_hanging_collector_exceeds_deadline", func(t *testing.T) {
		release := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}))
		defer func() {
			close(release)
			srv.Close()
		}()

		em, err := NewOTELEmitter(context.Background(), OTELConfig{
			Endpoint:      srv.URL,
			ExportTimeout: 200 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("NewOTELEmitter: %v", err)
		}
		defer func() {
			shutCtx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancel()
			_ = em.Close(shutCtx)
		}()

		_ = em.RecordHeartbeat(context.Background(), "node-hang")
		flushCtx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
		defer cancel()
		err = em.Flush(flushCtx)
		if err == nil {
			t.Fatal("expected timeout error from hanging collector")
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected context.DeadlineExceeded, got %v", err)
		}
	})

	t.Run("abrupt_connection_reset", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hj, ok := w.(http.Hijacker)
			if !ok {
				http.Error(w, "no hijack", http.StatusInternalServerError)
				return
			}
			conn, _, err := hj.Hijack()
			if err != nil {
				return
			}
			_ = conn.Close()
		}))
		defer srv.Close()

		em, err := NewOTELEmitter(context.Background(), OTELConfig{
			Endpoint:      srv.URL,
			ExportTimeout: 2 * time.Second,
		})
		if err != nil {
			t.Fatalf("NewOTELEmitter: %v", err)
		}
		defer func() { _ = em.Close(context.Background()) }()

		_ = em.RecordHeartbeat(context.Background(), "node-reset")
		if err := em.Flush(context.Background()); err == nil {
			t.Fatal("expected transport error on abrupt connection reset")
		}
	})

	t.Run("invalid_endpoint_url_rejected", func(t *testing.T) {
		if _, err := NewOTELEmitter(context.Background(), OTELConfig{
			Endpoint: "http://user:pass@127.0.0.1:4318/v1/metrics",
		}); !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("expected ErrInvalidConfig, got %v", err)
		}
	})

	t.Run("canceled_context_fails_fast", func(t *testing.T) {
		em, err := NewOTELEmitter(context.Background(), OTELConfig{
			Endpoint: "http://127.0.0.1:1/v1/metrics",
		})
		if err != nil {
			t.Fatalf("NewOTELEmitter: %v", err)
		}
		defer func() { _ = em.Close(context.Background()) }()

		canceled, cancel := context.WithCancel(context.Background())
		cancel()
		if err := em.Flush(canceled); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	})

	t.Run("redact_error_strips_headers_and_tokens", func(t *testing.T) {
		raw := errors.New("transport failed with Authorization Bearer tok123456 and Basic dXNlcjpwYXNz and raw-secret-token " + strings.Repeat("Z", 1000))
		redacted := redactError(raw, map[string]string{
			"Authorization": "Bearer raw-secret-token",
		})
		msg := redacted.Error()
		for _, forbidden := range []string{"tok123456", "dXNlcjpwYXNz", "raw-secret-token"} {
			if strings.Contains(msg, forbidden) {
				t.Fatalf("redacted error still contains %q: %s", forbidden, msg)
			}
		}
		if len(msg) > maxRedactedErrorLen+32 {
			t.Fatalf("redacted error not truncated: len=%d", len(msg))
		}
	})
}

func TestCSVEmitterAtomicSegmentsAndColumns(t *testing.T) {
	dir := t.TempDir()
	fixedNow := time.Date(2026, 12, 3, 18, 30, 0, 0, time.UTC)

	em, err := NewCSVEmitter(CSVConfig{
		Dir:               dir,
		Prefix:            "labexp-runs",
		MaxRowsPerSegment: 2,
		Now:               func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("NewCSVEmitter: %v", err)
	}

	ctx := context.Background()
	// Empty flush creates no files.
	if err := em.Flush(ctx); err != nil {
		t.Fatalf("empty Flush: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected 0 files after empty flush, got %d", len(entries))
	}

	// Recording 2 rows triggers automatic segment rotation.
	r1 := sampleRunRecord()
	r2 := sampleRunRecord()
	r2.Status = domain.RunFailed
	r2.SeedCursor = 111
	r3 := sampleRunRecord()
	r3.Experiment = "prop-erasure"
	r3.Kind = domain.KindProperty
	r3.SeedCursor = 5

	if err := em.RecordRun(ctx, r1); err != nil {
		t.Fatalf("RecordRun 1: %v", err)
	}
	if err := em.RecordRun(ctx, r2); err != nil {
		t.Fatalf("RecordRun 2: %v", err)
	}
	if err := em.RecordRun(ctx, r3); err != nil {
		t.Fatalf("RecordRun 3: %v", err)
	}
	if err := em.RecordScheduler(ctx, SchedulerSnapshot{Queued: 1}); err != nil {
		t.Fatalf("RecordScheduler: %v", err)
	}
	if err := em.RecordHeartbeat(ctx, "nickstradlab"); err != nil {
		t.Fatalf("RecordHeartbeat: %v", err)
	}
	// Close flushes the 3rd buffered row.
	if err := em.Close(ctx); err != nil {
		t.Fatalf("Close: %v", err)
	}
	// Close is idempotent.
	if err := em.Close(ctx); err != nil {
		t.Fatalf("Close 2: %v", err)
	}
	if err := em.RecordRun(ctx, r1); !errors.Is(err, ErrClosed) {
		t.Fatalf("expected ErrClosed after Close, got %v", err)
	}

	entries, err = os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 finalized .csv segments, got %d", len(entries))
	}

	wantHeader := CSVHeader()
	var totalDataRows int
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasSuffix(name, ".tmp") || !strings.HasSuffix(name, ".csv") {
			t.Fatalf("unexpected non-finalized file %q", name)
		}
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("open %s: %v", name, err)
		}
		rows, err := csv.NewReader(f).ReadAll()
		_ = f.Close()
		if err != nil {
			t.Fatalf("parse csv %s: %v", name, err)
		}
		if len(rows) < 2 {
			t.Fatalf("csv %s must contain header + >=1 row, got %d", name, len(rows))
		}
		if strings.Join(rows[0], ",") != strings.Join(wantHeader, ",") {
			t.Fatalf("csv %s header=%v, want %v", name, rows[0], wantHeader)
		}
		totalDataRows += len(rows) - 1
	}
	if totalDataRows != 3 {
		t.Fatalf("expected 3 total CSV data rows across segments, got %d", totalDataRows)
	}
}

func TestCSVEmitterConcurrentSafety(t *testing.T) {
	dir := t.TempDir()
	em, err := NewCSVEmitter(CSVConfig{
		Dir:               dir,
		MaxRowsPerSegment: 7,
	})
	if err != nil {
		t.Fatalf("NewCSVEmitter: %v", err)
	}

	const workers = 8
	const perWorker = 25
	var wg sync.WaitGroup
	ctx := context.Background()

	for w := range workers {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range perWorker {
				rec := sampleRunRecord()
				rec.SeedCursor = int64(id*100 + i + 1)
				if err := em.RecordRun(ctx, rec); err != nil {
					t.Errorf("worker %d RecordRun %d: %v", id, i, err)
				}
				if i%5 == 0 {
					if err := em.Flush(ctx); err != nil {
						t.Errorf("worker %d Flush: %v", id, err)
					}
				}
			}
		}(w)
	}
	wg.Wait()

	if err := em.Close(ctx); err != nil {
		t.Fatalf("Close: %v", err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	var totalRows int
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".tmp") {
			t.Fatalf("leftover temp file %q", entry.Name())
		}
		f, err := os.Open(filepath.Join(dir, entry.Name()))
		if err != nil {
			t.Fatalf("open %s: %v", entry.Name(), err)
		}
		rows, err := csv.NewReader(f).ReadAll()
		_ = f.Close()
		if err != nil {
			t.Fatalf("parse %s: %v", entry.Name(), err)
		}
		totalRows += len(rows) - 1
	}
	if totalRows != workers*perWorker {
		t.Fatalf("expected %d rows across finalized CSV segments, got %d", workers*perWorker, totalRows)
	}
}

func TestPropertyTelemetryBoundedLabelsAndSums(t *testing.T) {
	rng := rand.New(rand.NewPCG(42, 1001))
	ctx := context.Background()
	reader := sdkmetric.NewManualReader(sdkmetric.WithTemporalitySelector(cumulativeTemporality))
	em, err := newOTELEmitterWithManualReader(reader, "labexp-prop", nil)
	if err != nil {
		t.Fatalf("newOTELEmitterWithManualReader: %v", err)
	}
	defer func() { _ = em.Close(ctx) }()

	repos := []string{"object-store", "mini-gateway", "mansio"}
	exps := []string{"dst-e1", "prop-roundtrip", "fuzz-codec", "soak-chaos"}
	kinds := domain.AllExperimentKinds()
	backends := domain.AllBackends()
	outcomes := []domain.RunStatus{
		domain.RunPassed, domain.RunFailed, domain.RunIncomplete, domain.RunCanceled, domain.RunInfraError,
	}

	type runKey struct {
		repo, exp, kind, backend, outcome string
	}
	type seedKey struct {
		repo, exp, outcome string
	}

	wantRunsByKey := make(map[runKey]int64)
	wantSeedsByKey := make(map[seedKey]int64)
	var wantTotalRuns int64
	var wantTotalCPU float64
	var lastSnap SchedulerSnapshot

	const iterations = 250
	for i := range iterations {
		rec := RunRecord{
			Repo:         repos[rng.IntN(len(repos))],
			Experiment:   exps[rng.IntN(len(exps))],
			Kind:         kinds[rng.IntN(len(kinds))],
			Backend:      backends[rng.IntN(len(backends))],
			Status:       outcomes[rng.IntN(len(outcomes))],
			Duration:     time.Duration(rng.IntN(600_000)) * time.Millisecond,
			CPUSeconds:   float64(rng.IntN(5000)) / 10.0,
			PeakRSSBytes: int64(rng.IntN(4096)) * 1024 * 1024,
			SeedsPassed:  int64(rng.IntN(50)),
			SeedsFailed:  int64(rng.IntN(5)),
			SeedsSkipped: int64(rng.IntN(10)),
			SeedCursor:   int64(i + 1),
			FinishedAt:   time.Date(2026, 12, 3, 12, 0, i, 0, time.UTC),
		}
		if err := em.RecordRun(ctx, rec); err != nil {
			t.Fatalf("iter %d RecordRun: %v", i, err)
		}

		wantTotalRuns++
		wantTotalCPU += rec.CPUSeconds
		rk := runKey{rec.Repo, rec.Experiment, string(rec.Kind), string(rec.Backend), string(rec.Status)}
		wantRunsByKey[rk]++
		if rec.SeedsPassed > 0 {
			wantSeedsByKey[seedKey{rec.Repo, rec.Experiment, SeedOutcomePassed}] += rec.SeedsPassed
		}
		if rec.SeedsFailed > 0 {
			wantSeedsByKey[seedKey{rec.Repo, rec.Experiment, SeedOutcomeFailed}] += rec.SeedsFailed
		}
		if rec.SeedsSkipped > 0 {
			wantSeedsByKey[seedKey{rec.Repo, rec.Experiment, SeedOutcomeSkipped}] += rec.SeedsSkipped
		}

		if i%5 == 0 || i == iterations-1 {
			lastSnap = SchedulerSnapshot{
				Queued:         rng.IntN(100),
				Running:        rng.IntN(8),
				PausedFailures: rng.IntN(4),
				CPUBudgetRatio: float64(rng.IntN(100)) / 100.0,
				MemBudgetRatio: float64(rng.IntN(100)) / 100.0,
				Accepted:       int64(i + 1),
				Processed:      int64(i),
				Rejected:       int64(rng.IntN(3)),
				Dropped:        int64(rng.IntN(2)),
				CapturedAt:     rec.FinishedAt,
			}
			if err := em.RecordScheduler(ctx, lastSnap); err != nil {
				t.Fatalf("iter %d RecordScheduler: %v", i, err)
			}
			if err := em.RecordHeartbeat(ctx, "nickstradlab"); err != nil {
				t.Fatalf("iter %d RecordHeartbeat: %v", i, err)
			}
		}
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("reader.Collect: %v", err)
	}

	// Property 1: Every emitted attribute key on every metric and data point
	// MUST be strictly inside the static allowlist.
	byName := indexMetrics(rm)
	for name, m := range byName {
		assertMetricAttributesAllowed(t, name, m.Data)
	}

	// Property 2: Run counter sums match exactly per label tuple and overall.
	runsSum := byName[MetricRuns].Data.(metricdata.Sum[int64])
	var gotTotalRuns int64
	gotRunsByKey := make(map[runKey]int64)
	for _, dp := range runsSum.DataPoints {
		gotTotalRuns += dp.Value
		attrs := attrMap(dp.Attributes)
		rk := runKey{attrs[AttrRepo], attrs[AttrExperiment], attrs[AttrKind], attrs[AttrBackend], attrs[AttrOutcome]}
		gotRunsByKey[rk] += dp.Value
	}
	if gotTotalRuns != wantTotalRuns {
		t.Fatalf("total runs = %d, want %d", gotTotalRuns, wantTotalRuns)
	}
	if len(gotRunsByKey) != len(wantRunsByKey) {
		t.Fatalf("run series count = %d, want %d", len(gotRunsByKey), len(wantRunsByKey))
	}
	for k, want := range wantRunsByKey {
		if got := gotRunsByKey[k]; got != want {
			t.Fatalf("runs[%+v] = %d, want %d", k, got, want)
		}
	}

	// Property 3: Seed counter sums match exactly per (repo, experiment, outcome).
	seedsSum := byName[MetricSeedsExecuted].Data.(metricdata.Sum[int64])
	gotSeedsByKey := make(map[seedKey]int64)
	for _, dp := range seedsSum.DataPoints {
		attrs := attrMap(dp.Attributes)
		sk := seedKey{attrs[AttrRepo], attrs[AttrExperiment], attrs[AttrOutcome]}
		gotSeedsByKey[sk] += dp.Value
	}
	if len(gotSeedsByKey) != len(wantSeedsByKey) {
		t.Fatalf("seed series count = %d, want %d", len(gotSeedsByKey), len(wantSeedsByKey))
	}
	for k, want := range wantSeedsByKey {
		if got := gotSeedsByKey[k]; got != want {
			t.Fatalf("seeds[%+v] = %d, want %d", k, got, want)
		}
	}

	// Property 4: CPU seconds counter sum matches recorded total.
	cpuSum := byName[MetricRunCPUSeconds].Data.(metricdata.Sum[float64])
	var gotTotalCPU float64
	for _, dp := range cpuSum.DataPoints {
		gotTotalCPU += dp.Value
	}
	if math.Abs(gotTotalCPU-wantTotalCPU) > 1e-6 {
		t.Fatalf("total cpu seconds = %.6f, want %.6f", gotTotalCPU, wantTotalCPU)
	}

	// Property 5: Duration histogram total observation count == total runs.
	durHist := byName[MetricRunDurationSeconds].Data.(metricdata.Histogram[float64])
	var gotDurCount uint64
	for _, dp := range durHist.DataPoints {
		gotDurCount += dp.Count
	}
	if gotDurCount != uint64(wantTotalRuns) {
		t.Fatalf("duration histogram count = %d, want %d", gotDurCount, wantTotalRuns)
	}

	// Property 6: Latest queue depth and budget utilization reflect final snapshot.
	qGauge := byName[MetricQueueDepth].Data.(metricdata.Gauge[int64])
	gotQ := make(map[string]int64)
	for _, dp := range qGauge.DataPoints {
		gotQ[attrMap(dp.Attributes)[AttrState]] = dp.Value
	}
	if gotQ[StateQueued] != int64(lastSnap.Queued) ||
		gotQ[StateRunning] != int64(lastSnap.Running) ||
		gotQ[StatePausedFailures] != int64(lastSnap.PausedFailures) {
		t.Fatalf("queue depth gauges = %v, want queued=%d running=%d paused=%d",
			gotQ, lastSnap.Queued, lastSnap.Running, lastSnap.PausedFailures)
	}

	bGauge := byName[MetricBudgetUtilizationRatio].Data.(metricdata.Gauge[float64])
	gotB := make(map[string]float64)
	for _, dp := range bGauge.DataPoints {
		gotB[attrMap(dp.Attributes)[AttrResource]] = dp.Value
	}
	if math.Abs(gotB[ResourceCPU]-lastSnap.CPUBudgetRatio) > 1e-9 ||
		math.Abs(gotB[ResourceMemory]-lastSnap.MemBudgetRatio) > 1e-9 {
		t.Fatalf("budget gauges = %v, want cpu=%v mem=%v",
			gotB, lastSnap.CPUBudgetRatio, lastSnap.MemBudgetRatio)
	}
}

func indexMetrics(rm metricdata.ResourceMetrics) map[string]metricdata.Metrics {
	out := make(map[string]metricdata.Metrics)
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			out[m.Name] = m
		}
	}
	return out
}

func metricNames(m map[string]metricdata.Metrics) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func attrMap(set attribute.Set) map[string]string {
	out := make(map[string]string, set.Len())
	for _, kv := range set.ToSlice() {
		out[string(kv.Key)] = kv.Value.Emit()
	}
	return out
}

func assertAttrSetAllowed(t *testing.T, metricName string, set attribute.Set) {
	t.Helper()
	m := attrMap(set)
	if err := ValidateAttributes(m); err != nil {
		t.Fatalf("metric %q emitted disallowed attributes %v: %v", metricName, m, err)
	}
}

func assertMetricAttributesAllowed(t *testing.T, metricName string, data metricdata.Aggregation) {
	t.Helper()
	switch agg := data.(type) {
	case metricdata.Sum[int64]:
		for _, dp := range agg.DataPoints {
			assertAttrSetAllowed(t, metricName, dp.Attributes)
		}
	case metricdata.Sum[float64]:
		for _, dp := range agg.DataPoints {
			assertAttrSetAllowed(t, metricName, dp.Attributes)
		}
	case metricdata.Gauge[int64]:
		for _, dp := range agg.DataPoints {
			assertAttrSetAllowed(t, metricName, dp.Attributes)
		}
	case metricdata.Gauge[float64]:
		for _, dp := range agg.DataPoints {
			assertAttrSetAllowed(t, metricName, dp.Attributes)
		}
	case metricdata.Histogram[float64]:
		for _, dp := range agg.DataPoints {
			assertAttrSetAllowed(t, metricName, dp.Attributes)
		}
	default:
		t.Fatalf("metric %q has unexpected aggregation type %T", metricName, data)
	}
}

func assertProtoAttributesAllowed(t *testing.T, m *metricspb.Metric) {
	t.Helper()
	switch d := m.Data.(type) {
	case *metricspb.Metric_Sum:
		for _, dp := range d.Sum.GetDataPoints() {
			attrs := make(map[string]string, len(dp.GetAttributes()))
			for _, kv := range dp.GetAttributes() {
				attrs[kv.GetKey()] = kv.GetValue().GetStringValue()
			}
			if err := ValidateAttributes(attrs); err != nil {
				t.Fatalf("wire metric %q emitted disallowed attributes %v: %v", m.GetName(), attrs, err)
			}
		}
	case *metricspb.Metric_Gauge:
		for _, dp := range d.Gauge.GetDataPoints() {
			attrs := make(map[string]string, len(dp.GetAttributes()))
			for _, kv := range dp.GetAttributes() {
				attrs[kv.GetKey()] = kv.GetValue().GetStringValue()
			}
			if err := ValidateAttributes(attrs); err != nil {
				t.Fatalf("wire metric %q emitted disallowed attributes %v: %v", m.GetName(), attrs, err)
			}
		}
	case *metricspb.Metric_Histogram:
		for _, dp := range d.Histogram.GetDataPoints() {
			attrs := make(map[string]string, len(dp.GetAttributes()))
			for _, kv := range dp.GetAttributes() {
				attrs[kv.GetKey()] = kv.GetValue().GetStringValue()
			}
			if err := ValidateAttributes(attrs); err != nil {
				t.Fatalf("wire metric %q emitted disallowed attributes %v: %v", m.GetName(), attrs, err)
			}
		}
	default:
		t.Fatalf("wire metric %q has unexpected data type %T", m.GetName(), m.Data)
	}
}

func TestIndependentCSVWritersKeepBothSegments(t *testing.T) {
	dir := t.TempDir()
	cfg := CSVConfig{Dir: dir, Now: func() time.Time { return time.Unix(1, 0) }}
	for range 2 {
		em, err := NewCSVEmitter(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if err := em.RecordRun(t.Context(), sampleRunRecord()); err != nil {
			t.Fatal(err)
		}
		if err := em.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.csv"))
	if err != nil || len(files) != 2 {
		t.Fatalf("finalized segments %v, error %v", files, err)
	}
}

func TestOTELEmitterItemQuarantinedGauge(t *testing.T) {
	ctx := context.Background()
	reader := sdkmetric.NewManualReader(sdkmetric.WithTemporalitySelector(cumulativeTemporality))
	em, err := newOTELEmitterWithManualReader(reader, "labexp-test", time.Now)
	if err != nil {
		t.Fatal(err)
	}
	snap := SchedulerSnapshot{Quarantine: []ItemQuarantine{
		{Repo: "toy", Experiment: "bad", Quarantined: true},
		{Repo: "toy", Experiment: "good"},
	}}
	if err := em.RecordScheduler(ctx, snap); err != nil {
		t.Fatal(err)
	}
	// Release: the same series flips to 0 (gauge, not a counter).
	snap.Quarantine[0].Quarantined = false
	if err := em.RecordScheduler(ctx, snap); err != nil {
		t.Fatal(err)
	}
	snap.Quarantine[0].Quarantined = true
	if err := em.RecordScheduler(ctx, snap); err != nil {
		t.Fatal(err)
	}
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatal(err)
	}
	g, ok := indexMetrics(rm)[MetricItemQuarantined].Data.(metricdata.Gauge[int64])
	if !ok {
		t.Fatalf("missing %s", MetricItemQuarantined)
	}
	got := map[string]int64{}
	for _, dp := range g.DataPoints {
		attrs := attrMap(dp.Attributes)
		if len(attrs) != 2 || attrs[AttrRepo] != "toy" {
			t.Fatalf("labels must be exactly repo+experiment, got %v", attrs)
		}
		got[attrs[AttrExperiment]] = dp.Value
	}
	if len(got) != 2 || got["bad"] != 1 || got["good"] != 0 {
		t.Fatalf("gauge values %v", got)
	}
	if err := (SchedulerSnapshot{Quarantine: []ItemQuarantine{{Repo: "", Experiment: "x"}}}).Validate(); err == nil {
		t.Fatal("invalid label value must be rejected")
	}
}

func TestOTELEmitterRotationCycleGauge(t *testing.T) {
	ctx := context.Background()
	reader := sdkmetric.NewManualReader(sdkmetric.WithTemporalitySelector(cumulativeTemporality))
	em, err := newOTELEmitterWithManualReader(reader, "labexp-test", time.Now)
	if err != nil {
		t.Fatal(err)
	}
	if err := em.RecordScheduler(ctx, SchedulerSnapshot{RotationCycle: 7}); err != nil {
		t.Fatal(err)
	}
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatal(err)
	}
	g, ok := indexMetrics(rm)[MetricRotationCycle].Data.(metricdata.Gauge[int64])
	if !ok || len(g.DataPoints) != 1 || g.DataPoints[0].Value != 7 {
		t.Fatalf("rotation gauge = %+v ok=%v", g, ok)
	}
	if n := len(attrMap(g.DataPoints[0].Attributes)); n != 0 {
		t.Fatalf("rotation gauge must have no labels, got %d", n)
	}
	if err := (SchedulerSnapshot{RotationCycle: -1}).Validate(); err == nil {
		t.Fatal("negative cycle must be rejected")
	}
}
