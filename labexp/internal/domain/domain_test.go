package domain

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
	"time"
)

func TestParseSlug(t *testing.T) {
	valid := []string{
		"a",
		"0",
		"object-store",
		"mini_gateway.v1",
		"dst-e1-put-get",
		strings.Repeat("a", MaxSlugLen),
	}
	for _, s := range valid {
		got, err := ParseSlug(s)
		if err != nil {
			t.Fatalf("ParseSlug(%q) unexpected error: %v", s, err)
		}
		if got.String() != s || got.IsZero() {
			t.Fatalf("ParseSlug(%q) = %q, zero=%v", s, got.String(), got.IsZero())
		}
		// JSON round-trip.
		b, err := json.Marshal(got)
		if err != nil {
			t.Fatalf("Marshal(%q): %v", s, err)
		}
		var decoded Slug
		if err := json.Unmarshal(b, &decoded); err != nil {
			t.Fatalf("Unmarshal(%q): %v", s, err)
		}
		if decoded != got {
			t.Fatalf("JSON round-trip mismatch: %q != %q", decoded, got)
		}
	}

	invalidCases := []string{
		"",
		"-leading-dash",
		".leading-dot",
		"_leading-under",
		"UpperCase",
		"has space",
		"has/slash",
		"has:colon",
		strings.Repeat("a", MaxSlugLen+1),
	}
	for _, s := range invalidCases {
		if _, err := ParseSlug(s); !errors.Is(err, ErrInvalid) {
			t.Errorf("ParseSlug(%q) expected ErrInvalid, got %v", s, err)
		}
	}
}

func TestEnumsAndTransitions(t *testing.T) {
	for _, k := range AllExperimentKinds() {
		got, err := ParseExperimentKind(string(k))
		if err != nil || got != k || !k.Valid() {
			t.Fatalf("ExperimentKind %q failed validation: %v", k, err)
		}
	}
	if _, err := ParseExperimentKind("unknown"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for unknown kind, got %v", err)
	}

	for _, b := range AllBackends() {
		got, err := ParseBackend(string(b))
		if err != nil || got != b || !b.Valid() {
			t.Fatalf("Backend %q failed validation: %v", b, err)
		}
	}
	if _, err := ParseBackend("docker"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for unknown backend, got %v", err)
	}

	for _, m := range AllSeedModes() {
		got, err := ParseSeedMode(string(m))
		if err != nil || got != m || !m.Valid() {
			t.Fatalf("SeedMode %q failed validation: %v", m, err)
		}
	}
	if _, err := ParseSeedMode("random"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for unknown seed mode, got %v", err)
	}

	for _, g := range AllCampaignGoalTypes() {
		got, err := ParseCampaignGoalType(string(g))
		if err != nil || got != g || !g.Valid() {
			t.Fatalf("CampaignGoalType %q failed validation: %v", g, err)
		}
	}
	for _, p := range AllParserKinds() {
		got, err := ParseParserKind(string(p))
		if err != nil || got != p || !p.Valid() {
			t.Fatalf("ParserKind %q failed validation: %v", p, err)
		}
	}

	// Campaign transitions.
	if err := ValidateCampaignTransition(CampaignActive, CampaignPaused); err != nil {
		t.Fatalf("active -> paused should succeed: %v", err)
	}
	if err := ValidateCampaignTransition(CampaignPaused, CampaignActive); err != nil {
		t.Fatalf("paused -> active should succeed: %v", err)
	}
	if err := ValidateCampaignTransition(CampaignCompleted, CampaignActive); !errors.Is(err, ErrTransition) {
		t.Fatalf("completed -> active should fail with ErrTransition, got %v", err)
	}

	// Queue transitions.
	if err := ValidateQueueTransition(QueueQueued, QueueLeased); err != nil {
		t.Fatalf("queued -> leased should succeed: %v", err)
	}
	if err := ValidateQueueTransition(QueueDone, QueueQueued); !errors.Is(err, ErrTransition) {
		t.Fatalf("done -> queued should fail with ErrTransition, got %v", err)
	}
}

