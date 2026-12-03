package domain

import (
	"math"
	"math/rand/v2"
	"testing"
	"time"
)

// TestPropertySeedRangePartition verifies that for random valid SeedRanges and
// chunk sizes, Split produces contiguous, non-overlapping chunks whose union
// equals [Base, Base+Count), with no integer overflow.
func TestPropertySeedRangePartition(t *testing.T) {
	rng := rand.New(rand.NewPCG(20261203, 1))
	for i := range 500 {
		var base, count int64
		switch i % 4 {
		case 0:
			// Near int64 ceiling.
			count = int64(rng.IntN(500) + 1)
			base = math.MaxInt64 - count - int64(rng.IntN(100))
		default:
			base = int64(rng.IntN(1_000_000) + 1)
			count = int64(rng.IntN(5000) + 1)
		}
		sr, err := NewSeedRange(base, count)
		if err != nil {
			t.Fatalf("iter %d: NewSeedRange(%d, %d): %v", i, base, count, err)
		}
		chunkSize := int64(rng.IntN(int(count)+50) + 1)
		chunks, err := sr.Split(chunkSize)
		if err != nil {
			t.Fatalf("iter %d: Split(%d): %v", i, chunkSize, err)
		}
		if len(chunks) == 0 {
			t.Fatalf("iter %d: empty chunks", i)
		}
		expectedLen := (count + chunkSize - 1) / chunkSize
		if int64(len(chunks)) != expectedLen {
			t.Fatalf("iter %d: len(chunks)=%d, want %d", i, len(chunks), expectedLen)
		}
		if chunks[0].Base != sr.Base {
			t.Fatalf("iter %d: first base=%d, want %d", i, chunks[0].Base, sr.Base)
		}
		var covered int64
		for j, c := range chunks {
			if c.Count <= 0 || c.Count > chunkSize {
				t.Fatalf("iter %d chunk %d: invalid count %d (chunkSize=%d)", i, j, c.Count, chunkSize)
			}
			if j < len(chunks)-1 && c.Count != chunkSize {
				t.Fatalf("iter %d chunk %d: non-final chunk count %d != %d", i, j, c.Count, chunkSize)
			}
			if j > 0 && chunks[j-1].End() != c.Base {
				t.Fatalf("iter %d chunk %d: gap/overlap %d != %d", i, j, chunks[j-1].End(), c.Base)
			}
			covered += c.Count
		}
		if covered != sr.Count || chunks[len(chunks)-1].End() != sr.End() {
			t.Fatalf("iter %d: union mismatch covered=%d want=%d", i, covered, sr.Count)
		}
	}
}

// TestPropertyComputeResourceProfileInvariants verifies bounds, percentile
// ordering (min <= P50 <= P90 <= max), chunk clamping [MinChunkSize, MaxChunkSize],
// and strict RSS monotonicity under OOM across randomized sample sets.
func TestPropertyComputeResourceProfileInvariants(t *testing.T) {
	rng := rand.New(rand.NewPCG(20261203, 2))
	for i := range 500 {
		minC := rng.IntN(10) + 1
		maxC := minC + rng.IntN(500)
		defC := minC + rng.IntN(maxC-minC+1)
		spec := ExperimentSpec{
			MinChunkSize:      minC,
			DefaultChunkSize:  defC,
			MaxChunkSize:      maxC,
			TargetDurationSec: rng.IntN(600) + 1,
			Resources: ResourceSpec{
				EstCPUMillis: rng.IntN(4000) + 100,
				EstMemoryMB:  rng.IntN(2048) + 64,
				MaxMemoryMB:  4096,
				TimeoutSec:   3600,
			},
		}
		n := rng.IntN(40) + 1
		samples := make([]ProfileSample, n)
		var minWall int64 = math.MaxInt64
		var maxWall int64
		for j := range n {
			wall := int64(rng.IntN(300_000) + 1)
			if wall < minWall {
				minWall = wall
			}
			if wall > maxWall {
				maxWall = wall
			}
			samples[j] = ProfileSample{
				WallMS:       wall,
				CPUUserMS:    int64(rng.IntN(600_000)),
				CPUSysMS:     int64(rng.IntN(50_000)),
				PeakRSSBytes: int64(rng.IntN(2*1024)) * 1024 * 1024,
				SeedCount:    int64(rng.IntN(100)),
				OOMKilled:    false,
			}
		}
		prev := ResourceProfile{
			ExperimentID:    42,
			P95PeakRSSBytes: int64(rng.IntN(1024)) * 1024 * 1024,
		}

		noOOM := ComputeResourceProfile(samples, spec, prev)
		if noOOM.SampleCount != n {
			t.Fatalf("iter %d: sample count %d != %d", i, noOOM.SampleCount, n)
		}
		if noOOM.P50DurationMS < minWall || noOOM.P50DurationMS > noOOM.P90DurationMS || noOOM.P90DurationMS > maxWall {
			t.Fatalf("iter %d: violated min(%d) <= P50(%d) <= P90(%d) <= max(%d)",
				i, minWall, noOOM.P50DurationMS, noOOM.P90DurationMS, maxWall)
		}
		if noOOM.RecommendedChunkSize < minC || noOOM.RecommendedChunkSize > maxC {
			t.Fatalf("iter %d: chunk %d outside [%d, %d]", i, noOOM.RecommendedChunkSize, minC, maxC)
		}
		if err := noOOM.Validate(); err != nil {
			t.Fatalf("iter %d: profile failed Validate(): %v", i, err)
		}

		// Monotonicity under OOM: flipping one sample to OOMKilled must strictly
		// increase P95PeakRSSBytes and never increase RecommendedChunkSize.
		oomSamples := make([]ProfileSample, n)
		copy(oomSamples, samples)
		oomSamples[rng.IntN(n)].OOMKilled = true
		withOOM := ComputeResourceProfile(oomSamples, spec, prev)

		if withOOM.P95PeakRSSBytes <= noOOM.P95PeakRSSBytes {
			t.Fatalf("iter %d: OOM did not increase RSS (%d <= %d)", i, withOOM.P95PeakRSSBytes, noOOM.P95PeakRSSBytes)
		}
		if withOOM.RecommendedChunkSize > noOOM.RecommendedChunkSize {
			t.Fatalf("iter %d: OOM increased chunk size (%d > %d)", i, withOOM.RecommendedChunkSize, noOOM.RecommendedChunkSize)
		}
		if withOOM.RecommendedChunkSize < minC || withOOM.RecommendedChunkSize > maxC {
			t.Fatalf("iter %d: OOM chunk %d outside [%d, %d]", i, withOOM.RecommendedChunkSize, minC, maxC)
		}
	}
}

