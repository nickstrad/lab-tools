package runner_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/runner"
)

func i64(v int64) *int64 { return &v }

func sampleLocalRequest(t *testing.T, mode domain.SeedMode) runner.Request {
	t.Helper()
	req := runner.Request{
		RunID: 1,
		Repo: domain.Repo{
			ID:   1,
			Slug: domain.MustSlug("object-store"),
		},
		Experiment: domain.Experiment{
			ID:         1,
			RepoID:     1,
			Slug:       domain.MustSlug("dst-e1"),
			Kind:       domain.KindDST,
			Backend:    domain.BackendLocal,
			SeedMode:   mode,
			Enabled:    true,
			SeedCursor: 1,
			Spec: domain.ExperimentSpec{
				Command: domain.CommandSpec{
					Argv:   []string{"echo", "hello"},
					Parser: domain.ParserExitCode,
				},
				Resources: domain.ResourceSpec{
					EstCPUMillis: 1000,
					EstMemoryMB:  256,
					MaxMemoryMB:  512,
					TimeoutSec:   60,
				},
			},
		},
		ArtifactDir: t.TempDir(),
	}
	switch mode {
	case domain.SeedModeLoop, domain.SeedModeRange:
		req.SeedBase = i64(1)
		req.SeedCount = i64(10)
	case domain.SeedModeDuration:
		req.Duration = 30 * time.Second
	}
	return req
}

func TestRequestValidate(t *testing.T) {
	for _, mode := range domain.AllSeedModes() {
		t.Run("valid_"+string(mode), func(t *testing.T) {
			req := sampleLocalRequest(t, mode)
			if err := req.Validate(domain.BackendLocal); err != nil {
				t.Fatalf("expected valid request for %s, got %v", mode, err)
			}
		})
	}

	cases := []struct {
		name    string
		mutate  func(*runner.Request)
		backend domain.Backend
		wantErr error
	}{
		{
			name:    "non_positive_run_id",
			mutate:  func(r *runner.Request) { r.RunID = 0 },
			backend: domain.BackendLocal,
			wantErr: runner.ErrInvalidRequest,
		},
		{
			name:    "backend_mismatch",
			mutate:  func(r *runner.Request) {},
			backend: domain.BackendK8s,
			wantErr: runner.ErrBackendMismatch,
		},
		{
			name:    "empty_artifact_dir",
			mutate:  func(r *runner.Request) { r.ArtifactDir = "   " },
			backend: domain.BackendLocal,
			wantErr: runner.ErrInvalidRequest,
		},
		{
			name:    "seed_base_without_count",
			mutate:  func(r *runner.Request) { r.SeedBase = i64(1); r.SeedCount = nil },
			backend: domain.BackendLocal,
			wantErr: runner.ErrInvalidRequest,
		},
		{
			name: "seed_overflow",
			mutate: func(r *runner.Request) {
				r.Experiment.SeedMode = domain.SeedModeRange
				r.SeedBase = i64(math.MaxInt64 - 5)
				r.SeedCount = i64(10)
			},
			backend: domain.BackendLocal,
			wantErr: runner.ErrInvalidRequest,
		},
		{
			name: "loop_missing_seeds",
			mutate: func(r *runner.Request) {
				r.Experiment.SeedMode = domain.SeedModeLoop
				r.SeedBase = nil
				r.SeedCount = nil
			},
			backend: domain.BackendLocal,
			wantErr: runner.ErrInvalidRequest,
		},
		{
			name: "duration_missing_duration",
			mutate: func(r *runner.Request) {
				r.Experiment.SeedMode = domain.SeedModeDuration
				r.Duration = 0
			},
			backend: domain.BackendLocal,
			wantErr: runner.ErrInvalidRequest,
		},
		{
			name:    "negative_duration",
			mutate:  func(r *runner.Request) { r.Duration = -time.Second },
			backend: domain.BackendLocal,
			wantErr: runner.ErrInvalidRequest,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := sampleLocalRequest(t, domain.SeedModeNone)
			tc.mutate(&req)
			err := req.Validate(tc.backend)
			if err == nil {
				t.Fatalf("expected error %v, got nil", tc.wantErr)
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("expected error wrapping %v, got %v", tc.wantErr, err)
			}
		})
	}
}