func TestTimeFormattingAndParsing(t *testing.T) {
	loc := time.FixedZone("EST", -5*3600)
	t1 := time.Date(2026, 12, 3, 4, 30, 0, 123456, loc)
	s1 := FormatTime(t1)
	if len(s1) != len(TimeLayout) {
		t.Fatalf("expected fixed width %d, got %q (%d)", len(TimeLayout), s1, len(s1))
	}
	if !strings.HasSuffix(s1, "Z") {
		t.Fatalf("expected UTC suffix Z, got %q", s1)
	}
	parsed, err := ParseTime(s1)
	if err != nil {
		t.Fatalf("ParseTime(%q): %v", s1, err)
	}
	if !parsed.Equal(t1) {
		t.Fatalf("round-trip time mismatch: %v != %v", parsed, t1)
	}

	// Lexicographical ordering matches chronological ordering.
	t2 := t1.Add(time.Nanosecond)
	if !(FormatTime(t1) < FormatTime(t2)) {
		t.Fatalf("expected %q < %q", FormatTime(t1), FormatTime(t2))
	}

	// Reject non-fixed-width timestamps.
	if _, err := ParseTime("2026-12-03T04:30:00Z"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for variable-width timestamp, got %v", err)
	}
}

func TestSeedRangeOverflowAndSplit(t *testing.T) {
	sr, err := NewSeedRange(1, 100)
	if err != nil {
		t.Fatalf("NewSeedRange(1, 100): %v", err)
	}
	if sr.End() != 101 || sr.Last() != 100 {
		t.Fatalf("got End=%d Last=%d, want 101, 100", sr.End(), sr.Last())
	}

	// Invalid inputs.
	for _, tc := range []struct {
		base, count int64
		wantErr     error
	}{
		{0, 10, ErrInvalid},
		{-5, 10, ErrInvalid},
		{1, 0, ErrInvalid},
		{1, -1, ErrInvalid},
		{math.MaxInt64, 1, ErrOverflow},
		{math.MaxInt64 - 5, 6, ErrOverflow},
		{math.MaxInt64 / 2, math.MaxInt64/2 + 2, ErrOverflow},
	} {
		if _, err := NewSeedRange(tc.base, tc.count); !errors.Is(err, tc.wantErr) {
			t.Errorf("NewSeedRange(%d, %d) got %v, want %v", tc.base, tc.count, err, tc.wantErr)
		}
	}

	// Boundary just below overflow succeeds.
	edge, err := NewSeedRange(math.MaxInt64-10, 10)
	if err != nil {
		t.Fatalf("expected boundary seed range to succeed: %v", err)
	}
	if edge.End() != math.MaxInt64 || edge.Last() != math.MaxInt64-1 {
		t.Fatalf("unexpected edge bounds: end=%d last=%d", edge.End(), edge.Last())
	}

	// Split test.
	chunks, err := sr.Split(30)
	if err != nil {
		t.Fatalf("Split: %v", err)
	}
	if len(chunks) != 4 || chunks[3].Count != 10 || chunks[3].End() != 101 {
		t.Fatalf("unexpected chunks: %+v", chunks)
	}
}

