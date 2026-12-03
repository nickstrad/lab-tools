package hostguard

import (
	"context"
	"errors"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDefaultLimitsAndValidation(t *testing.T) {
	def := DefaultLimits()
	if def.MinFreeMemMB != 2560 || def.MinFreeDiskGB != 20 || def.MaxLoad1m != 8.0 {
		t.Fatalf("unexpected DefaultLimits: %+v", def)
	}
	if err := def.Validate(); err != nil {
		t.Fatalf("DefaultLimits invalid: %v", err)
	}

	// Zero limits are valid boundary values.
	if err := (Limits{MinFreeMemMB: 0, MinFreeDiskGB: 0, MaxLoad1m: 0}).Validate(); err != nil {
		t.Fatalf("zero limits should be valid: %v", err)
	}

	invalidLimits := []Limits{
		{MinFreeMemMB: -1, MinFreeDiskGB: 20, MaxLoad1m: 8.0},
		{MinFreeMemMB: 2560, MinFreeDiskGB: -1, MaxLoad1m: 8.0},
		{MinFreeMemMB: 2560, MinFreeDiskGB: 20, MaxLoad1m: -0.1},
		{MinFreeMemMB: 2560, MinFreeDiskGB: 20, MaxLoad1m: math.NaN()},
		{MinFreeMemMB: 2560, MinFreeDiskGB: 20, MaxLoad1m: math.Inf(1)},
	}
	for i, l := range invalidLimits {
		if err := l.Validate(); !errors.Is(err, ErrInvalidLimits) {
			t.Fatalf("invalidLimits[%d] (%+v): expected ErrInvalidLimits, got %v", i, l, err)
		}
	}
}

func TestEvaluateBoundaries(t *testing.T) {
	limits := DefaultLimits()
	now := time.Date(2026, 12, 3, 15, 0, 0, 0, time.UTC)

	cases := []struct {
		name        string
		reading     Reading
		wantAllowed bool
		wantReasons int
	}{
		{
			name:        "comfortable_headroom",
			reading:     Reading{Load1m: 1.5, MemAvailMB: 8192, DiskFreeGB: 70, SampledAt: now},
			wantAllowed: true,
			wantReasons: 0,
		},
		{
			name:        "exact_all_boundaries_allowed",
			reading:     Reading{Load1m: 8.0, MemAvailMB: 2560, DiskFreeGB: 20, SampledAt: now},
			wantAllowed: true,
			wantReasons: 0,
		},
		{
			name:        "load_just_over_max",
			reading:     Reading{Load1m: 8.01, MemAvailMB: 2560, DiskFreeGB: 20, SampledAt: now},
			wantAllowed: false,
			wantReasons: 1,
		},
		{
			name:        "mem_one_mb_below_min",
			reading:     Reading{Load1m: 8.0, MemAvailMB: 2559, DiskFreeGB: 20, SampledAt: now},
			wantAllowed: false,
			wantReasons: 1,
		},
		{
			name:        "disk_one_gb_below_min",
			reading:     Reading{Load1m: 8.0, MemAvailMB: 2560, DiskFreeGB: 19, SampledAt: now},
			wantAllowed: false,
			wantReasons: 1,
		},
		{
			name:        "all_three_violated",
			reading:     Reading{Load1m: 12.5, MemAvailMB: 512, DiskFreeGB: 5, SampledAt: now},
			wantAllowed: false,
			wantReasons: 3,
		},
		{
			name:        "nan_load_fails_closed",
			reading:     Reading{Load1m: math.NaN(), MemAvailMB: 8192, DiskFreeGB: 70, SampledAt: now},
			wantAllowed: false,
			wantReasons: 1,
		},
		{
			name:        "negative_readings_fail_closed",
			reading:     Reading{Load1m: -1, MemAvailMB: -5, DiskFreeGB: -2, SampledAt: now},
			wantAllowed: false,
			wantReasons: 3,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dec := Evaluate(tc.reading, limits)
			if dec.Allowed != tc.wantAllowed {
				t.Fatalf("Allowed = %v, want %v (reasons=%v)", dec.Allowed, tc.wantAllowed, dec.Reasons)
			}
			if len(dec.Reasons) != tc.wantReasons {
				t.Fatalf("len(Reasons) = %d (%v), want %d", len(dec.Reasons), dec.Reasons, tc.wantReasons)
			}
			// Verify Clone copies Reasons independently.
			if len(dec.Reasons) > 0 {
				cloned := dec.Clone()
				cloned.Reasons[0] = "mutated"
				if dec.Reasons[0] == "mutated" {
					t.Fatal("Decision.Clone shared underlying Reasons slice")
				}
			}
		})
	}
}

