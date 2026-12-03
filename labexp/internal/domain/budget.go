package domain

import (
	"fmt"
	"math"
	"slices"
)

// Resource profiling safety factors.
const (
	RSSSafetyFactor = 1.25
	OOMBumpFactor   = 1.50
	MinOOMRSSBytes  = 128 * 1024 * 1024 // 128 MiB floor when OOM occurs before RSS sampling
	bytesPerMiB     = 1024 * 1024
)

// Budget represents an allocatable host or scheduler resource budget.
type Budget struct {
	CPUMillis int `json:"cpu_millis"`
	MemoryMB  int `json:"memory_mb"`
}

// NewBudget validates and constructs a non-negative Budget.
func NewBudget(cpuMillis, memoryMB int) (Budget, error) {
	b := Budget{CPUMillis: cpuMillis, MemoryMB: memoryMB}
	if err := b.Validate(); err != nil {
		return Budget{}, err
	}
	b.AssertValid()
	return b, nil
}

// Validate checks that CPU and memory are non-negative.
func (b Budget) Validate() error {
	if b.CPUMillis < 0 {
		return invalid("budget cpu_millis must be >= 0, got %d", b.CPUMillis)
	}
	if b.MemoryMB < 0 {
		return invalid("budget memory_mb must be >= 0, got %d", b.MemoryMB)
	}
	return nil
}

// AssertValid asserts non-negativity of a constructed Budget.
func (b Budget) AssertValid() {
	Assert(b.CPUMillis >= 0, "budget CPUMillis must be non-negative")
	Assert(b.MemoryMB >= 0, "budget MemoryMB must be non-negative")
}

// Fits reports whether req can be satisfied within b.
func (b Budget) Fits(req Budget) bool {
	b.AssertValid()
	req.AssertValid()
	return req.CPUMillis <= b.CPUMillis && req.MemoryMB <= b.MemoryMB
}

// Sub subtracts req from b, returning an error if req does not fit.
func (b Budget) Sub(req Budget) (Budget, error) {
	b.AssertValid()
	req.AssertValid()
	if !b.Fits(req) {
		return Budget{}, invalid("requested budget (%dm CPU, %d MiB) exceeds available (%dm CPU, %d MiB)",
			req.CPUMillis, req.MemoryMB, b.CPUMillis, b.MemoryMB)
	}
	rem := Budget{
		CPUMillis: b.CPUMillis - req.CPUMillis,
		MemoryMB:  b.MemoryMB - req.MemoryMB,
	}
	rem.AssertValid()
	return rem, nil
}

// Add returns the sum of two budgets, guarding against integer overflow.
func (b Budget) Add(other Budget) (Budget, error) {
	b.AssertValid()
	other.AssertValid()
	if b.CPUMillis > math.MaxInt-other.CPUMillis {
		return Budget{}, fmt.Errorf("%w: budget cpu_millis overflow", ErrOverflow)
	}
	if b.MemoryMB > math.MaxInt-other.MemoryMB {
		return Budget{}, fmt.Errorf("%w: budget memory_mb overflow", ErrOverflow)
	}
	sum := Budget{
		CPUMillis: b.CPUMillis + other.CPUMillis,
		MemoryMB:  b.MemoryMB + other.MemoryMB,
	}
	sum.AssertValid()
	return sum, nil
}

// Utilization computes the fraction of b consumed by used for CPU and memory.
// If a budget dimension is 0, its utilization is 0.
func (b Budget) Utilization(used Budget) (cpuRatio, memRatio float64) {
	b.AssertValid()
	used.AssertValid()
	if b.CPUMillis > 0 {
		cpuRatio = float64(used.CPUMillis) / float64(b.CPUMillis)
	}
	if b.MemoryMB > 0 {
		memRatio = float64(used.MemoryMB) / float64(b.MemoryMB)
	}
	Assert(cpuRatio >= 0 && memRatio >= 0, "utilization ratios must be non-negative")
	return cpuRatio, memRatio
}

// ProfileSample is one completed run's resource observation used to compute a
// rolling ResourceProfile.
type ProfileSample struct {
	WallMS       int64
	CPUUserMS    int64
	CPUSysMS     int64
	PeakRSSBytes int64
	SeedCount    int64
	OOMKilled    bool
}