func TestDefaultTemplateRenderer(t *testing.T) {
	vars := runner.TemplateVars{
		Seed:        i64(42),
		SeedBase:    i64(10),
		SeedCount:   i64(50),
		Duration:    "5m",
		ArtifactDir: "/tmp/art",
		WorkDir:     "/tmp/work",
	}

	validCases := []struct {
		in   string
		want string
	}{
		{"plain-arg", "plain-arg"},
		{"-seed={{.Seed}}", "-seed=42"},
		{"-seed={{ .Seed }}", "-seed=42"},
		{"{{.SeedBase}}..{{.SeedCount}}", "10..50"},
		{"-fuzztime={{.Duration}}", "-fuzztime=5m"},
		{"{{.ArtifactDir}}/eventlogs", "/tmp/art/eventlogs"},
		{"{{.WorkDir}}/testdata", "/tmp/work/testdata"},
	}
	for _, tc := range validCases {
		got, err := runner.DefaultTemplateRenderer(tc.in, vars)
		if err != nil {
			t.Fatalf("DefaultTemplateRenderer(%q) error = %v", tc.in, err)
		}
		if got != tc.want {
			t.Fatalf("DefaultTemplateRenderer(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	errCases := []struct {
		name string
		in   string
		vars runner.TemplateVars
	}{
		{"unknown_var", "{{.Unknown}}", vars},
		{"unclosed", "{{.Seed", vars},
		{"unmatched_close", "foo}}", vars},
		{"nested_open", "{{ {{.Seed}} }}", vars},
		{"missing_seed", "{{.Seed}}", runner.TemplateVars{ArtifactDir: "/a", WorkDir: "/w"}},
		{"missing_seed_base", "{{.SeedBase}}", runner.TemplateVars{ArtifactDir: "/a", WorkDir: "/w"}},
		{"missing_seed_count", "{{.SeedCount}}", runner.TemplateVars{ArtifactDir: "/a", WorkDir: "/w"}},
		{"missing_duration", "{{.Duration}}", runner.TemplateVars{ArtifactDir: "/a", WorkDir: "/w"}},
		{"missing_artifact_dir", "{{.ArtifactDir}}", runner.TemplateVars{WorkDir: "/w"}},
		{"missing_work_dir", "{{.WorkDir}}", runner.TemplateVars{ArtifactDir: "/a"}},
	}
	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := runner.DefaultTemplateRenderer(tc.in, tc.vars)
			if !errors.Is(err, runner.ErrTemplateVar) {
				t.Fatalf("expected ErrTemplateVar, got %v", err)
			}
		})
	}
}

func TestFormatDurationAndReplayCmd(t *testing.T) {
	durCases := []struct {
		in   time.Duration
		want string
	}{
		{0, ""},
		{30 * time.Second, "30s"},
		{5 * time.Minute, "5m"},
		{2 * time.Hour, "2h"},
		{90 * time.Second, "1m30s"},
		{250 * time.Millisecond, "250ms"},
	}
	for _, tc := range durCases {
		if got := runner.FormatDuration(tc.in); got != tc.want {
			t.Errorf("FormatDuration(%s) = %q, want %q", tc.in, got, tc.want)
		}
	}

	got := runner.FormatReplayCmd(
		[]string{"go", "test", "-run", "^TestFoo$", "arg with space", "it's"},
		map[string]string{
			"DST_SEED_BASE":       "42",
			"E2E_FULL_SEEDS":      "1",
			"LABEXP_ARTIFACT_DIR": "/tmp/hidden",
			"LABEXP_SUMMARY_PATH": "/tmp/hidden/summary.json",
		},
	)
	want := `DST_SEED_BASE=42 E2E_FULL_SEEDS=1 go test -run '^TestFoo$' 'arg with space' 'it'\''s'`
	if got != want {
		t.Fatalf("FormatReplayCmd() =\n  %q\nwant:\n  %q", got, want)
	}
	if strings.Contains(got, "LABEXP_") {
		t.Fatalf("ReplayCmd should omit internal LABEXP_* vars: %q", got)
	}
}

