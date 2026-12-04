package engine

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/store"
)

// qEnv is a two-item registry ("bad" and "good", both continuous) on a fake
// clock with a controllable commit probe.
type qEnv struct {
	t     *testing.T
	ctx   context.Context
	eng   *Engine
	st    *store.Store
	clk   *testClock
	bad   int64
	good  int64
	probe struct {
		mu     sync.Mutex
		commit string
	}
}

func (q *qEnv) setCommit(c string) {
	q.probe.mu.Lock()
	q.probe.commit = c
	q.probe.mu.Unlock()
}

func newQEnv(t *testing.T) *qEnv {
	t.Helper()
	eng, st, _, _, _, clk := newTestHarness(t, nil)
	q := &qEnv{t: t, ctx: context.Background(), eng: eng, st: st, clk: clk}
	q.setCommit("c1")
	eng.SetCommitProbe(func(context.Context, string) string {
		q.probe.mu.Lock()
		defer q.probe.mu.Unlock()
		return q.probe.commit
	})
	m := sampleManifest("toy", t.TempDir())
	m.Experiments[0].Slug = "bad"
	m.Experiments[0].Continuous.TargetSeeds = 0
	m.Experiments[0].DefaultChunkSize = 2
	good := m.Experiments[0]
	good.Slug = "good"
	m.Experiments = append(m.Experiments, good)
	applied, err := eng.ApplyManifest(q.ctx, m)
	if err != nil {
		t.Fatalf("ApplyManifest: %v", err)
	}
	for _, e := range applied.Experiments {
		if e.Slug.String() == "bad" {
			q.bad = e.ID
		} else {
			q.good = e.ID
		}
	}
	return q
}

func (q *qEnv) reapply() {
	q.t.Helper()
	m := sampleManifest("toy", q.t.TempDir())
	m.Experiments[0].Slug = "bad"
	m.Experiments[0].Continuous.TargetSeeds = 0
	good := m.Experiments[0]
	good.Slug = "good"
	m.Experiments = append(m.Experiments, good)
	if _, err := q.eng.ApplyManifest(q.ctx, m); err != nil {
		q.t.Fatalf("re-apply: %v", err)
	}
}

func (q *qEnv) exp(id int64) domain.Experiment {
	q.t.Helper()
	e, err := q.st.GetExperimentByID(q.ctx, id)
	if err != nil {
		q.t.Fatal(err)
	}
	return e
}

// finish runs a queue item through lease/running/done with the given outcome.
func (q *qEnv) finish(qi domain.QueueItem, status domain.RunStatus, fp, commit string) int64 {
	q.t.Helper()
	if _, err := q.st.LeaseQueueItem(q.ctx, qi.ID, "w", time.Minute); err != nil {
		q.t.Fatalf("lease: %v", err)
	}
	if _, err := q.st.MarkQueueRunning(q.ctx, qi.ID, "w"); err != nil {
		q.t.Fatalf("running: %v", err)
	}
	qid := qi.ID
	run, err := q.st.CreateRun(q.ctx, domain.Run{
		QueueItemID: &qid, ExperimentID: qi.ExperimentID, Attempt: 1, Backend: domain.BackendLocal,
		GitCommit: commit, Argv: []string{"echo"}, SeedBase: qi.SeedBase, SeedCount: qi.SeedCount,
		Status: domain.RunRunning, ArtifactDir: q.t.TempDir(), StartedAt: q.clk.Now(),
	})
	if err != nil {
		q.t.Fatalf("CreateRun: %v", err)
	}
	q.clk.Advance(time.Second)
	if _, err := q.st.FinishRun(q.ctx, store.RunFinishUpdate{
		RunID: run.ID, Status: status, FailureFingerprint: fp, FinishedAt: q.clk.Now(), DurationMS: 1000,
	}, domain.RunResource{RunID: run.ID, WallMS: 1000, RecordedAt: q.clk.Now()}); err != nil {
		q.t.Fatalf("FinishRun: %v", err)
	}
	if err := q.st.CompleteQueueItem(q.ctx, qi.ID, "w"); err != nil {
		q.t.Fatalf("complete: %v", err)
	}
	q.clk.Advance(time.Second)
	return run.ID
}