func TestExperimentSpecValidation(t *testing.T) {
	validLocal := ExperimentSpec{
		DefaultChunkSize:  10,
		MinChunkSize:      1,
		MaxChunkSize:      200,
		TargetDurationSec: 240,
		Command: CommandSpec{
			Argv:        []string{"go", "test", "./...", "-json"},
			Env:         map[string]string{"GOMAXPROCS": "1"},
			Parser:      ParserGoTestJSON,
			ExportPaths: []string{"internal/erasure/testdata/fuzz"},
		},
		Resources: ResourceSpec{
			EstCPUMillis: 1000,
			EstMemoryMB:  512,
			MaxMemoryMB:  1536,
			TimeoutSec:   900,
		},
		Continuous: ContinuousSpec{
			Enabled:     true,
			Priority:    50,
			TargetSeeds: 50000,
		},
	}
	if err := validLocal.Validate(KindDST, BackendLocal, SeedModeRange); err != nil {
		t.Fatalf("valid local spec failed: %v", err)
	}

	// Clone isolation: mutating clone must not affect original.
	cloned := validLocal.Clone()
	cloned.Command.Argv[0] = "mutated"
	cloned.Command.Env["GOMAXPROCS"] = "99"
	cloned.Command.ExportPaths[0] = "other"
	if validLocal.Command.Argv[0] != "go" || validLocal.Command.Env["GOMAXPROCS"] != "1" {
		t.Fatal("ExperimentSpec.Clone did not deep copy slices/maps")
	}

	// Path traversal rejected.
	badPath := validLocal.Clone()
	badPath.Command.ExportPaths = []string{"../escape"}
	if err := badPath.Validate(KindDST, BackendLocal, SeedModeRange); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for parent traversal export path, got %v", err)
	}

	// K8s requires image.
	if err := validLocal.Validate(KindDST, BackendK8s, SeedModeRange); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for k8s backend without image, got %v", err)
	}
	k8sSpec := validLocal.Clone()
	k8sSpec.Command.Image = "ghcr.io/nickstrad/runner@sha256:abc"
	if err := k8sSpec.Validate(KindDST, BackendK8s, SeedModeRange); err != nil {
		t.Fatalf("valid k8s spec failed: %v", err)
	}

	// Release-It! k8s-scenario spec.
	scenSpec := ExperimentSpec{
		Resources: ResourceSpec{
			EstCPUMillis: 2000,
			EstMemoryMB:  3072,
			MaxMemoryMB:  3072,
			TimeoutSec:   28800,
			Exclusive:    true,
		},
		Scenario: &ScenarioSpec{
			Namespace: "exp-object-store-soak",
			Setup: ScenarioSetup{
				KustomizeRef:        "/home/nick/Software/lab-tools/apps/object-store/soak",
				WaitReadyTimeoutSec: 180,
			},
			Drivers: []ScenarioDriver{
				{Name: "loadgen", Image: "ghcr.io/nickstrad/load:v1", Argv: []string{"objload"}},
				{Name: "canary", Image: "ghcr.io/nickstrad/canary:v1", Argv: []string{"objcanary"}},
			},
			Faults: []ScenarioFault{
				{At: "30m", Action: FaultK8sPodDelete, Selector: "app=objnode"},
				{At: "2h", Action: FaultK8sNetpolIsolate, Selector: "app=objnode", Duration: "5m"},
			},
			Assertions: []ScenarioAssertion{
				{Name: "canary-ok", Type: AssertionDriverExitZero, Driver: "canary"},
				{Name: "mem-flat", Type: AssertionPromQL, Query: "up == 1"},
			},
			Teardown: TeardownOnSuccess,
		},
	}
	if err := scenSpec.Validate(KindReleaseIt, BackendK8sScenario, SeedModeDuration); err != nil {
		t.Fatalf("valid scenario spec failed: %v", err)
	}

	// Invalid assertion referencing missing driver.
	badScen := scenSpec.Clone()
	badScen.Scenario.Assertions[0].Driver = "nonexistent"
	if err := badScen.Validate(KindReleaseIt, BackendK8sScenario, SeedModeDuration); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for unknown assertion driver, got %v", err)
	}
}

func TestBudgetMathAndAssertions(t *testing.T) {
	total, err := NewBudget(2000, 2048)
	if err != nil {
		t.Fatalf("NewBudget: %v", err)
	}
	req, err := NewBudget(1000, 512)
	if err != nil {
		t.Fatalf("NewBudget: %v", err)
	}
	if !total.Fits(req) {
		t.Fatal("expected req to fit in total")
	}
	rem, err := total.Sub(req)
	if err != nil {
		t.Fatalf("Sub: %v", err)
	}
	if rem.CPUMillis != 1000 || rem.MemoryMB != 1536 {
		t.Fatalf("unexpected remainder: %+v", rem)
	}
	if _, err := rem.Sub(Budget{CPUMillis: 1500, MemoryMB: 100}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid on over-budget Sub, got %v", err)
	}
	if _, err := NewBudget(-1, 100); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for negative CPU, got %v", err)
	}
	cpuRatio, memRatio := total.Utilization(req)
	if cpuRatio != 0.5 || memRatio != 0.25 {
		t.Fatalf("unexpected utilization: cpu=%v mem=%v", cpuRatio, memRatio)
	}
}

