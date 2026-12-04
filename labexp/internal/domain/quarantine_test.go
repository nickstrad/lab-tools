package domain

import (
	"math/rand/v2"
	"slices"
	"testing"
	"time"
)

// refTripModel is an independent reference implementation of the quarantine
// trip rule. It replays the history oldest-first as a streak state machine,
// the opposite direction to EvaluateQuarantineTrip (which scans newest-first),
// and reports whether the streak standing at the end of the history has
// reached k.
//
// Rules: canceled and non-terminal runs are invisible; a passed run (or a
// failed run without fingerprint) resets the streak; a run of another kind or
// fingerprint restarts the streak at length 1.
func refTripModel(oldestFirst []Run, k int) (reason QuarantineReason, fp string, ids []int64, tripped bool) {
	var streak []Run
	var cur struct {
		reason QuarantineReason
		fp     string
	}
	for _, r := range oldestFirst {
		if !r.Status.Terminal() || r.Status == RunCanceled {
			continue
		}
		var rr QuarantineReason
		var f string
		switch {
		case r.Status == RunFailed && r.FailureFingerprint != "":
			rr, f = QuarantineReasonFingerprint, r.FailureFingerprint
		case r.Status == RunInfraError:
			rr = QuarantineReasonInfra
		case r.Status == RunIncomplete:
			rr = QuarantineReasonTimeout
		default: // passed, failed without fingerprint
			streak = nil
			continue
		}
		if len(streak) > 0 && (rr != cur.reason || f != cur.fp) {
			streak = nil
		}
		cur.reason, cur.fp = rr, f
		streak = append(streak, r)
	}
	if len(streak) < k {
		return "", "", nil, false
	}
	tail := streak[len(streak)-k:]
	for i := len(tail) - 1; i >= 0; i-- {
		ids = append(ids, tail[i].ID)
	}
	return cur.reason, cur.fp, ids, true
}

func TestPropertyEvaluateQuarantineTripMatchesReference(t *testing.T) {
	rng := rand.New(rand.NewPCG(20261204, 51))
	statuses := []RunStatus{RunPassed, RunFailed, RunFailed, RunFailed, RunIncomplete, RunInfraError, RunInfraError, RunCanceled, RunRunning}
	fps := []string{"", "fp-a", "fp-a", "fp-b"}
	trips := 0
	for trial := range 4000 {
		k := 1 + rng.IntN(4)
		n := rng.IntN(14)
		oldest := make([]Run, 0, n)
		for i := range n {
			r := Run{ID: int64(i + 1), Status: statuses[rng.IntN(len(statuses))]}
			if r.Status == RunFailed || r.Status == RunInfraError {
				r.FailureFingerprint = fps[rng.IntN(len(fps))]
			}
			oldest = append(oldest, r)
		}
		newest := slices.Clone(oldest)
		slices.Reverse(newest)

		got, ok := EvaluateQuarantineTrip(newest, k)
		wantReason, wantFP, wantIDs, wantOK := refTripModel(oldest, k)
		if ok != wantOK {
			t.Fatalf("trial %d k=%d: tripped=%v want %v\nhistory(oldest first)=%v", trial, k, ok, wantOK, oldest)
		}
		if !ok {
			continue
		}
		trips++
		if got.Reason != wantReason || got.Fingerprint != wantFP || !slices.Equal(got.RunIDs, wantIDs) || got.NewestRunID != wantIDs[0] {
			t.Fatalf("trial %d k=%d: got %+v want reason=%s fp=%q ids=%v\nhistory(oldest first)=%v", trial, k, got, wantReason, wantFP, wantIDs, oldest)
		}
	}
	if trips < 200 {
		t.Fatalf("generator too weak: only %d trips in 4000 trials", trips)
	}
}

