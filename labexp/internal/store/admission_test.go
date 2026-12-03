package store

import (
	"errors"
	"testing"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
)

func TestForegroundLeaseExpiryAndRenewal(t *testing.T) {
	ctx := t.Context()
	s, now := openTestStore(t)
	_, exp := seedRepoAndExp(t, s)
	admission := Admission{Budget: domain.Budget{CPUMillis: 1000, MemoryMB: 512}, MaxRuns: 1}
	if err := s.AcquireForegroundLease(ctx, "first", exp.ID, time.Minute, admission); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(30 * time.Second)
	if err := s.RenewForegroundLease(ctx, "first", time.Minute); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(30 * time.Second)
	if err := s.AcquireForegroundLease(ctx, "second", exp.ID, time.Minute, admission); !errors.Is(err, ErrCapacity) {
		t.Fatalf("renewed lease must block acquisition: %v", err)
	}
	*now = now.Add(30 * time.Second)
	if err := s.AcquireForegroundLease(ctx, "second", exp.ID, time.Minute, admission); err != nil {
		t.Fatal(err)
	}
	if err := s.RenewForegroundLease(ctx, "first", time.Minute); !errors.Is(err, ErrLeaseConflict) {
		t.Fatalf("expired lease renewed: %v", err)
	}
}

func testExpireRunningLeaseAfterCancellation(t *testing.T, cancelItem bool) {
	t.Helper()
	ctx := t.Context()
	s, now := openTestStore(t)
	_, exp := seedRepoAndExp(t, s)
	camp, err := s.CreateCampaign(ctx, domain.Campaign{
		ExperimentID: exp.ID, Slug: domain.MustSlug("canceled-run"),
		GoalType: domain.GoalOnce, Status: domain.CampaignActive,
	})
	if err != nil {
		t.Fatal(err)
	}
	item, err := s.EnqueueItem(ctx, domain.QueueItem{
		CampaignID: &camp.ID, ExperimentID: exp.ID,
		EstCPUMillis: 100, EstMemMB: 32, EstDurationSec: 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	admission := Admission{Budget: domain.Budget{CPUMillis: 1000, MemoryMB: 512}, MaxRuns: 1}
	if _, err := s.AdmitQueueItem(ctx, item.ID, "worker", time.Minute, admission); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MarkQueueRunning(ctx, item.ID, "worker"); err != nil {
		t.Fatal(err)
	}
	pending := domain.Run{
		QueueItemID: &item.ID, CampaignID: &camp.ID, ExperimentID: exp.ID,
		Backend: domain.BackendLocal, ArtifactDir: t.TempDir(),
	}
	attempt, err := s.CreateQueuedExecution(ctx, pending, ReplayInputs{}, "worker")
	if err != nil {
		t.Fatal(err)
	}
	wantReleased := 1
	if cancelItem {
		if err := s.CancelQueueItem(ctx, item.ID); err != nil {
			t.Fatal(err)
		}
		if err := s.AcquireForegroundLease(ctx, "foreground", exp.ID, time.Minute, admission); !errors.Is(err, ErrCapacity) {
			t.Fatalf("canceled worker lost capacity before exiting: %v", err)
		}
		wantReleased = 0 // The queue row was canceled before the lease expired.
	} else if err := s.UpdateCampaignStatus(ctx, camp.ID, domain.CampaignCanceled); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(time.Minute)
	if released, err := s.ReleaseExpiredLeases(ctx, *now); err != nil || released != wantReleased {
		t.Fatalf("release = %d, %v", released, err)
	}
	item, err = s.GetQueueItem(ctx, item.ID)
	if err != nil || item.Status != domain.QueueCanceled {
		t.Fatalf("expired queue state = %s, %v", item.Status, err)
	}
	attempt, err = s.GetRun(ctx, attempt.ID)
	if err != nil || attempt.Status != domain.RunInfraError || attempt.FailureFingerprint != "queue_lease_expired" {
		t.Fatalf("expired attempt = %+v, %v", attempt, err)
	}
	if _, err := s.CreateQueuedExecution(ctx, pending, ReplayInputs{}, "worker"); !errors.Is(err, ErrLeaseConflict) {
		t.Fatalf("expired worker created another attempt: %v", err)
	}
}

func TestExpireRunningLeaseAfterCancellation(t *testing.T) {
	t.Run("campaign", func(t *testing.T) { testExpireRunningLeaseAfterCancellation(t, false) })
	t.Run("queue item", func(t *testing.T) { testExpireRunningLeaseAfterCancellation(t, true) })
}