// TestPropertyBudgetConservation checks that sequential allocations and
// releases preserve total budget and never go negative.
func TestPropertyBudgetConservation(t *testing.T) {
	rng := rand.New(rand.NewPCG(20261203, 3))
	for i := range 200 {
		total, err := NewBudget(rng.IntN(8000)+500, rng.IntN(8192)+512)
		if err != nil {
			t.Fatal(err)
		}
		avail := total
		var active []Budget
		for range 50 {
			if len(active) > 0 && rng.IntN(3) == 0 {
				idx := rng.IntN(len(active))
				avail, err = avail.Add(active[idx])
				if err != nil {
					t.Fatalf("iter %d: Add: %v", i, err)
				}
				active = append(active[:idx], active[idx+1:]...)
				continue
			}
			req, _ := NewBudget(rng.IntN(2000), rng.IntN(2048))
			if avail.Fits(req) {
				next, err := avail.Sub(req)
				if err != nil {
					t.Fatalf("iter %d: Fits was true but Sub failed: %v", i, err)
				}
				avail = next
				active = append(active, req)
			} else {
				if _, err := avail.Sub(req); err == nil {
					t.Fatalf("iter %d: Fits was false but Sub succeeded", i)
				}
			}
		}
		// Verify conservation: avail + sum(active) == total.
		used := Budget{}
		for _, a := range active {
			used, err = used.Add(a)
			if err != nil {
				t.Fatal(err)
			}
		}
		reconstructed, err := avail.Add(used)
		if err != nil {
			t.Fatal(err)
		}
		if reconstructed != total {
			t.Fatalf("iter %d: budget conservation violated: %+v != %+v", i, reconstructed, total)
		}
		cpuU, memU := total.Utilization(used)
		if cpuU < 0 || cpuU > 1 || memU < 0 || memU > 1 {
			t.Fatalf("iter %d: utilization out of [0,1]: cpu=%v mem=%v", i, cpuU, memU)
		}
	}
}

// TestPropertyUTCTimestampCodec verifies fixed-width lossless round-trip and
// that lexical ordering strictly matches time.Before across arbitrary zones and
// nanosecond precisions.
func TestPropertyUTCTimestampCodec(t *testing.T) {
	rng := rand.New(rand.NewPCG(20261203, 4))
	baseUnix := time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC).Unix()
	maxSpan := int64(200 * 365 * 24 * 3600) // 1970..2170

	genTime := func() time.Time {
		sec := baseUnix + rng.Int64N(maxSpan)
		nsec := rng.Int64N(1_000_000_000)
		offsetSec := (rng.IntN(25) - 12) * 3600
		loc := time.FixedZone("Z", offsetSec)
		return time.Unix(sec, nsec).In(loc)
	}

	for i := range 1000 {
		t1 := genTime()
		t2 := genTime()

		s1 := FormatTime(t1)
		s2 := FormatTime(t2)
		if len(s1) != len(TimeLayout) || len(s2) != len(TimeLayout) {
			t.Fatalf("iter %d: non-fixed-width output: %q %q", i, s1, s2)
		}

		p1, err := ParseTime(s1)
		if err != nil {
			t.Fatalf("iter %d: ParseTime(%q): %v", i, s1, err)
		}
		if !p1.Equal(t1) || p1.Location() != time.UTC {
			t.Fatalf("iter %d: round-trip mismatch: got %v (%v), want %v", i, p1, p1.Location(), t1)
		}

		if (s1 < s2) != t1.Before(t2) {
			t.Fatalf("iter %d: lexical order (%q < %q) != time.Before(%v, %v)", i, s1, s2, t1, t2)
		}
		if (s1 == s2) != t1.Equal(t2) {
			t.Fatalf("iter %d: lexical equality (%q == %q) != time.Equal(%v, %v)", i, s1, s2, t1, t2)
		}
	}
}

// FuzzParseSlug ensures ParseSlug never panics and every accepted slug passes
// round-trip invariants.
func FuzzParseSlug(f *testing.F) {
	for _, seed := range []string{"", "a", "object-store", "0_1.2-3", "-bad", "UPPER", string([]byte{0xff, 0x00})} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		sl, err := ParseSlug(raw)
		if err != nil {
			return
		}
		sl.AssertValid()
		if sl.String() != raw {
			t.Fatalf("slug changed input: %q != %q", sl.String(), raw)
		}
		if len(raw) == 0 || len(raw) > MaxSlugLen {
			t.Fatalf("accepted out-of-bounds slug len=%d", len(raw))
		}
	})
}