func TestEvaluateQuarantineTripCases(t *testing.T) {
	mk := func(status RunStatus, fp string, id int64) Run {
		return Run{ID: id, Status: status, FailureFingerprint: fp}
	}
	cases := []struct {
		name   string
		newest []Run
		want   QuarantineReason
	}{
		{"three same fingerprint", []Run{mk(RunFailed, "x", 3), mk(RunFailed, "x", 2), mk(RunFailed, "x", 1)}, QuarantineReasonFingerprint},
		{"two only", []Run{mk(RunFailed, "x", 2), mk(RunFailed, "x", 1)}, ""},
		{"different fingerprint", []Run{mk(RunFailed, "x", 3), mk(RunFailed, "y", 2), mk(RunFailed, "x", 1)}, ""},
		{"empty fingerprint never trips", []Run{mk(RunFailed, "", 3), mk(RunFailed, "", 2), mk(RunFailed, "", 1)}, ""},
		{"infra any fingerprint", []Run{mk(RunInfraError, "a", 3), mk(RunInfraError, "", 2), mk(RunInfraError, "b", 1)}, QuarantineReasonInfra},
		{"timeouts", []Run{mk(RunIncomplete, "", 3), mk(RunIncomplete, "", 2), mk(RunIncomplete, "", 1)}, QuarantineReasonTimeout},
		{"mixed kinds", []Run{mk(RunIncomplete, "", 3), mk(RunInfraError, "", 2), mk(RunIncomplete, "", 1)}, ""},
		{"canceled skipped", []Run{mk(RunCanceled, "", 5), mk(RunFailed, "x", 4), mk(RunCanceled, "", 3), mk(RunFailed, "x", 2), mk(RunFailed, "x", 1)}, QuarantineReasonFingerprint},
		{"running skipped", []Run{mk(RunRunning, "", 4), mk(RunFailed, "x", 3), mk(RunFailed, "x", 2), mk(RunFailed, "x", 1)}, QuarantineReasonFingerprint},
		{"pass resets", []Run{mk(RunFailed, "x", 4), mk(RunPassed, "", 3), mk(RunFailed, "x", 2), mk(RunFailed, "x", 1)}, ""},
		{"older history ignored", []Run{mk(RunFailed, "x", 4), mk(RunFailed, "x", 3), mk(RunFailed, "x", 2), mk(RunPassed, "", 1)}, QuarantineReasonFingerprint},
	}
	for _, c := range cases {
		got, ok := EvaluateQuarantineTrip(c.newest, 3)
		if (c.want != "") != ok || got.Reason != c.want {
			t.Errorf("%s: got (%+v, %v), want reason %q", c.name, got, ok, c.want)
		}
	}
	if _, ok := EvaluateQuarantineTrip([]Run{mk(RunFailed, "x", 1)}, 0); ok {
		t.Error("k=0 must never trip")
	}
}

func TestQuarantineCooloff(t *testing.T) {
	want := []time.Duration{6 * time.Hour, 12 * time.Hour, 24 * time.Hour, 48 * time.Hour, 48 * time.Hour, 48 * time.Hour}
	for i, w := range want {
		if got := QuarantineCooloff(i + 1); got != w {
			t.Errorf("count %d: got %s want %s", i+1, got, w)
		}
	}
	if QuarantineCooloff(0) != 6*time.Hour || QuarantineCooloff(1000) != 48*time.Hour {
		t.Error("cooloff must clamp to [6h, 48h]")
	}
}

func TestProbationVerdict(t *testing.T) {
	r := func(s RunStatus, fp string) Run { return Run{ID: 1, Status: s, FailureFingerprint: fp} }
	cases := []struct {
		reason QuarantineReason
		fp     string
		run    Run
		want   ProbationOutcome
	}{
		{QuarantineReasonFingerprint, "x", r(RunPassed, ""), ProbationPassed},
		{QuarantineReasonFingerprint, "x", r(RunFailed, "x"), ProbationRequarantine},
		{QuarantineReasonFingerprint, "x", r(RunFailed, "y"), ProbationFreshStreak},
		{QuarantineReasonFingerprint, "x", r(RunFailed, ""), ProbationFreshStreak},
		{QuarantineReasonFingerprint, "x", r(RunIncomplete, ""), ProbationFreshStreak},
		{QuarantineReasonInfra, "", r(RunInfraError, "anything"), ProbationRequarantine},
		{QuarantineReasonInfra, "", r(RunFailed, "x"), ProbationFreshStreak},
		{QuarantineReasonTimeout, "", r(RunIncomplete, ""), ProbationRequarantine},
		{QuarantineReasonTimeout, "", r(RunCanceled, ""), ProbationPending},
		{QuarantineReasonTimeout, "", r(RunRunning, ""), ProbationPending},
	}
	for i, c := range cases {
		if got := ProbationVerdict(c.reason, c.fp, c.run); got != c.want {
			t.Errorf("case %d: got %s want %s", i, got, c.want)
		}
	}
}

func TestQuarantineValidate(t *testing.T) {
	if err := (Quarantine{}).Validate(); err != nil {
		t.Fatalf("zero value must be valid (none): %v", err)
	}
	bad := []Quarantine{
		{State: "bogus"},
		{State: QuarantineQuarantined, Count: 1},
		{State: QuarantineQuarantined, Reason: QuarantineReasonFingerprint, Count: 1},
		{State: QuarantineProbation, Reason: QuarantineReasonInfra, Count: 0},
	}
	for i, q := range bad {
		if q.Validate() == nil {
			t.Errorf("case %d: expected validation error for %+v", i, q)
		}
	}
	ok := Quarantine{State: QuarantineQuarantined, Reason: QuarantineReasonFingerprint, Fingerprint: "x", Count: 1}
	if err := ok.Validate(); err != nil || !ok.Active() {
		t.Fatalf("valid quarantine rejected: %v", err)
	}
}
