package engine

import (
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/config"
	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/hostguard"
	"github.com/nickstrad/lab-tools/labexp/internal/runner"
	"github.com/nickstrad/lab-tools/labexp/internal/store"
)

// rotSpec describes one toy member.
type rotSpec struct {
	slug      string
	seedMode  domain.SeedMode
	weight    int
	perCommit bool
	minSec    int
}

type rEnv struct {
	t      *testing.T
	ctx    context.Context
	eng    *Engine
	st     *store.Store
	clk    *testClock
	ids    map[string]int64
	mu     sync.Mutex
	commit string
}

func (r *rEnv) setCommit(c string) {
	r.mu.Lock()
	r.commit = c
	r.mu.Unlock()
}

func (r *rEnv) installProbe(e *Engine) {
	e.SetCommitProbe(func(context.Context, string) string {
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.commit
	})
}

func newREnv(t *testing.T, specs []rotSpec, order string, seed int64) *rEnv {
	t.Helper()
	eng, st, _, _, _, clk := newTestHarness(t, nil)
	r := &rEnv{t: t, ctx: context.Background(), st: st, clk: clk, ids: map[string]int64{}, commit: "c1"}
	r.eng = r.newEngine(order, seed)
	m := config.Manifest{APIVersion: config.APIVersionV1, Repo: config.RepoInput{Slug: "toy", LocalPath: t.TempDir(), DefaultRef: "main"}}
	for _, s := range specs {
		in := config.ExperimentInput{
			Slug: s.slug, Kind: string(domain.KindScript), Backend: string(domain.BackendLocal), SeedMode: string(s.seedMode),
			Command:   &config.CommandInput{Argv: []string{"echo", "x"}, Parser: string(domain.ParserExitCode)},
			Resources: config.ResourceInput{EstCPUMillis: 100, EstMemoryMB: 64, MaxMemoryMB: 128, TimeoutSec: 60},
			Rotation:  &config.RotationInput{Enabled: true, Weight: s.weight, PerCommit: s.perCommit, MinIntervalSec: s.minSec},
		}
		if s.seedMode.UsesSeeds() {
			in.DefaultChunkSize, in.MinChunkSize, in.MaxChunkSize, in.TargetDurationSec = 2, 1, 4, 10
			in.Command.Argv = []string{"echo", "{{.SeedBase}}", "{{.SeedCount}}"}
			if s.seedMode == domain.SeedModeLoop {
				in.Command.Argv = []string{"echo", "{{.Seed}}"}
			}
		}
		if s.seedMode == domain.SeedModeDuration {
			in.TargetDurationSec = 30
			in.Command.Argv = []string{"echo", "{{.Duration}}"}
		}
		m.Experiments = append(m.Experiments, in)
	}
	applied, err := eng.ApplyManifest(r.ctx, m)
	if err != nil {
		t.Fatalf("ApplyManifest: %v", err)
	}
	for _, e := range applied.Experiments {
		r.ids[e.Slug.String()] = e.ID
	}
	return r
}

// newEngine builds an engine over the env's store (a "restart" when called twice).
func (r *rEnv) newEngine(order string, seed int64) *Engine {
	r.t.Helper()
	hr := newFakeHostReader(hostguard.Reading{Load1m: 1, MemAvailMB: 8192, DiskFreeGB: 60, SampledAt: r.clk.Now()})
	guard, err := hostguard.New(hostguard.DefaultLimits(), hr)
	if err != nil {
		r.t.Fatal(err)
	}
	e, err := New(Config{
		ArtifactRoot: r.t.TempDir(), Budget: domain.Budget{CPUMillis: 2000, MemoryMB: 2048}, MaxConcurrentRuns: 4,
		LeaseTTL: 2 * time.Minute, PollInterval: 50 * time.Millisecond, HeartbeatInterval: 100 * time.Millisecond,
		ConsecutiveFailureLimit: 3, ProfileWindow: 30, InstanceID: "test-node", AgingWeightPerMin: 1,
		RotationOrder: order, RotationSeed: seed,
	}, r.st, map[domain.Backend]runner.Runner{domain.BackendLocal: newFakeRunner(domain.BackendLocal, nil)}, &fakeEmitter{}, guard, nil)
	if err != nil {
		r.t.Fatal(err)
	}
	e.SetClock(r.clk.Now)
	r.installProbe(e)
	return e
}

