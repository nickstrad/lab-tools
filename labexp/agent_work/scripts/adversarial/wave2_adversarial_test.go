//go:build adversarial

package adversarial

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/config"
	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/hostguard"
	"github.com/nickstrad/lab-tools/labexp/internal/parser"
	"github.com/nickstrad/lab-tools/labexp/internal/telemetry"
)

func TestAdversarialW2ConfigAndTemplateAttacks(t *testing.T) {
	t.Run("oversized_manifest_over_1mib_rejected", func(t *testing.T) {
		oversized := bytes.Repeat([]byte(" "), config.MaxManifestBytes+1)
		if _, err := config.Parse(oversized, config.FormatYAML); !errors.Is(err, config.ErrManifestTooLarge) {
			t.Fatalf("Parse(>1MiB) err = %v, want ErrManifestTooLarge", err)
		}

		// Also verify LoadFile enforces the 1 MiB cap on disk.
		p := filepath.Join(t.TempDir(), "huge.yaml")
		if err := os.WriteFile(p, oversized, 0o600); err != nil {
			t.Fatalf("write huge.yaml: %v", err)
		}
		if _, err := config.LoadFile(p); !errors.Is(err, config.ErrManifestTooLarge) {
			t.Fatalf("LoadFile(>1MiB) err = %v, want ErrManifestTooLarge", err)
		}
	})

	t.Run("multi_document_yaml_smuggling_rejected", func(t *testing.T) {
		smuggled := `
apiVersion: labexp/v1
repo:
  slug: demo
experiments:
  - slug: exp-1
    kind: dst
    backend: local
    seedMode: none
    command:
      argv: ["echo", "ok"]
      parser: exit-code
    resources:
      estCpuMillis: 100
      estMemoryMb: 64
      maxMemoryMb: 128
      timeoutSec: 30
---
apiVersion: labexp/v1
repo:
  slug: smuggled-second-doc
experiments:
  - slug: pwn
    kind: script
    backend: local
    seedMode: none
    command:
      argv: ["id"]
      parser: exit-code
    resources:
      estCpuMillis: 100
      estMemoryMb: 64
      maxMemoryMb: 128
      timeoutSec: 30
`
		if _, err := config.Parse([]byte(smuggled), config.FormatYAML); !errors.Is(err, domain.ErrInvalid) {
			t.Fatalf("multi-doc YAML smuggling err = %v, want domain.ErrInvalid", err)
		}

		// Trailing second JSON object smuggling must also fail.
		jsonSmuggled := `{"apiVersion":"labexp/v1","repo":{"slug":"demo"},"experiments":[{"slug":"e1","kind":"dst","backend":"local","seedMode":"none","command":{"argv":["echo","ok"],"parser":"exit-code"},"resources":{"estCpuMillis":100,"estMemoryMb":64,"maxMemoryMb":128,"timeoutSec":30}}]}{"smuggled":true}`
		if _, err := config.Parse([]byte(jsonSmuggled), config.FormatJSON); !errors.Is(err, domain.ErrInvalid) {
			t.Fatalf("trailing JSON object smuggling err = %v, want domain.ErrInvalid", err)
		}
	})

	t.Run("unknown_field_smuggling_rejected", func(t *testing.T) {
		cases := []struct {
			name string
			yaml string
		}{
			{
				name: "top_level_unknown",
				yaml: `
apiVersion: labexp/v1
smuggledTop: true
repo:
  slug: demo
experiments:
  - slug: e1
    kind: dst
    backend: local
    seedMode: none
    command:
      argv: ["echo", "ok"]
      parser: exit-code
    resources:
      estCpuMillis: 100
      estMemoryMb: 64
      maxMemoryMb: 128
      timeoutSec: 30
`,
			},
			{
				name: "command_shell_smuggling",
				yaml: `
apiVersion: labexp/v1
repo:
  slug: demo
experiments:
  - slug: e1
    kind: dst
    backend: local
    seedMode: none
    command:
      argv: ["echo", "ok"]
      shell: "/bin/sh -c"
      parser: exit-code
    resources:
      estCpuMillis: 100
      estMemoryMb: 64
      maxMemoryMb: 128
      timeoutSec: 30
`,
			},
			{
				name: "resources_unknown",
				yaml: `
apiVersion: labexp/v1
repo:
  slug: demo
experiments:
  - slug: e1
    kind: dst
    backend: local
    seedMode: none
    command:
      argv: ["echo", "ok"]
      parser: exit-code
    resources:
      estCpuMillis: 100
      estMemoryMb: 64
      maxMemoryMb: 128
      timeoutSec: 30
      privileged: true
`,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if _, err := config.Parse([]byte(tc.yaml), config.FormatYAML); !errors.Is(err, domain.ErrInvalid) {
					t.Fatalf("%s: expected domain.ErrInvalid, got %v", tc.name, err)
				}
			})
		}
	})

}
func TestAdversarialW2ParserHostileStreams(t *testing.T) {
	t.Run("giant_5mib_single_line_without_newline", func(t *testing.T) {
		giant := bytes.Repeat([]byte("X"), 5<<20) // 5 MiB, zero '\n'
		kinds := []domain.ParserKind{
			domain.ParserGoTestJSON,
			domain.ParserGoFuzz,
			domain.ParserCSVAssert,
			domain.ParserExitCode,
		}
		for _, kind := range kinds {
			t.Run(string(kind), func(t *testing.T) {
				start := time.Now()
				resFail, err := parser.Parse(kind, giant, giant, 1, "")
				if err != nil {
					t.Fatalf("parser %s failed on 5MiB single line (exit 1): %v", kind, err)
				}
				if err := resFail.Validate(); err != nil {
					t.Fatalf("parser %s returned invalid ParseResult: %v", kind, err)
				}
				if resFail.SeedsFailed < 1 {
					t.Errorf("parser %s: expected SeedsFailed >= 1 on exit 1, got %d", kind, resFail.SeedsFailed)
				}
				if resFail.FailureFingerprint == "" {
					t.Errorf("parser %s: expected non-empty FailureFingerprint on exit 1", kind)
				}

				resPass, err := parser.Parse(kind, giant, nil, 0, "")
				if err != nil {
					t.Fatalf("parser %s failed on 5MiB single line (exit 0): %v", kind, err)
				}
				if err := resPass.Validate(); err != nil {
					t.Fatalf("parser %s returned invalid ParseResult (exit 0): %v", kind, err)
				}
				if elapsed := time.Since(start); elapsed > 3*time.Second {
					t.Errorf("parser %s took too long on 5MiB single line: %s", kind, elapsed)
				}
			})
		}
	})

	t.Run("gotestjson_truncated_corrupt_panic_and_ansi", func(t *testing.T) {
		hostileStdout := strings.Join([]string{
			`{"Action":"run","Package":"example.com/p","Test":"TestOk"}`,
			`{"Action":"pass","Package":"example.com/p","Test":"TestOk","Elapsed":0.01}`,
			`{"Action":"run","Package":"example.com/p","Test":"TestCrash"}`,
			"\x1b[31m\x1b[1mpanic: runtime error: invalid memory address or nil pointer dereference\x1b[0m",
			"[signal SIGSEGV: segmentation violation code=0x1 addr=0x0 pc=0x55a1bc]",
			"goroutine 42 [running]:",
			"example.com/p.TestCrash(0xc000123400)",
			"\t/tmp/labexp-work-12345/crash_test.go:19 +0x3c",
			`{"Action":"output","Package":"example.com/p","Test":"TestCrash","Output":"TRUNCATED_JSON`,
			string([]byte{0xff, 0xfe, 0x00, '{', '"', 'A', 'c', 't'}),
			`{"Action":"output","Package":"example.com/p","Test":"TestCrash","Output":"REPLAY: go test ./p -run=^TestCrash$ -seed=99\n"}`,
			`{"Action":"fail","Package":"example.com/p","Test":"TestCrash","Elapsed":0.02}`,
		}, "\n")

		res, err := parser.Parse(domain.ParserGoTestJSON, []byte(hostileStdout), []byte("\x1b[31mstderr noise\x00\xff"), 1, "")
		if err != nil {
			t.Fatalf("go-test-json failed on hostile stream: %v", err)
		}
		if err := res.Validate(); err != nil {
			t.Fatalf("go-test-json produced invalid ParseResult: %v", err)
		}
		if res.SeedsPassed != 1 || res.SeedsFailed != 1 {
			t.Errorf("got passed=%d failed=%d, want passed=1 failed=1", res.SeedsPassed, res.SeedsFailed)
		}
		if res.FailureFingerprint == "" {
			t.Error("expected non-empty FailureFingerprint")
		}
		if !strings.Contains(res.ReplayCmd, "go test ./p -run=^TestCrash$ -seed=99") {
			t.Errorf("expected ReplayCmd to preserve replay command, got %q", res.ReplayCmd)
		}
	})

	t.Run("fingerprint_stability_across_volatile_tokens", func(t *testing.T) {
		runA := strings.Join([]string{
			`{"Action":"run","Package":"example.com/sim","Test":"TestInvariant"}`,
			`{"Action":"output","Package":"example.com/sim","Test":"TestInvariant","Output":"2026-12-03T15:01:02.123456Z ERROR invariant violated at 0xc000123400 in /tmp/labexp-work-111111/state.go:88\n"}`,
			`{"Action":"output","Package":"example.com/sim","Test":"TestInvariant","Output":"goroutine 42 pid=1001 failed after 12.34ms (0.01s)\n"}`,
			`{"Action":"fail","Package":"example.com/sim","Test":"TestInvariant","Elapsed":0.01}`,
		}, "\n")
		runB := strings.Join([]string{
			`{"Action":"run","Package":"example.com/sim","Test":"TestInvariant"}`,
			`{"Action":"output","Package":"example.com/sim","Test":"TestInvariant","Output":"2026-12-09T23:59:58.987654Z ERROR invariant violated at 0xc000deadbeef in /tmp/labexp-work-999999/state.go:88\n"}`,
			`{"Action":"output","Package":"example.com/sim","Test":"TestInvariant","Output":"goroutine 8192 pid=65432 failed after 987.65ms (4.56s)\n"}`,
			`{"Action":"fail","Package":"example.com/sim","Test":"TestInvariant","Elapsed":4.56}`,
		}, "\n")

		resA, err := parser.Parse(domain.ParserGoTestJSON, []byte(runA), nil, 1, "")
		if err != nil {
			t.Fatalf("parse runA: %v", err)
		}
		resB, err := parser.Parse(domain.ParserGoTestJSON, []byte(runB), nil, 1, "")
		if err != nil {
			t.Fatalf("parse runB: %v", err)
		}
		if resA.FailureFingerprint == "" || resB.FailureFingerprint == "" {
			t.Fatalf("expected non-empty fingerprints: A=%q B=%q", resA.FailureFingerprint, resB.FailureFingerprint)
		}
		if resA.FailureFingerprint != resB.FailureFingerprint {
			t.Errorf("unstable FailureFingerprint across volatile tokens:\n  A=%s\n  B=%s",
				resA.FailureFingerprint, resB.FailureFingerprint)
		}

		// Also verify clock-only timestamps and macOS /var/folders temp paths normalize identically.
		fp1 := parser.Fingerprint(domain.ParserExitCode, "12:34:56.789 panic at 0xdead0001 in /var/folders/ab/cd/T/run-1/x.go (15ms)")
		fp2 := parser.Fingerprint(domain.ParserExitCode, "01:02:03.004 panic at 0xbeef9999 in /tmp/run-2/x.go (2.5s)")
		if fp1 == "" || fp1 != fp2 {
			t.Errorf("Fingerprint direct normalization mismatch: fp1=%q fp2=%q", fp1, fp2)
		}
	})
}