// Validate checks ProfileSample non-negativity.
func (s ProfileSample) Validate() error {
	if s.WallMS < 0 || s.CPUUserMS < 0 || s.CPUSysMS < 0 || s.PeakRSSBytes < 0 || s.SeedCount < 0 {
		return invalid("profile sample values must be >= 0")
	}
	return nil
}

// ComputeResourceProfile derives rolling P50/P90 durations, ms_per_seed_p90,
// P95 peak RSS (with 1.25x safety headroom and monotonic OOM bumping), P95 CPU
// millis, and a clamped RecommendedChunkSize in [MinChunkSize, MaxChunkSize].
//
// Preconditions: every sample has non-negative fields.
// Postconditions:
//   - P50DurationMS <= P90DurationMS <= max(sample.WallMS) (when non-empty)
//   - MinChunkSize <= RecommendedChunkSize <= MaxChunkSize
//   - All numeric outputs are finite and non-negative.
func ComputeResourceProfile(samples []ProfileSample, spec ExperimentSpec, prev ResourceProfile) ResourceProfile {
	minChunk, defChunk, maxChunk := spec.EffectiveChunkBounds()

	out := ResourceProfile{
		ExperimentID:         prev.ExperimentID,
		SampleCount:          len(samples),
		RecommendedChunkSize: clampInt(defChunk, minChunk, maxChunk),
	}

	if len(samples) == 0 {
		if spec.Resources.EstMemoryMB > 0 {
			out.P95PeakRSSBytes = memoryEstimateBytes(spec.Resources.EstMemoryMB)
		} else if prev.P95PeakRSSBytes > 0 {
			out.P95PeakRSSBytes = prev.P95PeakRSSBytes
		}
		if spec.Resources.EstCPUMillis > 0 {
			out.P95CPUMillis = int64(spec.Resources.EstCPUMillis)
		} else if prev.P95CPUMillis > 0 {
			out.P95CPUMillis = prev.P95CPUMillis
		}
		out.OOMCount = prev.OOMCount
		assertProfilePostconditions(out, minChunk, maxChunk, 0, false)
		return out
	}

	durations := make([]int64, len(samples))
	rssVals := make([]int64, len(samples))
	cpuVals := make([]int64, len(samples))
	msPerSeed := make([]float64, 0, len(samples))

	var maxWall int64
	var oomCount int
	for i, s := range samples {
		Assert(s.WallMS >= 0 && s.CPUUserMS >= 0 && s.CPUSysMS >= 0 && s.PeakRSSBytes >= 0 && s.SeedCount >= 0,
			"ComputeResourceProfile requires non-negative ProfileSample fields")
		durations[i] = s.WallMS
		if s.WallMS > maxWall {
			maxWall = s.WallMS
		}
		rssVals[i] = s.PeakRSSBytes
		if s.OOMKilled {
			oomCount++
		}
		if s.WallMS > 0 {
			totalCPUMS := float64(s.CPUUserMS) + float64(s.CPUSysMS)
			cpuMillis := math.Round((totalCPUMS * 1000.0) / float64(s.WallMS))
			if cpuMillis > float64(math.MaxInt64/2) {
				cpuVals[i] = math.MaxInt64 / 2
			} else if cpuMillis > 0 {
				cpuVals[i] = int64(cpuMillis)
			}
		}
		if s.SeedCount > 0 {
			msPerSeed = append(msPerSeed, float64(s.WallMS)/float64(s.SeedCount))
		}
	}

	out.P50DurationMS = percentileInt64(durations, 50)
	out.P90DurationMS = percentileInt64(durations, 90)
	out.P95CPUMillis = percentileInt64(cpuVals, 95)
	out.OOMCount = oomCount

	if len(msPerSeed) > 0 {
		out.MSPerSeedP90 = percentileFloat64(msPerSeed, 90)
	}

	rawP95RSS := percentileInt64(rssVals, 95)
	p95RSS := safeScaleInt64(rawP95RSS, RSSSafetyFactor)
	if oomCount > 0 {
		floor := p95RSS
		if prev.P95PeakRSSBytes > floor {
			floor = prev.P95PeakRSSBytes
		}
		estBytes := memoryEstimateBytes(spec.Resources.EstMemoryMB)
		if estBytes > floor {
			floor = estBytes
		}
		if floor < MinOOMRSSBytes {
			floor = MinOOMRSSBytes
		}
		bumped := safeScaleInt64(floor, OOMBumpFactor)
		if bumped <= p95RSS && p95RSS < math.MaxInt64 {
			bumped = p95RSS + 1
		}
		p95RSS = bumped
	}
	out.P95PeakRSSBytes = p95RSS

	targetSec := spec.TargetDurationSec
	if targetSec <= 0 {
		targetSec = DefaultTargetDurationSec
	}
	targetMS := float64(targetSec) * 1000.0

	recChunk := defChunk
	if out.MSPerSeedP90 > 0 {
		rawChunk := math.Round(targetMS / out.MSPerSeedP90)
		switch {
		case math.IsNaN(rawChunk) || rawChunk <= float64(minChunk):
			recChunk = minChunk
		case math.IsInf(rawChunk, 1) || rawChunk >= float64(maxChunk):
			recChunk = maxChunk
		default:
			recChunk = int(rawChunk)
		}
	}
	if oomCount > 0 {
		recChunk = max(minChunk, recChunk/2)
	}
	out.RecommendedChunkSize = clampInt(recChunk, minChunk, maxChunk)

	assertProfilePostconditions(out, minChunk, maxChunk, maxWall, true)
	return out
}