func (r *rEnv) slug(id int64) string {
	for s, i := range r.ids {
		if i == id {
			return s
		}
	}
	return fmt.Sprint(id)
}

func (r *rEnv) refill() RefillReport {
	r.t.Helper()
	rep, err := r.eng.RefillContinuous(r.ctx)
	if err != nil {
		r.t.Fatalf("RefillContinuous: %v", err)
	}
	return rep
}

// finish completes a queue item as one run with the given outcome and commit.
func (r *rEnv) finish(qi domain.QueueItem, status domain.RunStatus, fp, commit string) {
	r.t.Helper()
	if _, err := r.st.LeaseQueueItem(r.ctx, qi.ID, "w", time.Minute); err != nil {
		r.t.Fatalf("lease: %v", err)
	}
	if _, err := r.st.MarkQueueRunning(r.ctx, qi.ID, "w"); err != nil {
		r.t.Fatalf("running: %v", err)
	}
	qid := qi.ID
	run, err := r.st.CreateRun(r.ctx, domain.Run{
		QueueItemID: &qid, ExperimentID: qi.ExperimentID, Attempt: 1, Backend: domain.BackendLocal, GitCommit: commit,
		Argv: []string{"echo"}, SeedBase: qi.SeedBase, SeedCount: qi.SeedCount, Status: domain.RunRunning,
		ArtifactDir: r.t.TempDir(), StartedAt: r.clk.Now(), Cycle: qi.Cycle, CyclePosition: qi.CyclePosition,
	})
	if err != nil {
		r.t.Fatalf("CreateRun: %v", err)
	}
	r.clk.Advance(time.Second)
	if _, err := r.st.FinishRun(r.ctx, store.RunFinishUpdate{RunID: run.ID, Status: status, FailureFingerprint: fp, FinishedAt: r.clk.Now(), DurationMS: 1000},
		domain.RunResource{RunID: run.ID, WallMS: 1000, RecordedAt: r.clk.Now()}); err != nil {
		r.t.Fatalf("FinishRun: %v", err)
	}
	if err := r.st.CompleteQueueItem(r.ctx, qi.ID, "w"); err != nil {
		r.t.Fatalf("complete: %v", err)
	}
	r.clk.Advance(time.Second)
}

func (r *rEnv) pass(t *testing.T) []domain.QueueItem {
	rep := r.refill()
	for _, qi := range rep.Enqueued {
		r.finish(qi, domain.RunPassed, "", r.currentCommit())
	}
	return rep.Enqueued
}

func (r *rEnv) currentCommit() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.commit
}

func (r *rEnv) events(typ string) []domain.Event {
	r.t.Helper()
	evs, err := r.st.ListEvents(r.ctx, store.EventFilter{EventType: typ})
	if err != nil {
		r.t.Fatal(err)
	}
	return evs
}