func TestDefaultOutputParser(t *testing.T) {
	t.Run("go_test_json_counts_subtests", func(t *testing.T) {
		stream := []byte(`{"Action":"pass","Test":"TestSweep/seed=4"}
{"Action":"pass","Test":"TestSweep/seed=5"}
{"Action":"pass","Test":"TestSweep"}`)
		res, err := runner.DefaultOutputParser(domain.ParserGoTestJSON, stream, nil, 0, "")
		if err != nil || res.SeedsPassed != 2 {
			t.Fatalf("parsed %+v, error %v", res, err)
		}
	})

	t.Run("exit_code_pass", func(t *testing.T) {
		res, err := runner.DefaultOutputParser(domain.ParserExitCode, []byte("ok\n"), nil, 0, "")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.SeedsPassed != 1 || res.SeedsFailed != 0 {
			t.Fatalf("unexpected counts: %+v", res)
		}
	})

	t.Run("exit_code_fail_with_replay", func(t *testing.T) {
		res, err := runner.DefaultOutputParser(
			domain.ParserExitCode,
			[]byte("fail\nREPLAY: objsim -seed 99\n"),
			nil,
			2,
			"",
		)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.SeedsFailed != 1 || res.ReplayCmd != "objsim -seed 99" || res.FailureFingerprint == "" {
			t.Fatalf("unexpected parse result: %+v", res)
		}
	})

	t.Run("custom_json_summary", func(t *testing.T) {
		dir := t.TempDir()
		summaryPath := filepath.Join(dir, "summary.json")
		raw := `{"passed":8,"failed":2,"skipped":1,"failure_fingerprint":"invariant_e7","replay_cmd":"run --seed 5","metrics":{"ops_sec":123.5}}`
		if err := os.WriteFile(summaryPath, []byte(raw), 0o644); err != nil {
			t.Fatal(err)
		}
		res, err := runner.DefaultOutputParser(domain.ParserCustomJSON, nil, nil, 1, summaryPath)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.SeedsPassed != 8 || res.SeedsFailed != 2 || res.SeedsSkipped != 1 {
			t.Fatalf("unexpected seed counts: %+v", res)
		}
		if res.FailureFingerprint != "invariant_e7" || res.ReplayCmd != "run --seed 5" {
			t.Fatalf("unexpected failure metadata: %+v", res)
		}
		if res.Metrics["ops_sec"] != 123.5 {
			t.Fatalf("unexpected metrics: %+v", res.Metrics)
		}
	})

	t.Run("custom_json_corrupt", func(t *testing.T) {
		dir := t.TempDir()
		summaryPath := filepath.Join(dir, "summary.json")
		if err := os.WriteFile(summaryPath, []byte("{bad json"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := runner.DefaultOutputParser(domain.ParserCustomJSON, nil, nil, 0, summaryPath); err == nil {
			t.Fatal("expected error for corrupt custom summary JSON")
		}
	})
}

func TestWriteAtomicJSONNoPartialReadsAndNoTempLeaks(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "nested", "result.json")

	type payload struct {
		Seq  int    `json:"seq"`
		Body string `json:"body"`
	}

	if err := runner.WriteAtomicJSON(target, payload{Seq: 0, Body: strings.Repeat("x", 1024)}); err != nil {
		t.Fatalf("initial WriteAtomicJSON failed: %v", err)
	}

	stop := make(chan struct{})
	var wg sync.WaitGroup
	errCh := make(chan error, 4)

	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					raw, err := os.ReadFile(target)
					if err != nil {
						errCh <- err
						return
					}
					var p payload
					if err := json.Unmarshal(raw, &p); err != nil {
						errCh <- err
						return
					}
				}
			}
		}()
	}

	for seq := 1; seq <= 40; seq++ {
		if err := runner.WriteAtomicJSON(target, payload{
			Seq:  seq,
			Body: strings.Repeat("a", 512+seq*17),
		}); err != nil {
			close(stop)
			wg.Wait()
			t.Fatalf("WriteAtomicJSON(%d) failed: %v", seq, err)
		}
	}

	close(stop)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent reader observed invalid JSON or read error: %v", err)
	}

	entries, err := os.ReadDir(filepath.Dir(target))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "result.json" {
		t.Fatalf("unexpected leftover files in dir: %v", entries)
	}
}

type failingWriter struct {
	failAfter int
	written   int
}

func (f *failingWriter) Write(p []byte) (int, error) {
	if f.written >= f.failAfter {
		return 0, errors.New("disk full")
	}
	rem := f.failAfter - f.written
	if len(p) <= rem {
		f.written += len(p)
		return len(p), nil
	}
	f.written += rem
	return rem, errors.New("disk full")
}