func TestComputeResourceProfileAccuracy(t *testing.T) {
	spec := ExperimentSpec{
		DefaultChunkSize:  10,
		MinChunkSize:      2,
		MaxChunkSize:      100,
		TargetDurationSec: 100, // 100_000 ms
		Resources: ResourceSpec{
			EstCPUMillis: 1000,
			EstMemoryMB:  256,
			MaxMemoryMB:  1024,
			TimeoutSec:   600,
		},
	}

	// Cold start.
	cold := ComputeResourceProfile(nil, spec, ResourceProfile{ExperimentID: 7})
	if cold.ExperimentID != 7 || cold.SampleCount != 0 || cold.RecommendedChunkSize != 10 {
		t.Fatalf("unexpected cold profile: %+v", cold)
	}
	if cold.P95PeakRSSBytes != 256*1024*1024 || cold.P95CPUMillis != 1000 {
		t.Fatalf("unexpected cold resource defaults: %+v", cold)
	}

	// 10 deterministic samples: wall = 10s..100s for 10 seeds -> ms/seed = 1000..10000.
	// P50 (rank 5) = 50_000 ms, P90 (rank 9) = 90_000 ms, ms_per_seed_p90 = 9000.
	// Target 100_000 ms / 9000 ms/seed = 11.11 -> rounds to 11.
	samples := make([]ProfileSample, 10)
	for i := range samples {
		wall := int64((i + 1) * 10_000)
		samples[i] = ProfileSample{
			WallMS:       wall,
			CPUUserMS:    wall, // 1000m CPU
			CPUSysMS:     0,
			PeakRSSBytes: int64((i + 1) * 100 * 1024 * 1024),
			SeedCount:    10,
		}
	}
	prof := ComputeResourceProfile(samples, spec, cold)
	if prof.P50DurationMS != 50_000 || prof.P90DurationMS != 90_000 {
		t.Fatalf("unexpected duration percentiles: p50=%d p90=%d", prof.P50DurationMS, prof.P90DurationMS)
	}
	if prof.MSPerSeedP90 != 9000 {
		t.Fatalf("unexpected ms_per_seed_p90: %v", prof.MSPerSeedP90)
	}
	if prof.RecommendedChunkSize != 11 {
		t.Fatalf("expected recommended chunk 11, got %d", prof.RecommendedChunkSize)
	}
	if prof.P95CPUMillis != 1000 {
		t.Fatalf("expected P95CPUMillis=1000, got %d", prof.P95CPUMillis)
	}
	// Raw P95 RSS (rank 10 of 10) = 1000 MiB, * 1.25 = 1250 MiB.
	wantRSS := int64(1250 * 1024 * 1024)
	if prof.P95PeakRSSBytes != wantRSS {
		t.Fatalf("expected P95PeakRSSBytes=%d, got %d", wantRSS, prof.P95PeakRSSBytes)
	}

	// Mark one sample OOMKilled: RSS must strictly increase and chunk size shrinks.
	oomSamples := append([]ProfileSample(nil), samples...)
	oomSamples[9].OOMKilled = true
	oomProf := ComputeResourceProfile(oomSamples, spec, prof)
	if oomProf.P95PeakRSSBytes <= prof.P95PeakRSSBytes {
		t.Fatalf("expected OOM to bump P95PeakRSSBytes (%d <= %d)", oomProf.P95PeakRSSBytes, prof.P95PeakRSSBytes)
	}
	if oomProf.RecommendedChunkSize >= prof.RecommendedChunkSize {
		t.Fatalf("expected OOM to shrink RecommendedChunkSize (%d >= %d)", oomProf.RecommendedChunkSize, prof.RecommendedChunkSize)
	}
	if oomProf.OOMCount != 1 {
		t.Fatalf("expected OOMCount=1, got %d", oomProf.OOMCount)
	}

	t.Run("RSS saturation", func(t *testing.T) {
		previous := ResourceProfile{ExperimentID: 7, P95PeakRSSBytes: math.MaxInt64 - 10}
		out := ComputeResourceProfile([]ProfileSample{{PeakRSSBytes: 1024, OOMKilled: true}}, spec, previous)
		if out.P95PeakRSSBytes != math.MaxInt64 {
			t.Fatalf("OOM-adjusted RSS = %d, want %d", out.P95PeakRSSBytes, int64(math.MaxInt64))
		}

		spec.Resources.EstMemoryMB = math.MaxInt
		spec.Resources.MaxMemoryMB = math.MaxInt
		out = ComputeResourceProfile(nil, spec, previous)
		want := int64(math.MaxInt64)
		if estimate := int64(spec.Resources.EstMemoryMB); estimate <= math.MaxInt64/bytesPerMiB {
			want = estimate * bytesPerMiB
		}
		if out.P95PeakRSSBytes != want {
			t.Fatalf("cold-start RSS = %d, want %d", out.P95PeakRSSBytes, want)
		}
	})
}

func TestAssertPanicsOnViolatedContract(t *testing.T) {
	defer func() {
		r := recover()
		if r == nil {
			t.Fatal("expected Assert(false) to panic")
		}
		if !strings.Contains(r.(string), "labexp invariant violated") {
			t.Fatalf("unexpected panic message: %v", r)
		}
	}()
	Assert(false, "contract check")
}