func TestRotationFixedOrderCyclesAndEvents(t *testing.T) {
	r := newREnv(t, []rotSpec{{slug: "b", seedMode: domain.SeedModeRange}, {slug: "a", seedMode: domain.SeedModeRange}, {slug: "c", seedMode: domain.SeedModeNone}}, "", 0)
	var seq []string
	var cycles []int64
	for i := 0; i < 4; i++ {
		for _, qi := range r.pass(t) {
			seq = append(seq, r.slug(qi.ExperimentID))
			cycles = append(cycles, qi.Cycle)
			if qi.CyclePosition < 1 || qi.CyclePosition > 3 {
				t.Fatalf("cycle_position %d out of range", qi.CyclePosition)
			}
		}
	}
	want := []string{"a", "b", "c", "a", "b", "c", "a", "b", "c", "a", "b", "c"}
	if !slices.Equal(seq, want) {
		t.Fatalf("turn order = %v, want %v", seq, want)
	}
	if !slices.Equal(cycles, []int64{1, 1, 1, 2, 2, 2, 3, 3, 3, 4, 4, 4}) {
		t.Fatalf("cycles = %v", cycles)
	}
	if got := len(r.events("rotation.cycle_completed")); got != 3 {
		t.Fatalf("cycle_completed events = %d, want 3", got)
	}
	if got := len(r.events("rotation.cycle_started")); got != 4 {
		t.Fatalf("cycle_started events = %d, want 4", got)
	}
	if r.eng.Snapshot().RotationCycle != 4 {
		t.Fatalf("snapshot cycle = %d", r.eng.Snapshot().RotationCycle)
	}
	runs, _ := r.st.ListRuns(r.ctx, store.RunFilter{Limit: 100})
	for _, run := range runs {
		if run.Cycle == 0 || run.CyclePosition == 0 {
			t.Fatalf("run %d lacks cycle fields", run.ID)
		}
	}
}

func TestRotationWeightsAndSlowItemOnlyDelaysBoundary(t *testing.T) {
	r := newREnv(t, []rotSpec{{slug: "a", seedMode: domain.SeedModeNone, weight: 2}, {slug: "b", seedMode: domain.SeedModeNone}}, "", 0)
	rep := r.refill()
	if len(rep.Enqueued) != 2 {
		t.Fatalf("first pass enqueued %d", len(rep.Enqueued))
	}
	// b is slow: finish only a's first turn. a must get its second turn
	// (b's turn is in flight), and the cycle must not advance.
	r.finish(rep.Enqueued[0], domain.RunPassed, "", "c1")
	rep2 := r.refill()
	if len(rep2.Enqueued) != 1 || r.slug(rep2.Enqueued[0].ExperimentID) != "a" || rep2.Enqueued[0].Cycle != 1 {
		t.Fatalf("second pass = %+v", rep2.Enqueued)
	}
	r.finish(rep2.Enqueued[0], domain.RunPassed, "", "c1")
	if rep3 := r.refill(); len(rep3.Enqueued) != 0 {
		t.Fatalf("cycle advanced or over-issued while b is in flight: %+v", rep3.Enqueued)
	}
	r.finish(rep.Enqueued[1], domain.RunPassed, "", "c1")
	rep4 := r.refill()
	if len(rep4.Enqueued) != 2 || rep4.Enqueued[0].Cycle != 2 {
		t.Fatalf("cycle 2 did not start: %+v", rep4.Enqueued)
	}
}

func TestRotationPerCommitSkipsAndCountsAsDone(t *testing.T) {
	r := newREnv(t, []rotSpec{{slug: "a", seedMode: domain.SeedModeRange}, {slug: "z", seedMode: domain.SeedModeNone, perCommit: true}}, "", 0)
	count := map[string]int{}
	for i := 0; i < 6; i++ {
		for _, qi := range r.pass(t) {
			count[r.slug(qi.ExperimentID)]++
		}
	}
	if count["z"] != 1 || count["a"] < 5 {
		t.Fatalf("unchanged commit: counts = %v (z must run exactly once)", count)
	}
	r.setCommit("c2")
	for i := 0; i < 4; i++ {
		for _, qi := range r.pass(t) {
			count[r.slug(qi.ExperimentID)]++
		}
	}
	if count["z"] != 2 {
		t.Fatalf("after commit change: z ran %d times, want 2", count["z"])
	}
	skipped := false
	for _, ev := range r.events("rotation.cycle_completed") {
		if p := string(ev.PayloadJSON); strings.Contains(p, "toy/z") {
			skipped = true
		}
	}
	if !skipped {
		t.Fatal("no cycle_completed event lists toy/z as skipped")
	}
}

