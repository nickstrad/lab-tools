package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
)

func finishWith(t *testing.T, s *Store, exp domain.Experiment, commit, fp string, class domain.FailureClass, status domain.RunStatus, seeds []domain.FailedSeed) domain.Run {
	t.Helper()
	ctx := WithActor(context.Background(), "test-actor")
	run, err := s.CreateRun(ctx, domain.Run{
		ExperimentID: exp.ID, Backend: domain.BackendLocal, Argv: []string{"x"},
		ArtifactDir: t.TempDir(), StartedAt: s.now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	out, err := s.FinishRun(ctx, RunFinishUpdate{
		RunID: run.ID, Status: status, GitCommit: commit, FailureFingerprint: fp, FailureClass: class,
		FailedSeeds: seeds, SeedsFailed: int64(len(seeds)),
	}, domain.RunResource{WallMS: 1})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestFailureClassAndFailedSeedsRoundTrip(t *testing.T) {
	s, _ := openTestStore(t)
	_, exp := seedRepoAndExp(t, s)
	ctx := context.Background()

	seeds := []domain.FailedSeed{
		{Seed: 17, Test: "T/seed=17", ReplayCmd: "go test -seed=17", Pin: "echo '17 T'"},
		{Seed: 10, Test: "T/seed=10", ReplayCmd: "go test -seed=10"},
	}
	run := finishWith(t, s, exp, "c1", "fp-a", domain.ClassTest, domain.RunFailed, seeds)
	got, err := s.GetRun(ctx, run.ID)
	if err != nil || got.FailureClass != domain.ClassTest {
		t.Fatalf("GetRun class = %q err=%v", got.FailureClass, err)
	}
	listed, err := s.ListRunFailedSeeds(ctx, run.ID)
	if err != nil || len(listed) != 2 || listed[0].Seed != 10 || listed[1].Seed != 17 || listed[1].Pin == "" {
		t.Fatalf("failed seeds = %+v err=%v", listed, err)
	}
	if none, err := s.ListRunFailedSeeds(ctx, run.ID+99); err != nil || none == nil || len(none) != 0 {
		t.Fatalf("unknown run must list [] not nil: %#v %v", none, err)
	}
}

func TestPassedRunCannotCarryFailureClass(t *testing.T) {
	s, _ := openTestStore(t)
	_, exp := seedRepoAndExp(t, s)
	ctx := context.Background()
	run, err := s.CreateRun(ctx, domain.Run{ExperimentID: exp.ID, Backend: domain.BackendLocal, Argv: []string{"x"}, ArtifactDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.FinishRun(ctx, RunFinishUpdate{RunID: run.ID, Status: domain.RunPassed, FailureClass: domain.ClassTest}, domain.RunResource{})
	if !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("want ErrInvalid, got %v", err)
	}
	_, err = s.FinishRun(ctx, RunFinishUpdate{RunID: run.ID, Status: domain.RunFailed, FailureClass: "bogus"}, domain.RunResource{})
	if !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("unknown class must be invalid, got %v", err)
	}
}

func TestListFingerprintsGroupsAndFiltersAndNotes(t *testing.T) {
	s, now := openTestStore(t)
	_, exp := seedRepoAndExp(t, s)
	ctx := WithActor(context.Background(), "triager")

	r1 := finishWith(t, s, exp, "c1", "fp-a", domain.ClassTest, domain.RunFailed, nil)
	*now = now.Add(time.Hour)
	finishWith(t, s, exp, "c2", "fp-a", domain.ClassTest, domain.RunFailed, nil)
	*now = now.Add(time.Hour)
	r3 := finishWith(t, s, exp, "c2", "fp-b", domain.ClassPanic, domain.RunFailed, nil)
	finishWith(t, s, exp, "", "", "", domain.RunPassed, nil) // passed runs never appear

	rows, err := s.ListFingerprints(ctx, FingerprintFilter{})
	if err != nil || len(rows) != 2 {
		t.Fatalf("rows = %+v err=%v", rows, err)
	}
	// Newest activity first: fp-b, then fp-a.
	if rows[0].Fingerprint != "fp-b" || rows[0].Class != "panic" || rows[0].Count != 1 || rows[0].FirstRunID != r3.ID {
		t.Fatalf("row0 = %+v", rows[0])
	}
	a := rows[1]
	if a.Fingerprint != "fp-a" || a.Count != 2 || a.DistinctCommits != 2 || a.FirstRunID != r1.ID || a.Experiment != "object-store/dst-e1-put-get" || a.NoteState != "" {
		t.Fatalf("row1 = %+v", a)
	}

	since, err := s.ListFingerprints(ctx, FingerprintFilter{Since: now.Add(-30 * time.Minute)})
	if err != nil || len(since) != 1 || since[0].Fingerprint != "fp-b" {
		t.Fatalf("since filter = %+v err=%v", since, err)
	}

	// Notes: unknown fingerprint is refused, fixed-in needs a ref, a note replaces the previous one.
	if _, err := s.SetFingerprintNote(ctx, domain.FingerprintNote{ExperimentID: exp.ID, Fingerprint: "nope", State: domain.NoteOpen}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown fingerprint: %v", err)
	}
	if _, err := s.SetFingerprintNote(ctx, domain.FingerprintNote{ExperimentID: exp.ID, Fingerprint: "fp-a", State: domain.NoteFixedIn}); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("fixed-in without ref: %v", err)
	}
	if _, err := s.SetFingerprintNote(ctx, domain.FingerprintNote{ExperimentID: exp.ID, Fingerprint: "fp-a", State: domain.NoteTriaging, Note: "looking"}); err != nil {
		t.Fatal(err)
	}
	n, err := s.SetFingerprintNote(ctx, domain.FingerprintNote{ExperimentID: exp.ID, Fingerprint: "fp-a", State: domain.NoteFixedIn, Ref: "abc123", Note: "fixed by pr 5"})
	if err != nil || n.Actor != "triager" || n.UpdatedAt == "" {
		t.Fatalf("note = %+v err=%v", n, err)
	}
	rows, _ = s.ListFingerprints(ctx, FingerprintFilter{ExperimentID: exp.ID})
	for _, r := range rows {
		if r.Fingerprint == "fp-a" && (r.NoteState != "fixed-in" || r.NoteRef != "abc123") {
			t.Fatalf("note not joined: %+v", r)
		}
	}
	if got, err := s.GetFingerprintNote(ctx, exp.ID, "fp-a"); err != nil || got.State != domain.NoteFixedIn {
		t.Fatalf("GetFingerprintNote = %+v err=%v", got, err)
	}
	if none, err := s.ListFingerprints(ctx, FingerprintFilter{ExperimentID: exp.ID + 99}); err != nil || none == nil || len(none) != 0 {
		t.Fatalf("empty list must be [] not nil: %#v %v", none, err)
	}
}

func TestLeaseExpiryRecordsInfraClass(t *testing.T) {
	s, _ := openTestStore(t)
	_, exp := seedRepoAndExp(t, s)
	ctx := context.Background()
	run := finishWith(t, s, exp, "c", "queue_lease_expired", domain.InfraClass("lease_expired"), domain.RunInfraError, nil)
	if run.FailureClass != domain.InfraClass("lease_expired") || !run.FailureClass.Valid() {
		t.Fatalf("class = %q", run.FailureClass)
	}
	_ = ctx
}