func TestBoundedBufferBehaviorAndErrorIsolation(t *testing.T) {
	fw := &failingWriter{failAfter: 5}
	var mirror bytes.Buffer
	buf := runner.NewBoundedBuffer(8, fw, 100, &mirror)

	n, err := buf.Write([]byte("0123456789"))
	if err != nil || n != 10 {
		t.Fatalf("Write should consume all bytes cleanly, got (%d, %v)", n, err)
	}
	if got := buf.String(); got != "01234567" {
		t.Fatalf("mem buffer = %q, want %q", got, "01234567")
	}
	if !buf.Truncated() {
		t.Fatal("expected mem Truncated() == true")
	}
	if buf.Err() == nil {
		t.Fatal("expected backing file error to be recorded")
	}
	if buf.FileBytesWritten() != 5 {
		t.Fatalf("FileBytesWritten = %d, want 5", buf.FileBytesWritten())
	}
	if mirror.String() != "0123456789" {
		t.Fatalf("mirror = %q, want full stream", mirror.String())
	}

	// Verify Bytes() returns a defensive copy.
	cp := buf.Bytes()
	cp[0] = 'Z'
	if buf.String()[0] != '0' {
		t.Fatal("Bytes() did not return an isolated copy")
	}

	// ResetMemory clears in-memory capture while preserving cumulative counts.
	buf.ResetMemory()
	if buf.Len() != 0 || buf.Truncated() {
		t.Fatalf("ResetMemory did not reset mem state: len=%d trunc=%v", buf.Len(), buf.Truncated())
	}
	if buf.TotalBytes() != 10 || buf.FileBytesWritten() != 5 {
		t.Fatalf("ResetMemory unexpectedly altered totals: total=%d file=%d", buf.TotalBytes(), buf.FileBytesWritten())
	}
}

func TestPropertyBoundedBufferNeverExceedsCap(t *testing.T) {
	rng := rand.New(rand.NewPCG(20261203, 4040404))

	const trials = 200
	for trial := range trials {
		memCap := int64(rng.IntN(513))   // 0..512
		fileCap := int64(rng.IntN(1025)) // 0..1024

		var fileDst bytes.Buffer
		var mirrorDst bytes.Buffer
		buf := runner.NewBoundedBuffer(memCap, &fileDst, fileCap, &mirrorDst)

		var expectedAll []byte
		chunks := rng.IntN(40) + 1
		for range chunks {
			sz := rng.IntN(128)
			chunk := make([]byte, sz)
			for i := range chunk {
				chunk[i] = byte('a' + rng.IntN(26))
			}
			n, err := buf.Write(chunk)
			if err != nil || n != len(chunk) {
				t.Fatalf("trial %d: Write returned (%d, %v), want (%d, nil)", trial, n, err, len(chunk))
			}
			expectedAll = append(expectedAll, chunk...)

			if int64(buf.Len()) > memCap {
				t.Fatalf("trial %d: mem len %d exceeded cap %d", trial, buf.Len(), memCap)
			}
			if int64(fileDst.Len()) > fileCap {
				t.Fatalf("trial %d: file len %d exceeded cap %d", trial, fileDst.Len(), fileCap)
			}
			if buf.FileBytesWritten() != int64(fileDst.Len()) {
				t.Fatalf("trial %d: FileBytesWritten %d != actual file len %d", trial, buf.FileBytesWritten(), fileDst.Len())
			}
		}

		total := int64(len(expectedAll))
		if buf.TotalBytes() != total {
			t.Fatalf("trial %d: TotalBytes %d != %d", trial, buf.TotalBytes(), total)
		}

		wantMemLen := min(total, memCap)
		if !slices.Equal(buf.Bytes(), expectedAll[:wantMemLen]) {
			t.Fatalf("trial %d: in-memory bytes mismatch prefix", trial)
		}
		if buf.Truncated() != (total > memCap) {
			t.Fatalf("trial %d: Truncated()=%v, want %v (total=%d, memCap=%d)", trial, buf.Truncated(), total > memCap, total, memCap)
		}

		wantFileLen := min(total, fileCap)
		if !slices.Equal(fileDst.Bytes(), expectedAll[:wantFileLen]) {
			t.Fatalf("trial %d: file bytes mismatch prefix", trial)
		}
		if buf.FileTruncated() != (total > fileCap) {
			t.Fatalf("trial %d: FileTruncated()=%v, want %v (total=%d, fileCap=%d)", trial, buf.FileTruncated(), total > fileCap, total, fileCap)
		}
		if !slices.Equal(mirrorDst.Bytes(), expectedAll) {
			t.Fatalf("trial %d: mirror bytes mismatch", trial)
		}
	}
}