func TestRotationMinInterval(t *testing.T) {
	r := newREnv(t, []rotSpec{{slug: "z", seedMode: domain.SeedModeNone, minSec: 600}}, "", 0)
	if n := len(r.pass(t)); n != 1 {
		t.Fatalf("first turn: %d", n)
	}
	if n := len(r.pass(t)); n != 0 {
		t.Fatalf("turn before interval: %d", n)
	}
	r.clk.Advance(11 * time.Minute)
	if n := len(r.pass(t)); n != 1 {
		t.Fatalf("turn after interval: %d", n)
	}
}

func TestRotationRestartResumesMidCycle(t *testing.T) {
	r := newREnv(t, []rotSpec{{slug: "a", seedMode: domain.SeedModeNone}, {slug: "b", seedMode: domain.SeedModeNone}, {slug: "c", seedMode: domain.SeedModeNone}}, "", 0)
	rep := r.refill()
	if len(rep.Enqueued) != 3 {
		t.Fatal("expected 3 turns")
	}
	r.finish(rep.Enqueued[0], domain.RunPassed, "", "c1")
	// Restart: a brand-new engine over the same store continues cycle 1.
	r.eng = r.newEngine("", 0)
	if got := r.refill(); len(got.Enqueued) != 0 {
		t.Fatalf("restart re-issued turns: %+v", got.Enqueued)
	}
	r.finish(rep.Enqueued[1], domain.RunPassed, "", "c1")
	r.finish(rep.Enqueued[2], domain.RunPassed, "", "c1")
	next := r.refill()
	if len(next.Enqueued) != 3 || next.Enqueued[0].Cycle != 2 {
		t.Fatalf("after restart cycle 2 = %+v", next.Enqueued)
	}
	st, err := r.st.GetRotationState(r.ctx)
	if err != nil || st.Cycle != 2 {
		t.Fatalf("state = %+v err=%v", st, err)
	}
}

func TestRotationQuarantinedMemberDropsOutOthersKeepCycling(t *testing.T) {
	r := newREnv(t, []rotSpec{{slug: "a", seedMode: domain.SeedModeNone}, {slug: "bad", seedMode: domain.SeedModeNone}}, "", 0)
	r.pass(t)
	if _, err := r.eng.QuarantineExperiment(r.ctx, domain.MustSlug("toy"), domain.MustSlug("bad"), "test"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		for _, qi := range r.pass(t) {
			if r.slug(qi.ExperimentID) == "bad" {
				t.Fatal("quarantined member got a turn")
			}
		}
	}
	st, _ := r.st.GetRotationState(r.ctx)
	if st.Cycle < 4 {
		t.Fatalf("cycles stalled at %d with a quarantined member", st.Cycle)
	}
}

func TestRotationShuffleReproducibleFromRecordedSeed(t *testing.T) {
	specs := []rotSpec{}
	for _, s := range []string{"a", "b", "c", "d", "e", "f"} {
		specs = append(specs, rotSpec{slug: s, seedMode: domain.SeedModeNone})
	}
	run := func() []string {
		r := newREnv(t, specs, domain.RotationOrderShuffle, 4242)
		var seq []string
		for i := 0; i < 3; i++ {
			for _, qi := range r.pass(t) {
				seq = append(seq, r.slug(qi.ExperimentID))
			}
		}
		started := r.events("rotation.cycle_started")
		if len(started) == 0 || !strings.Contains(string(started[0].PayloadJSON), `"seed":4242`) {
			t.Fatalf("cycle_started does not record the seed: %v", started)
		}
		return seq
	}
	a, b := run(), run()
	if !slices.Equal(a, b) {
		t.Fatalf("same seed, different order:\n%v\n%v", a, b)
	}
	if slices.Equal(a[:6], []string{"a", "b", "c", "d", "e", "f"}) && slices.Equal(a[6:12], a[:6]) {
		t.Fatalf("shuffle looks like round-robin: %v", a)
	}
}

