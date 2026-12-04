package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
)

func TestQuarantineSurvivesUpsertAndTransitionsAreGuarded(t *testing.T) {
	s, now := openTestStore(t)
	ctx := WithActor(context.Background(), "test")
	_, exp := seedRepoAndExp(t, s)

	if exp.Quarantine.State.Normalized() != domain.QuarantineNone || exp.Quarantine.Active() {
		t.Fatalf("a new experiment must start with no quarantine, got %+v", exp.Quarantine)
	}

	at := *now
	due := at.Add(6 * time.Hour)
	q := domain.Quarantine{
		State: domain.QuarantineQuarantined, Reason: domain.QuarantineReasonFingerprint, Fingerprint: "fp",
		QuarantinedAt: &at, ProbationDueAt: &due, SinceRunID: 7, FloorRunID: 7, Count: 2, Commit: "abc",
	}
	got, err := s.TransitionQuarantine(ctx, QuarantineTransition{
		ExperimentID: exp.ID, From: []domain.QuarantineState{domain.QuarantineNone}, To: q,
		EventType: EventItemQuarantined, Payload: map[string]any{"run_ids": []int64{5, 6, 7}},
	})
	if err != nil {
		t.Fatalf("TransitionQuarantine: %v", err)
	}
	if got.Quarantine.State != domain.QuarantineQuarantined || got.Quarantine.Count != 2 || got.Quarantine.Commit != "abc" ||
		got.Quarantine.ProbationDueAt == nil || !got.Quarantine.ProbationDueAt.Equal(due) {
		t.Fatalf("round trip lost fields: %+v", got.Quarantine)
	}

	// Re-applying a manifest (UpsertExperiment with Enabled=true) must not
	// touch the quarantine, and must not be needed to change `enabled` either.
	re := exp
	re.Enabled = true
	re.Quarantine = domain.Quarantine{} // what a manifest-built Experiment carries
	after, err := s.UpsertExperiment(ctx, re)
	if err != nil {
		t.Fatal(err)
	}
	if after.Quarantine.State != domain.QuarantineQuarantined || after.Quarantine.Fingerprint != "fp" || after.Quarantine.Count != 2 {
		t.Fatalf("upsert cleared the quarantine: %+v", after.Quarantine)
	}
	if err := s.SetExperimentEnabled(ctx, exp.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := s.SetExperimentEnabled(ctx, exp.ID, true); err != nil {
		t.Fatal(err)
	}
	cur, _ := s.GetExperimentByID(ctx, exp.ID)
	if cur.Quarantine.State != domain.QuarantineQuarantined {
		t.Fatalf("enable/disable cleared the quarantine: %+v", cur.Quarantine)
	}

	// A transition from the wrong state changes nothing and is ErrInvalidState.
	_, err = s.TransitionQuarantine(ctx, QuarantineTransition{
		ExperimentID: exp.ID, From: []domain.QuarantineState{domain.QuarantineNone}, To: q, EventType: EventItemQuarantined,
	})
	if !errors.Is(err, ErrInvalidState) {
		t.Fatalf("want ErrInvalidState, got %v", err)
	}
	// An invalid target is rejected before touching the row.
	if _, err := s.TransitionQuarantine(ctx, QuarantineTransition{
		ExperimentID: exp.ID, To: domain.Quarantine{State: domain.QuarantineQuarantined}, EventType: EventItemQuarantined,
	}); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("want ErrInvalid, got %v", err)
	}

	evs, err := s.ListEvents(ctx, EventFilter{EntityType: "experiment", EntityID: exp.ID, EventType: EventItemQuarantined})
	if err != nil || len(evs) != 1 {
		t.Fatalf("want exactly 1 quarantine event, got %d err=%v", len(evs), err)
	}
	rel, err := s.TransitionQuarantine(ctx, QuarantineTransition{
		ExperimentID: exp.ID, From: []domain.QuarantineState{domain.QuarantineQuarantined, domain.QuarantineProbation},
		To: domain.Quarantine{State: domain.QuarantineNone, FloorRunID: 9}, EventType: EventItemReleased,
	})
	if err != nil || rel.Quarantine.Active() || rel.Quarantine.FloorRunID != 9 || rel.Quarantine.Count != 0 {
		t.Fatalf("release: %+v err=%v", rel.Quarantine, err)
	}
}