func TestParseLoadAvg(t *testing.T) {
	valid := []struct {
		raw  string
		want float64
	}{
		{"0.00 0.00 0.00 1/200 1234\n", 0.0},
		{"1.23 0.98 0.75 2/412 12345\n", 1.23},
		{"  14.75  10.00 9.00 8/512 99999 ", 14.75},
	}
	for _, tc := range valid {
		got, err := ParseLoadAvg([]byte(tc.raw))
		if err != nil {
			t.Fatalf("ParseLoadAvg(%q) error: %v", tc.raw, err)
		}
		if math.Abs(got-tc.want) > 1e-9 {
			t.Fatalf("ParseLoadAvg(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}

	invalid := []string{
		"",
		"   \n",
		"notanumber 0.1 0.2",
		"-0.50 0.1 0.2",
		"NaN 0.1 0.2",
		"+Inf 0.1 0.2",
		strings.Repeat("1", int(maxProcFileBytes)+1),
	}
	for _, raw := range invalid {
		if _, err := ParseLoadAvg([]byte(raw)); !errors.Is(err, ErrInvalidReading) {
			t.Fatalf("ParseLoadAvg(%q): expected ErrInvalidReading, got %v", raw[:min(len(raw), 24)], err)
		}
	}
}

func TestParseMemAvailableMB(t *testing.T) {
	realistic := `MemTotal:       12288000 kB
MemFree:         1024000 kB
MemAvailable:    2621440 kB
Buffers:          200000 kB
Cached:          4096000 kB
`
	mb, err := ParseMemAvailableMB([]byte(realistic))
	if err != nil {
		t.Fatalf("ParseMemAvailableMB realistic: %v", err)
	}
	if mb != 2560 {
		t.Fatalf("expected 2560 MiB, got %d", mb)
	}

	// Conservative floor division boundary: 2560*1024 - 1 KiB == 2559 MiB.
	floorBoundary := "MemAvailable:    2621439 kB\n"
	mb, err = ParseMemAvailableMB([]byte(floorBoundary))
	if err != nil {
		t.Fatalf("ParseMemAvailableMB floor boundary: %v", err)
	}
	if mb != 2559 {
		t.Fatalf("expected conservative floor 2559 MiB, got %d", mb)
	}

	invalid := []string{
		"",
		"MemTotal: 1000 kB\nMemFree: 500 kB\n",
		"MemAvailable:\n",
		"MemAvailable: abc kB\n",
		"MemAvailable: -100 kB\n",
		"MemAvailable: 1024 MB\n",
		strings.Repeat("A", int(maxProcFileBytes)+1),
	}
	for i, raw := range invalid {
		if _, err := ParseMemAvailableMB([]byte(raw)); !errors.Is(err, ErrInvalidReading) {
			t.Fatalf("invalid meminfo[%d]: expected ErrInvalidReading, got %v", i, err)
		}
	}
}

func TestProcFSReaderFakeFS(t *testing.T) {
	dir := t.TempDir()
	loadPath := filepath.Join(dir, "loadavg")
	memPath := filepath.Join(dir, "meminfo")

	writeFiles := func(load, mem string) {
		t.Helper()
		if err := os.WriteFile(loadPath, []byte(load), 0o600); err != nil {
			t.Fatalf("write loadavg: %v", err)
		}
		if err := os.WriteFile(memPath, []byte(mem), 0o600); err != nil {
			t.Fatalf("write meminfo: %v", err)
		}
	}

	fixedNow := time.Date(2026, 12, 3, 17, 0, 0, 0, time.UTC)
	var diskAvail uint64 = 30 * 1024 * 1024 * 1024 // 30 GiB
	var statErr error

	reader := &ProcFSReader{
		LoadAvgPath: loadPath,
		MemInfoPath: memPath,
		DiskPath:    dir,
		StatFS: func(path string) (uint64, error) {
			if statErr != nil {
				return 0, statErr
			}
			return diskAvail, nil
		},
		Now: func() time.Time { return fixedNow },
	}

	g, err := New(DefaultLimits(), reader)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// Healthy host -> Allowed=true.
	writeFiles("2.45 1.80 1.20 1/300 4242\n", "MemTotal: 12000000 kB\nMemAvailable: 6144000 kB\n")
	dec, err := g.Check(context.Background())
	if err != nil {
		t.Fatalf("Check healthy: %v", err)
	}
	if !dec.Allowed || len(dec.Reasons) != 0 {
		t.Fatalf("expected Allowed=true, got %+v", dec)
	}
	if dec.Reading.Load1m != 2.45 || dec.Reading.MemAvailMB != 6000 || dec.Reading.DiskFreeGB != 30 || !dec.Reading.SampledAt.Equal(fixedNow) {
		t.Fatalf("unexpected reading: %+v", dec.Reading)
	}

	// Pressured host -> Allowed=false with multiple reasons.
	writeFiles("9.50 8.10 7.00 5/400 4243\n", "MemAvailable: 1048576 kB\n")
	diskAvail = 10 * 1024 * 1024 * 1024 // 10 GiB
	dec, err = g.Check(context.Background())
	if err != nil {
		t.Fatalf("Check pressured: %v", err)
	}
	if dec.Allowed || len(dec.Reasons) != 3 {
		t.Fatalf("expected Allowed=false with 3 reasons, got %+v", dec)
	}

	// StatFS failure propagates explicitly.
	statErr = errors.New("statfs failed")
	if _, err := g.Check(context.Background()); !errors.Is(err, statErr) {
		t.Fatalf("expected statErr, got %v", err)
	}
	statErr = nil

	// Canceled context fails fast.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := g.Check(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

type fakeReader struct {
	reading Reading
	err     error
}

func (f fakeReader) Read(ctx context.Context) (Reading, error) {
	if err := ctx.Err(); err != nil {
		return Reading{}, err
	}
	return f.reading, f.err
}

func TestGuardValidationAndFailClosed(t *testing.T) {
	if _, err := New(DefaultLimits(), nil); !errors.Is(err, ErrInvalidLimits) {
		t.Fatalf("expected ErrInvalidLimits for nil reader, got %v", err)
	}
	if _, err := New(Limits{MinFreeMemMB: -1}, fakeReader{}); !errors.Is(err, ErrInvalidLimits) {
		t.Fatalf("expected ErrInvalidLimits for invalid limits, got %v", err)
	}

	// Invalid reading returned by a buggy reader fails closed with ErrInvalidReading.
	g, err := New(DefaultLimits(), fakeReader{reading: Reading{Load1m: math.NaN(), MemAvailMB: 5000, DiskFreeGB: 50}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	dec, err := g.Check(context.Background())
	if !errors.Is(err, ErrInvalidReading) {
		t.Fatalf("expected ErrInvalidReading, got %v", err)
	}
	if dec.Allowed {
		t.Fatal("invalid reading must fail closed (Allowed=false)")
	}
}

func TestPropertyHostGuardMonotonicity(t *testing.T) {
	rng := rand.New(rand.NewPCG(77, 2026))

	const trials = 500
	const stepsPerTrial = 25

	for trial := range trials {
		limits := Limits{
			MinFreeMemMB:  rng.Int64N(8192),
			MinFreeDiskGB: rng.Int64N(200),
			MaxLoad1m:     float64(rng.IntN(320)) / 10.0,
		}

		// Start from a healthy or arbitrary valid reading and monotonically
		// worsen pressure: load increases, free mem decreases, free disk decreases.
		cur := Reading{
			Load1m:     float64(rng.IntN(50)) / 10.0,
			MemAvailMB: limits.MinFreeMemMB + rng.Int64N(8192),
			DiskFreeGB: limits.MinFreeDiskGB + rng.Int64N(200),
		}

		prevAllowed := true
		seenDenied := false

		for step := range stepsPerTrial {
			dec := Evaluate(cur, limits)
			if dec.Allowed != (len(dec.Reasons) == 0) {
				t.Fatalf("trial %d step %d: Allowed=%v inconsistent with Reasons=%v", trial, step, dec.Allowed, dec.Reasons)
			}
			if seenDenied && dec.Allowed {
				t.Fatalf("trial %d step %d: monotonicity violated (flipped false -> true) for reading %+v limits %+v",
					trial, step, cur, limits)
			}
			if !dec.Allowed {
				seenDenied = true
			}
			if !prevAllowed && dec.Allowed {
				t.Fatalf("trial %d step %d: Allowed flipped from false to true", trial, step)
			}
			prevAllowed = dec.Allowed

			// Pairwise dominance check against a strictly-or-equally worse reading.
			worse := Reading{
				Load1m:     cur.Load1m + float64(rng.IntN(25))/10.0,
				MemAvailMB: max(0, cur.MemAvailMB-rng.Int64N(512)),
				DiskFreeGB: max(0, cur.DiskFreeGB-rng.Int64N(15)),
			}
			worseDec := Evaluate(worse, limits)
			if !dec.Allowed && worseDec.Allowed {
				t.Fatalf("trial %d step %d: dominance violated: cur=%+v denied, worse=%+v allowed (limits=%+v)",
					trial, step, cur, worse, limits)
			}

			cur = worse
		}
	}
}