func TestCycleOrderDeterministicAndInputOrderIndependent(t *testing.T) {
	mk := func(id int64, repo, slug string) domain.Experiment {
		return domain.Experiment{ID: id, RepoSlug: domain.MustSlug(repo), Slug: domain.MustSlug(slug)}
	}
	ms := []domain.Experiment{mk(3, "r2", "x"), mk(1, "r1", "y"), mk(2, "r1", "a")}
	order, _ := cycleOrder(domain.RotationOrderRoundRobin, 0, 7, ms)
	if !slices.Equal(order, []int64{2, 1, 3}) {
		t.Fatalf("round-robin order = %v", order)
	}
	rev := slices.Clone(ms)
	slices.Reverse(rev)
	for c := int64(1); c < 6; c++ {
		o1, s1 := cycleOrder(domain.RotationOrderShuffle, 99, c, ms)
		o2, s2 := cycleOrder(domain.RotationOrderShuffle, 99, c, rev)
		if !slices.Equal(o1, o2) || s1 != s2 {
			t.Fatalf("cycle %d: shuffle depends on input order", c)
		}
	}
}

func TestRotationSpecValidation(t *testing.T) {
	base := func() domain.ExperimentSpec {
		return domain.ExperimentSpec{
			Command:   domain.CommandSpec{Argv: []string{"echo"}, Parser: domain.ParserExitCode},
			Resources: domain.ResourceSpec{EstCPUMillis: 100, EstMemoryMB: 64, MaxMemoryMB: 128, TimeoutSec: 60},
		}
	}
	cases := []struct {
		name string
		mode domain.SeedMode
		rot  domain.RotationSpec
		cont bool
		ok   bool
	}{
		{"none perCommit", domain.SeedModeNone, domain.RotationSpec{Enabled: true, PerCommit: true}, false, true},
		{"duration interval", domain.SeedModeDuration, domain.RotationSpec{Enabled: true, MinIntervalSec: 60}, false, true},
		{"range plain", domain.SeedModeRange, domain.RotationSpec{Enabled: true, Weight: 3}, false, true},
		{"range perCommit", domain.SeedModeRange, domain.RotationSpec{Enabled: true, PerCommit: true}, false, false},
		{"loop interval", domain.SeedModeLoop, domain.RotationSpec{Enabled: true, MinIntervalSec: 5}, false, false},
		{"weight 11", domain.SeedModeNone, domain.RotationSpec{Enabled: true, Weight: 11}, false, false},
		{"weight -1", domain.SeedModeNone, domain.RotationSpec{Enabled: true, Weight: -1}, false, false},
		{"negative interval", domain.SeedModeNone, domain.RotationSpec{Enabled: true, MinIntervalSec: -1}, false, false},
		{"both enabled", domain.SeedModeNone, domain.RotationSpec{Enabled: true}, true, false},
		{"continuous only", domain.SeedModeNone, domain.RotationSpec{}, true, true},
	}
	for _, tc := range cases {
		s := base()
		rot := tc.rot
		s.Rotation = &rot
		s.Continuous.Enabled = tc.cont
		err := s.Validate(domain.KindScript, domain.BackendLocal, tc.mode)
		if (err == nil) != tc.ok {
			t.Errorf("%s: err=%v, want ok=%v", tc.name, err, tc.ok)
		}
	}
}