func validTelemetryRunRecord() telemetry.RunRecord {
	return telemetry.RunRecord{
		Repo:         "adv-repo",
		Experiment:   "adv-exp",
		Kind:         domain.KindDST,
		Backend:      domain.BackendLocal,
		Status:       domain.RunPassed,
		Duration:     150 * time.Millisecond,
		CPUSeconds:   0.12,
		PeakRSSBytes: 16 << 20,
		SeedsPassed:  5,
		SeedsFailed:  0,
		SeedsSkipped: 1,
		SeedCursor:   6,
		FinishedAt:   time.Now().UTC(),
	}
}

func TestAdversarialW2TelemetryNastyFaults(t *testing.T) {
	t.Run("drip_feed_server_aborts_at_timeout_no_goroutine_leak", func(t *testing.T) {
		baseline := runtime.NumGoroutine()

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			flusher, ok := w.(http.Flusher)
			w.Header().Set("Content-Type", "application/x-protobuf")
			w.WriteHeader(http.StatusOK)
			if ok {
				flusher.Flush()
			}
			// Drip 1 byte every 200ms until client aborts or 10s elapse.
			ticker := time.NewTicker(200 * time.Millisecond)
			defer ticker.Stop()
			limit := time.NewTimer(10 * time.Second)
			defer limit.Stop()
			for {
				select {
				case <-r.Context().Done():
					return
				case <-limit.C:
					return
				case <-ticker.C:
					if _, err := w.Write([]byte("x")); err != nil {
						return
					}
					if ok {
						flusher.Flush()
					}
				}
			}
		}))
		defer srv.Close()

		ctx := context.Background()
		em, err := telemetry.NewOTELEmitter(ctx, telemetry.OTELConfig{
			Endpoint:      srv.URL,
			ExportTimeout: 350 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("NewOTELEmitter: %v", err)
		}

		if err := em.RecordRun(ctx, validTelemetryRunRecord()); err != nil {
			t.Fatalf("RecordRun: %v", err)
		}

		start := time.Now()
		flushErr := em.Flush(ctx)
		elapsed := time.Since(start)
		if flushErr == nil {
			t.Fatal("expected drip-feed server export to time out and return error")
		}
		if elapsed > 2*time.Second {
			t.Errorf("drip-feed Flush took %s, expected abort near ExportTimeout (350ms)", elapsed)
		}

		closeCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		defer cancel()
		_ = em.Close(closeCtx)
		srv.Close()

		AssertNoGoroutineLeak(t, baseline, 4)
	})

	t.Run("oversized_20mib_error_body_bounded", func(t *testing.T) {
		var bytesWritten atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			chunk := bytes.Repeat([]byte("Z"), 64*1024)
			for range 320 { // 20 MiB
				n, err := w.Write(chunk)
				bytesWritten.Add(int64(n))
				if err != nil {
					return
				}
			}
		}))
		defer srv.Close()

		ctx := context.Background()
		em, err := telemetry.NewOTELEmitter(ctx, telemetry.OTELConfig{
			Endpoint:      srv.URL,
			ExportTimeout: 3 * time.Second,
		})
		if err != nil {
			t.Fatalf("NewOTELEmitter: %v", err)
		}
		defer func() {
			cctx, cancel := context.WithTimeout(ctx, time.Second)
			defer cancel()
			_ = em.Close(cctx)
		}()

		if err := em.RecordRun(ctx, validTelemetryRunRecord()); err != nil {
			t.Fatalf("RecordRun: %v", err)
		}
		flushErr := em.Flush(ctx)
		if flushErr == nil {
			t.Fatal("expected HTTP 500 error for 20MiB error body")
		}
		if len(flushErr.Error()) > 1024 {
			t.Errorf("error message unbounded: len=%d", len(flushErr.Error()))
		}
		// Check whether the underlying OTLP HTTP client bounded response reading
		// or drained the entire 20 MiB body into memory/discard.
		if written := bytesWritten.Load(); written > 8<<20 {
			t.Errorf("RELIABILITY FINDING [telemetry/otel.go]: OTLP HTTP client read %d bytes from 20 MiB error body (unbounded response drain)", written)
		}
	})

	t.Run("high_cardinality_label_smuggling_rejected", func(t *testing.T) {
		smuggledAttrs := []map[string]string{
			{"run_id": "run-12345"},
			{"seed": "987654321"},
			{"pod_uid": "550e8400-e29b-41d4-a716-446655440000"},
			{"commit_sha": "deadbeef"},
			{"error": "panic: nil pointer"},
			{"Repo": "case-smuggle"},
			{" repo ": "whitespace-key"},
			{telemetry.AttrRepo: strings.Repeat("r", telemetry.MaxAttrValueLen+1)},
			{telemetry.AttrExperiment: "bad\nline"},
			{telemetry.AttrExperiment: "bad\x00nul"},
		}
		for i, attrs := range smuggledAttrs {
			if err := telemetry.ValidateAttributes(attrs); !errors.Is(err, telemetry.ErrDisallowedAttribute) {
				t.Errorf("ValidateAttributes case %d (%v): expected ErrDisallowedAttribute, got %v", i, attrs, err)
			}
		}

		// RecordRun must reject high-cardinality/oversized/malformed fields.
		badRecs := []telemetry.RunRecord{
			func() telemetry.RunRecord {
				r := validTelemetryRunRecord()
				r.Repo = strings.Repeat("x", telemetry.MaxAttrValueLen+1)
				return r
			}(),
			func() telemetry.RunRecord { r := validTelemetryRunRecord(); r.Experiment = "exp\nrun_id=999"; return r }(),
			func() telemetry.RunRecord { r := validTelemetryRunRecord(); r.Status = domain.RunRunning; return r }(),
			func() telemetry.RunRecord { r := validTelemetryRunRecord(); r.CPUSeconds = math.NaN(); return r }(),
			func() telemetry.RunRecord { r := validTelemetryRunRecord(); r.CPUSeconds = math.Inf(1); return r }(),
			func() telemetry.RunRecord { r := validTelemetryRunRecord(); r.PeakRSSBytes = -1; return r }(),
			func() telemetry.RunRecord { r := validTelemetryRunRecord(); r.SeedsPassed = -1; return r }(),
		}
		csvEm, err := telemetry.NewCSVEmitter(telemetry.CSVConfig{Dir: t.TempDir()})
		if err != nil {
			t.Fatalf("NewCSVEmitter: %v", err)
		}
		defer func() { _ = csvEm.Close(context.Background()) }()

		for i, rec := range badRecs {
			if err := csvEm.RecordRun(context.Background(), rec); !errors.Is(err, telemetry.ErrInvalidRecord) {
				t.Errorf("CSVEmitter.RecordRun bad case %d: expected ErrInvalidRecord, got %v", i, err)
			}
		}
	})

	t.Run("concurrent_storm_otel_and_csv_zero_races_zero_tmp_leaks", func(t *testing.T) {
		baseline := runtime.NumGoroutine()

		okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, 4<<20))
			w.WriteHeader(http.StatusOK)
		}))
		defer okSrv.Close()

		ctx := context.Background()
		otelEm, err := telemetry.NewOTELEmitter(ctx, telemetry.OTELConfig{
			Endpoint:       okSrv.URL,
			ExportTimeout:  2 * time.Second,
			ExportInterval: 50 * time.Millisecond, // exercise periodic reader concurrently too!
		})
		if err != nil {
			t.Fatalf("NewOTELEmitter: %v", err)
		}

		csvDir := t.TempDir()
		csvEm, err := telemetry.NewCSVEmitter(telemetry.CSVConfig{
			Dir:               csvDir,
			Prefix:            "storm",
			MaxRowsPerSegment: 5,
		})
		if err != nil {
			t.Fatalf("NewCSVEmitter: %v", err)
		}

		multi := telemetry.NewMultiEmitter(otelEm, csvEm)

		const workers = 12
		var wg sync.WaitGroup
		wg.Add(workers)
		for w := range workers {
			go func(id int) {
				defer wg.Done()
				for i := range 25 {
					rec := validTelemetryRunRecord()
					rec.SeedCursor = int64(id*100 + i + 1)
					_ = multi.RecordRun(ctx, rec)
					_ = multi.RecordScheduler(ctx, telemetry.SchedulerSnapshot{
						Queued:         i,
						Running:        id % 4,
						PausedFailures: 0,
						CPUBudgetRatio: 0.5,
						MemBudgetRatio: 0.4,
						Accepted:       int64(i),
						Processed:      int64(i),
					})
					_ = multi.RecordHeartbeat(ctx, "adv-daemon")
					if i%7 == 0 {
						_ = multi.Flush(ctx)
					}
					if id%4 == 0 && i == 20 {
						// Concurrent Close storm!
						_ = multi.Close(ctx)
					}
				}
			}(w)
		}
		wg.Wait()

		// Final idempotent Close must succeed cleanly.
		if err := multi.Close(ctx); err != nil {
			t.Errorf("final multi.Close: %v", err)
		}

		// Verify zero leftover .tmp files and valid CSV segments on disk.
		entries, err := os.ReadDir(csvDir)
		if err != nil {
			t.Fatalf("ReadDir(%q): %v", csvDir, err)
		}
		csvCount := 0
		for _, ent := range entries {
			name := ent.Name()
			if strings.HasSuffix(name, ".tmp") || strings.Contains(name, ".tmp") {
				t.Errorf("leftover temp file in CSV dir: %s", name)
				continue
			}
			if !strings.HasSuffix(name, ".csv") {
				continue
			}
			csvCount++
			f, err := os.Open(filepath.Join(csvDir, name))
			if err != nil {
				t.Errorf("open %s: %v", name, err)
				continue
			}
			rows, err := csv.NewReader(f).ReadAll()
			_ = f.Close()
			if err != nil {
				t.Errorf("parse CSV %s: %v", name, err)
				continue
			}
			if len(rows) < 2 {
				t.Errorf("CSV %s has %d rows, expected header + >=1 data row", name, len(rows))
			}
			if !slices.Equal(rows[0], telemetry.CSVHeader()) {
				t.Errorf("CSV %s header mismatch: got %v", name, rows[0])
			}
		}
		if csvCount == 0 {
			t.Error("expected at least one finalized .csv segment from concurrent storm")
		}

		okSrv.Close()
		AssertNoGoroutineLeak(t, baseline, 4)
	})
}
func TestAdversarialW2HostguardFaults(t *testing.T) {
	t.Run("non_finite_and_negative_readings_fail_closed", func(t *testing.T) {
		limits := hostguard.DefaultLimits()
		hostileReadings := []hostguard.Reading{
			{Load1m: math.NaN(), MemAvailMB: 8192, DiskFreeGB: 100},
			{Load1m: math.Inf(1), MemAvailMB: 8192, DiskFreeGB: 100},
			{Load1m: math.Inf(-1), MemAvailMB: 8192, DiskFreeGB: 100},
			{Load1m: -0.1, MemAvailMB: 8192, DiskFreeGB: 100},
			{Load1m: 1.0, MemAvailMB: -1, DiskFreeGB: 100},
			{Load1m: 1.0, MemAvailMB: 8192, DiskFreeGB: -1},
		}
		for i, rd := range hostileReadings {
			dec := hostguard.Evaluate(rd, limits)
			if dec.Allowed {
				t.Errorf("hostile reading %d (%+v) was allowed; must fail closed", i, rd)
			}
			if len(dec.Reasons) == 0 {
				t.Errorf("hostile reading %d had empty reasons", i)
			}
		}
	})

	t.Run("oversized_and_corrupted_procfs_files_rejected", func(t *testing.T) {
		huge := bytes.Repeat([]byte("A"), 128*1024)
		if _, err := hostguard.ParseLoadAvg(huge); !errors.Is(err, hostguard.ErrInvalidReading) {
			t.Errorf("ParseLoadAvg(128KiB) err = %v, want ErrInvalidReading", err)
		}
		if _, err := hostguard.ParseMemAvailableMB(huge); !errors.Is(err, hostguard.ErrInvalidReading) {
			t.Errorf("ParseMemAvailableMB(128KiB) err = %v, want ErrInvalidReading", err)
		}
		for _, badLoad := range []string{"", "NaN 0.1 0.1", "Inf 0.1 0.1", "-1.5 0.1 0.1", "abc"} {
			if _, err := hostguard.ParseLoadAvg([]byte(badLoad)); !errors.Is(err, hostguard.ErrInvalidReading) {
				t.Errorf("ParseLoadAvg(%q) err = %v, want ErrInvalidReading", badLoad, err)
			}
		}
		for _, badMem := range []string{
			"",
			"MemFree: 1000 kB\n",
			"MemAvailable:\n",
			"MemAvailable: -100 kB\n",
			"MemAvailable: 9999999999999999999999999 kB\n",
			"MemAvailable: 1024 MB\n",
			strings.Repeat("X", 64*1024), // exact 64KiB single line with no newline
		} {
			if _, err := hostguard.ParseMemAvailableMB([]byte(badMem)); !errors.Is(err, hostguard.ErrInvalidReading) {
				t.Errorf("ParseMemAvailableMB(%q) err = %v, want ErrInvalidReading", badMem[:min(len(badMem), 40)], err)
			}
		}
	})
}