func assertProfilePostconditions(p ResourceProfile, minChunk, maxChunk int, maxWall int64, hasSamples bool) {
	Assert(p.SampleCount >= 0, "profile sample count non-negative")
	Assert(p.P50DurationMS >= 0 && p.P90DurationMS >= p.P50DurationMS, "profile P50 <= P90")
	if hasSamples {
		Assert(p.P90DurationMS <= maxWall, "profile P90 <= max wall duration")
	}
	Assert(p.MSPerSeedP90 >= 0 && !math.IsNaN(p.MSPerSeedP90) && !math.IsInf(p.MSPerSeedP90, 0), "profile ms_per_seed_p90 finite")
	Assert(p.P95PeakRSSBytes >= 0, "profile P95 peak RSS non-negative")
	Assert(p.P95CPUMillis >= 0, "profile P95 CPU millis non-negative")
	Assert(p.OOMCount >= 0, "profile OOM count non-negative")
	Assert(p.RecommendedChunkSize >= minChunk && p.RecommendedChunkSize <= maxChunk, "profile recommended chunk size within bounds")
}

// percentileInt64 computes the nearest-rank percentile p in (0, 100].
func percentileInt64(vals []int64, p float64) int64 {
	Assert(len(vals) > 0 && p > 0 && p <= 100, "percentileInt64 precondition")
	sorted := make([]int64, len(vals))
	copy(sorted, vals)
	slices.Sort(sorted)
	idx := int(math.Ceil((p/100.0)*float64(len(sorted)))) - 1
	idx = clampInt(idx, 0, len(sorted)-1)
	return sorted[idx]
}

// percentileFloat64 computes the nearest-rank percentile p in (0, 100].
func percentileFloat64(vals []float64, p float64) float64 {
	Assert(len(vals) > 0 && p > 0 && p <= 100, "percentileFloat64 precondition")
	sorted := make([]float64, len(vals))
	copy(sorted, vals)
	slices.Sort(sorted)
	idx := int(math.Ceil((p/100.0)*float64(len(sorted)))) - 1
	idx = clampInt(idx, 0, len(sorted)-1)
	return sorted[idx]
}

func safeScaleInt64(v int64, factor float64) int64 {
	Assert(v >= 0 && factor >= 0, "safeScaleInt64 precondition")
	if v == 0 || factor == 0 {
		return 0
	}
	scaled := math.Ceil(float64(v) * factor)
	if scaled >= float64(math.MaxInt64) {
		return math.MaxInt64
	}
	return int64(scaled)
}

func memoryEstimateBytes(memoryMB int) int64 {
	if int64(memoryMB) > math.MaxInt64/bytesPerMiB {
		return math.MaxInt64
	}
	return int64(memoryMB) * bytesPerMiB
}

func clampInt(v, lo, hi int) int {
	Assert(lo <= hi, "clampInt lo <= hi")
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