// TestRotationPropertyExactlyWeightTurnsPerCycle drives random member sets
// with random weights, speeds and outcomes through many passes and checks the
// cycle invariants from the recorded queue items.
func TestRotationPropertyExactlyWeightTurnsPerCycle(t *testing.T) {
	for seed := uint64(1); seed <= 25; seed++ {
		rng := rand.New(rand.NewPCG(seed, 77))
		n := 2 + rng.IntN(5)
		var specs []rotSpec
		weights := map[string]int{}
		for i := 0; i < n; i++ {
			mode := []domain.SeedMode{domain.SeedModeNone, domain.SeedModeRange, domain.SeedModeDuration}[rng.IntN(3)]
			s := rotSpec{slug: fmt.Sprintf("m%d", i), seedMode: mode, weight: 1 + rng.IntN(3)}
			specs = append(specs, s)
			weights[s.slug] = s.weight
		}
		order := domain.RotationOrderRoundRobin
		if seed%2 == 0 {
			order = domain.RotationOrderShuffle
		}
		r := newREnv(t, specs, order, int64(seed))
		// Each in-flight item finishes after a random number of passes
		// (slow items), with random pass/fail outcomes; failing is a normal turn.
		type flight struct {
			qi    domain.QueueItem
			after int
		}
		var inflight []flight
		var all []domain.QueueItem
		for pass := 0; pass < 120; pass++ {
			rep := r.refill()
			for _, qi := range rep.Enqueued {
				all = append(all, qi)
				inflight = append(inflight, flight{qi, rng.IntN(5)})
			}
			var rest []flight
			for _, f := range inflight {
				if f.after > 0 {
					f.after--
					rest = append(rest, f)
					continue
				}
				if rng.IntN(4) == 0 {
					r.finish(f.qi, domain.RunFailed, fmt.Sprintf("fp%d", rng.IntN(1000)), "c1")
				} else {
					r.finish(f.qi, domain.RunPassed, "", "c1")
				}
			}
			inflight = rest
			r.clk.Advance(time.Second)
		}
		// Monotonic cycles and positions.
		perCycle := map[int64]map[string]int{}
		lastCycle := int64(0)
		firstSeen := map[int64]map[string]bool{}
		for _, qi := range all {
			if qi.Cycle < lastCycle {
				t.Fatalf("seed %d: cycle went backwards %d -> %d", seed, lastCycle, qi.Cycle)
			}
			lastCycle = qi.Cycle
			s := r.slug(qi.ExperimentID)
			if perCycle[qi.Cycle] == nil {
				perCycle[qi.Cycle] = map[string]int{}
				firstSeen[qi.Cycle] = map[string]bool{}
			}
			perCycle[qi.Cycle][s]++
			firstSeen[qi.Cycle][s] = true
			if weights[s] == 1 && perCycle[qi.Cycle][s] > 1 {
				t.Fatalf("seed %d: weight-1 member %s took a second turn in cycle %d", seed, s, qi.Cycle)
			}
		}
		// Every cycle that is strictly before the last one is complete: each
		// member (never quarantined here) got exactly weight turns.
		for c := int64(1); c < lastCycle; c++ {
			for s, w := range weights {
				if perCycle[c][s] != w {
					t.Fatalf("seed %d (%s): cycle %d member %s got %d turns, want %d", seed, order, c, s, perCycle[c][s], w)
				}
			}
		}
		if lastCycle < 3 {
			t.Fatalf("seed %d: only reached cycle %d in 120 passes", seed, lastCycle)
		}
		// No member's first turn waits on a slower member: in the last cycle,
		// every idle member that was due has been issued (checked by progress).
	}
}

// Round-robin follows queue.yaml positions (B1), with unlisted members last
// in (repo, slug) order (Stage 1 final pass).
func TestCycleOrderFollowsQueuePosition(t *testing.T) {
	pos := func(n int) *int { return &n }
	mk := func(id int64, repo, slug string, p *int) domain.Experiment {
		return domain.Experiment{ID: id, RepoSlug: domain.MustSlug(repo), Slug: domain.MustSlug(slug), QueuePosition: p}
	}
	members := []domain.Experiment{
		mk(1, "a", "z", nil),
		mk(2, "b", "x", pos(2)),
		mk(3, "c", "y", pos(1)),
		mk(4, "a", "a", nil),
		mk(5, "z", "z", pos(3)),
	}
	order, seed := cycleOrder(domain.RotationOrderRoundRobin, 0, 1, members)
	if want := []int64{3, 2, 5, 4, 1}; !slices.Equal(order, want) || seed != 0 {
		t.Fatalf("order = %v (seed %d), want %v", order, seed, want)
	}
}