// turn refills once and finishes every enqueued item with outcome(expID).
func (q *qEnv) turn(outcome func(expID int64) (domain.RunStatus, string)) RefillReport {
	q.t.Helper()
	rep, err := q.eng.RefillContinuous(q.ctx)
	if err != nil {
		q.t.Fatalf("RefillContinuous: %v", err)
	}
	for _, qi := range rep.Enqueued {
		st, fp := outcome(qi.ExperimentID)
		q.finish(qi, st, fp, "c1")
	}
	return rep
}

func (q *qEnv) failBadPassGood(fp string) func(int64) (domain.RunStatus, string) {
	return func(id int64) (domain.RunStatus, string) {
		if id == q.bad {
			return domain.RunFailed, fp
		}
		return domain.RunPassed, ""
	}
}

func events(t *testing.T, q *qEnv, expID int64, typ string) []domain.Event {
	t.Helper()
	evs, err := q.st.ListEvents(q.ctx, store.EventFilter{EntityType: "experiment", EntityID: expID, EventType: typ})
	if err != nil {
		t.Fatal(err)
	}
	return evs
}

func payload(t *testing.T, ev domain.Event) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(ev.PayloadJSON, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// A quarantined item must never stall the others: every round, the good item
// is refilled while the bad one is quarantined after exactly three failures.
func TestQuarantineNeverStallsOtherItems(t *testing.T) {
	q := newQEnv(t)
	goodRounds, badRuns := 0, 0
	for round := 1; round <= 10; round++ {
		rep := q.turn(q.failBadPassGood("fp-x"))
		var sawGood, sawBad bool
		for _, qi := range rep.Enqueued {
			sawGood = sawGood || qi.ExperimentID == q.good
			sawBad = sawBad || qi.ExperimentID == q.bad
		}
		if !sawGood {
			t.Fatalf("round %d: good item was not refilled (report %+v)", round, rep)
		}
		if sawGood {
			goodRounds++
		}
		if sawBad {
			badRuns++
		}
	}
	if badRuns != domain.QuarantineStreakLength {
		t.Fatalf("bad item ran %d times, want exactly %d before quarantine", badRuns, domain.QuarantineStreakLength)
	}
	if goodRounds != 10 {
		t.Fatalf("good item refilled in %d/10 rounds", goodRounds)
	}
	bad := q.exp(q.bad)
	if !bad.Enabled {
		t.Fatal("quarantine must not change enabled")
	}
	if bad.Quarantine.State != domain.QuarantineQuarantined || bad.Quarantine.Reason != domain.QuarantineReasonFingerprint ||
		bad.Quarantine.Fingerprint != "fp-x" || bad.Quarantine.Count != 1 || bad.Quarantine.Commit != "c1" {
		t.Fatalf("unexpected quarantine record %+v", bad.Quarantine)
	}
	if q.exp(q.good).Quarantine.State.Normalized() != domain.QuarantineNone {
		t.Fatal("good item must stay out of quarantine")
	}
	evs := events(t, q, q.bad, store.EventItemQuarantined)
	if len(evs) != 1 {
		t.Fatalf("want 1 item.quarantined event, got %d", len(evs))
	}
	p := payload(t, evs[0])
	if p["reason"] != "fingerprint" || p["fingerprint"] != "fp-x" || len(p["run_ids"].([]any)) != 3 {
		t.Fatalf("event payload %+v", p)
	}
	if snap := q.eng.Snapshot(); snap.PausedExperiments != 1 {
		t.Fatalf("paused_failures = %d, want 1", snap.PausedExperiments)
	}
}

func TestQuarantineReasons(t *testing.T) {
	for _, tc := range []struct {
		status domain.RunStatus
		fp     string
		reason domain.QuarantineReason
	}{
		{domain.RunInfraError, "whatever", domain.QuarantineReasonInfra},
		{domain.RunIncomplete, "", domain.QuarantineReasonTimeout},
	} {
		q := newQEnv(t)
		for range 4 {
			q.turn(func(id int64) (domain.RunStatus, string) {
				if id == q.bad {
					return tc.status, tc.fp
				}
				return domain.RunPassed, ""
			})
		}
		if got := q.exp(q.bad).Quarantine; got.State != domain.QuarantineQuarantined || got.Reason != tc.reason {
			t.Fatalf("%s: got %+v", tc.status, got)
		}
	}
}

func TestQuarantineCanceledRunsNeitherCountNorBreak(t *testing.T) {
	q := newQEnv(t)
	run := func(status domain.RunStatus, fp string) {
		rep, err := q.eng.RefillContinuous(q.ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, qi := range rep.Enqueued {
			if qi.ExperimentID == q.bad {
				q.finish(qi, status, fp, "c1")
			} else {
				q.finish(qi, domain.RunPassed, "", "c1")
			}
		}
	}
	run(domain.RunFailed, "x")
	run(domain.RunCanceled, "")
	run(domain.RunFailed, "x")
	run(domain.RunCanceled, "")
	if st := q.exp(q.bad).Quarantine.State.Normalized(); st != domain.QuarantineNone {
		t.Fatalf("two failures plus cancels must not trip, state=%s", st)
	}
	run(domain.RunFailed, "x")
	run(domain.RunPassed, "") // observe the trip on the next pass
	if st := q.exp(q.bad).Quarantine.State; st != domain.QuarantineQuarantined {
		t.Fatalf("third failure should trip across canceled runs, state=%s", st)
	}
}

func TestManifestApplyAndEnableNeverClearQuarantine(t *testing.T) {
	q := newQEnv(t)
	for range 4 {
		q.turn(q.failBadPassGood("fp-x"))
	}
	before := q.exp(q.bad).Quarantine
	if before.State != domain.QuarantineQuarantined {
		t.Fatalf("setup: %+v", before)
	}
	q.reapply()
	if err := q.eng.SetExperimentEnabled(q.ctx, domain.MustSlug("toy"), domain.MustSlug("bad"), false); err != nil {
		t.Fatal(err)
	}
	if err := q.eng.SetExperimentEnabled(q.ctx, domain.MustSlug("toy"), domain.MustSlug("bad"), true); err != nil {
		t.Fatal(err)
	}
	q.reapply()
	after := q.exp(q.bad)
	if after.Quarantine.State != domain.QuarantineQuarantined || after.Quarantine.Fingerprint != "fp-x" ||
		after.Quarantine.Count != before.Count || !after.Enabled {
		t.Fatalf("quarantine changed by apply/enable: before=%+v after=%+v", before, after.Quarantine)
	}
	rep, err := q.eng.RefillContinuous(q.ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, qi := range rep.Enqueued {
		if qi.ExperimentID == q.bad {
			t.Fatal("quarantined item was enqueued after re-apply")
		}
	}
}

func TestQuarantineCancelsQueuedButNotRunning(t *testing.T) {
	q := newQEnv(t)
	for range 3 {
		q.turn(q.failBadPassGood("fp-x"))
	}
	// Three failures are in; simulate leftover queued and running work.
	queued, err := q.st.EnqueueItem(q.ctx, domain.QueueItem{
		ExperimentID: q.bad, Priority: 50, EstCPUMillis: 100, EstMemMB: 64, EstDurationSec: 10, Status: domain.QueueQueued,
	})
	if err != nil {
		t.Fatal(err)
	}
	running, err := q.st.EnqueueItem(q.ctx, domain.QueueItem{
		ExperimentID: q.bad, Priority: 50, EstCPUMillis: 100, EstMemMB: 64, EstDurationSec: 10, Status: domain.QueueQueued,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.st.LeaseQueueItem(q.ctx, running.ID, "w", time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := q.st.MarkQueueRunning(q.ctx, running.ID, "w"); err != nil {
		t.Fatal(err)
	}
	if _, err := q.eng.ReconcileQuarantine(q.ctx); err != nil {
		t.Fatal(err)
	}
	items, _ := q.st.ListQueueItems(q.ctx, store.QueueFilter{ExperimentID: q.bad})
	got := map[int64]domain.QueueStatus{}
	for _, it := range items {
		got[it.ID] = it.Status
	}
	if got[queued.ID] != domain.QueueCanceled {
		t.Fatalf("queued item should be canceled, got %s", got[queued.ID])
	}
	if got[running.ID] != domain.QueueRunning {
		t.Fatalf("running item must be left alone, got %s", got[running.ID])
	}
}

func TestProbationOnNewCommitThenRelease(t *testing.T) {
	q := newQEnv(t)
	for range 4 {
		q.turn(q.failBadPassGood("fp-x"))
	}
	if _, err := q.eng.ReconcileQuarantine(q.ctx); err != nil {
		t.Fatal(err)
	}
	if st := q.exp(q.bad).Quarantine.State; st != domain.QuarantineQuarantined {
		t.Fatalf("setup state %s", st)
	}

	// Same commit: no probation, however often we look.
	q.clk.Advance(time.Hour)
	qrep, _ := q.eng.ReconcileQuarantine(q.ctx)
	if len(qrep.ProbationRuns) != 0 {
		t.Fatal("probation must not start on unchanged commit before the cool-off")
	}

	// A new commit: one probation turn.
	q.setCommit("c2")
	rep, err := q.eng.RefillContinuous(q.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Quarantine.ProbationRuns) != 1 {
		t.Fatalf("want probation to start, got %+v", rep.Quarantine)
	}
	var badItems []domain.QueueItem
	for _, qi := range rep.Enqueued {
		if qi.ExperimentID == q.bad {
			badItems = append(badItems, qi)
		}
	}
	if len(badItems) != 1 {
		t.Fatalf("probation must enqueue exactly one item, got %d", len(badItems))
	}
	ev := events(t, q, q.bad, store.EventItemProbationStarted)
	if len(ev) != 1 || payload(t, ev[0])["trigger"] != "new_commit" {
		t.Fatalf("probation_started event: %+v", ev)
	}
	// No second turn while the first is in flight, nor at the next pass.
	for range 2 {
		rep, _ = q.eng.RefillContinuous(q.ctx)
		for _, qi := range rep.Enqueued {
			if qi.ExperimentID == q.bad {
				t.Fatal("second probation turn enqueued")
			}
		}
	}
	// The fix works: probation run passes -> released, back in rotation.
	q.finish(badItems[0], domain.RunPassed, "", "c2")
	rep, _ = q.eng.RefillContinuous(q.ctx)
	if len(rep.Quarantine.Released) != 1 {
		t.Fatalf("pass should release: %+v", rep.Quarantine)
	}
	if got := q.exp(q.bad).Quarantine; got.State.Normalized() != domain.QuarantineNone || got.Count != 0 {
		t.Fatalf("after pass: %+v", got)
	}
	found := false
	for _, qi := range rep.Enqueued {
		found = found || qi.ExperimentID == q.bad
	}
	if !found {
		t.Fatal("released item should be refilled in the same pass")
	}
	rel := events(t, q, q.bad, store.EventItemReleased)
	if len(rel) != 1 || payload(t, rel[0])["why"] != "probation_passed" {
		t.Fatalf("released event: %+v", rel)
	}
}

func TestProbationByCooloffAndDoubling(t *testing.T) {
	q := newQEnv(t)
	for range 4 {
		q.turn(q.failBadPassGood("fp-x"))
	}
	if _, err := q.eng.ReconcileQuarantine(q.ctx); err != nil {
		t.Fatal(err)
	}
	cur := q.exp(q.bad).Quarantine
	if cur.ProbationDueAt == nil || cur.QuarantinedAt == nil || cur.ProbationDueAt.Sub(*cur.QuarantinedAt) != 6*time.Hour {
		t.Fatalf("first cool-off must be 6h: %+v", cur)
	}

	wantCool := []time.Duration{12 * time.Hour, 24 * time.Hour, 48 * time.Hour, 48 * time.Hour}
	for i, w := range wantCool {
		due := *q.exp(q.bad).Quarantine.ProbationDueAt
		q.clk.Set(due.Add(-time.Second))
		qrep, _ := q.eng.ReconcileQuarantine(q.ctx)
		if len(qrep.ProbationRuns) != 0 {
			t.Fatalf("round %d: probation started before cool-off", i)
		}
		q.clk.Set(due)
		rep, _ := q.eng.RefillContinuous(q.ctx)
		if len(rep.Quarantine.ProbationRuns) != 1 {
			t.Fatalf("round %d: probation should start at the cool-off, %+v", i, rep.Quarantine)
		}
		for _, qi := range rep.Enqueued {
			if qi.ExperimentID == q.bad {
				q.finish(qi, domain.RunFailed, "fp-x", "c1")
			} else {
				q.finish(qi, domain.RunPassed, "", "c1")
			}
		}
		rep, _ = q.eng.RefillContinuous(q.ctx)
		if len(rep.Quarantine.Requarantined) != 1 {
			t.Fatalf("round %d: same failure should re-quarantine: %+v", i, rep.Quarantine)
		}
		got := q.exp(q.bad).Quarantine
		if got.Count != i+2 || got.State != domain.QuarantineQuarantined {
			t.Fatalf("round %d: %+v", i, got)
		}
		if d := got.ProbationDueAt.Sub(*got.QuarantinedAt); d != w {
			t.Fatalf("round %d: cool-off %s, want %s", i, d, w)
		}
	}
	rq := events(t, q, q.bad, store.EventItemRequarantined)
	if len(rq) != len(wantCool) {
		t.Fatalf("want %d item.requarantined events, got %d", len(wantCool), len(rq))
	}
	if p := payload(t, rq[0]); p["fingerprint"] != "fp-x" || p["count"].(float64) != 2 {
		t.Fatalf("requarantined payload %+v", p)
	}
}

func TestProbationDifferentFailureStartsFreshStreak(t *testing.T) {
	q := newQEnv(t)
	for range 4 {
		q.turn(q.failBadPassGood("fp-x"))
	}
	q.setCommit("c2")
	// Probation turn fails differently.
	q.turn(q.failBadPassGood("fp-y"))
	if got := q.exp(q.bad).Quarantine.State.Normalized(); got != domain.QuarantineProbation {
		// turn() refilled (starting probation) and finished the run; the verdict lands next pass
		t.Fatalf("state after probation run = %s", got)
	}
	rep, _ := q.eng.ReconcileQuarantine(q.ctx)
	if len(rep.Released) != 1 {
		t.Fatalf("different failure should return the item to rotation: %+v", rep)
	}
	got := q.exp(q.bad).Quarantine
	if got.State.Normalized() != domain.QuarantineNone || got.Count != 0 {
		t.Fatalf("fresh streak expected, got %+v", got)
	}
	// The probation failure counts as the first of the new streak: two more
	// fp-y failures quarantine it with count 1 and the new fingerprint.
	for range 3 {
		q.turn(q.failBadPassGood("fp-y"))
	}
	got = q.exp(q.bad).Quarantine
	if got.State != domain.QuarantineQuarantined || got.Fingerprint != "fp-y" || got.Count != 1 {
		t.Fatalf("new streak should quarantine on fp-y with count 1, got %+v", got)
	}
}

func TestManualQuarantineAndRelease(t *testing.T) {
	q := newQEnv(t)
	slug := func(s string) domain.Slug { return domain.MustSlug(s) }
	if _, err := q.eng.QuarantineExperiment(q.ctx, slug("toy"), slug("bad"), "  "); err == nil {
		t.Fatal("empty reason must be rejected")
	}
	camp, _, err := q.eng.CreateCampaign(q.ctx, CreateCampaignOpts{
		Slug: domain.MustSlug("c1"), RepoSlug: slug("toy"), ExpSlug: slug("bad"), GoalType: domain.GoalContinuous,
	})
	if err != nil {
		t.Fatal(err)
	}
	exp, err := q.eng.QuarantineExperiment(q.ctx, slug("toy"), slug("bad"), "investigating")
	if err != nil {
		t.Fatal(err)
	}
	if exp.Quarantine.Reason != domain.QuarantineReasonManual || exp.Quarantine.Note != "investigating" || !exp.Enabled {
		t.Fatalf("manual quarantine: %+v", exp)
	}
	if _, err := q.eng.QuarantineExperiment(q.ctx, slug("toy"), slug("bad"), "again"); err == nil {
		t.Fatal("second quarantine must conflict")
	}
	if c, _ := q.eng.GetCampaign(q.ctx, camp.Slug); c.Status != domain.CampaignPaused {
		t.Fatalf("active campaign must be paused, got %s", c.Status)
	}
	// Manual quarantines have no automatic probation, even after a new commit
	// and past any cool-off.
	q.setCommit("c9")
	q.clk.Advance(100 * time.Hour)
	if rep, _ := q.eng.ReconcileQuarantine(q.ctx); len(rep.ProbationRuns) != 0 {
		t.Fatal("manual quarantine must not auto-probation")
	}
	// campaign resume works without `exp enable`: the item stays quarantined.
	if c, err := q.eng.ResumeCampaign(q.ctx, camp.Slug); err != nil || c.Status != domain.CampaignActive {
		t.Fatalf("resume: %v %+v", err, c)
	}
	rep, _ := q.eng.RefillContinuous(q.ctx)
	for _, qi := range rep.Enqueued {
		if qi.ExperimentID == q.bad {
			t.Fatal("quarantined item refilled through a resumed campaign")
		}
	}
	// Release clears it and records the actor.
	rel, err := q.eng.ReleaseExperiment(q.ctx, slug("toy"), slug("bad"), "cli:nick")
	if err != nil || rel.Quarantine.State.Normalized() != domain.QuarantineNone {
		t.Fatalf("release: %v %+v", err, rel.Quarantine)
	}
	if _, err := q.eng.ReleaseExperiment(q.ctx, slug("toy"), slug("bad"), "cli:nick"); err == nil {
		t.Fatal("releasing a free item must conflict")
	}
	ev := events(t, q, q.bad, store.EventItemReleased)
	if len(ev) != 1 || payload(t, ev[0])["actor"] != "cli:nick" {
		t.Fatalf("release event: %+v", ev)
	}
	rep, _ = q.eng.RefillContinuous(q.ctx)
	found := false
	for _, qi := range rep.Enqueued {
		found = found || qi.ExperimentID == q.bad
	}
	if !found {
		t.Fatal("released item should run again (campaign already resumed)")
	}
}

func TestQuarantineListAndGauges(t *testing.T) {
	q := newQEnv(t)
	if got, err := q.eng.ListQuarantined(q.ctx); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("empty list must be non-nil: %v %v", got, err)
	}
	for range 4 {
		q.turn(q.failBadPassGood("fp-x"))
	}
	got, _ := q.eng.ListQuarantined(q.ctx)
	if len(got) != 1 || got[0].ID != q.bad {
		t.Fatalf("list: %+v", got)
	}
	snap := q.eng.Snapshot().ToTelemetrySnapshot()
	vals := map[string]bool{}
	for _, g := range snap.Quarantine {
		vals[g.Experiment] = g.Quarantined
	}
	if !vals["bad"] || vals["good"] || len(vals) != 2 {
		t.Fatalf("gauges: %+v", snap.Quarantine)
	}
	if snap.PausedFailures != 1 {
		t.Fatalf("paused_failures=%d", snap.PausedFailures)
	}
}
