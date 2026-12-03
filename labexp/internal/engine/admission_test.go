package engine

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/runner"
	"github.com/nickstrad/lab-tools/labexp/internal/store"
)

func TestCrossProcessAdmission(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	entered := make(chan struct{}, 2)
	resume := make(chan struct{})
	blocked := func(ctx context.Context, req runner.Request) (runner.Result, error) {
		entered <- struct{}{}
		select {
		case <-resume:
			return runner.Result{Status: domain.RunPassed}, nil
		case <-ctx.Done():
			return runner.Result{}, ctx.Err()
		}
	}
	first, st, _, _, _, clock := newTestHarness(t, blocked)
	peer, err := store.Open(ctx, st.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	peer.SetClock(clock.Now)
	cfg := first.Config()
	cfg.MaxConcurrentRuns = 1
	first.cfg.MaxConcurrentRuns = 1
	second, err := New(cfg, peer, map[domain.Backend]runner.Runner{
		domain.BackendLocal: newFakeRunner(domain.BackendLocal, blocked),
	}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	second.SetClock(clock.Now)
	m := sampleManifest("repo", t.TempDir())
	m.Experiments[0].Continuous.Enabled = false
	if _, err := first.ApplyManifest(ctx, m); err != nil {
		t.Fatal(err)
	}
	opts := RunNowOpts{RepoSlug: domain.MustSlug("repo"), ExpSlug: domain.MustSlug("dst-sweep")}

	firstCamp, _, err := first.CreateCampaign(ctx, CreateCampaignOpts{RepoSlug: opts.RepoSlug, ExpSlug: opts.ExpSlug, GoalType: domain.GoalOnce})
	if err != nil {
		t.Fatal(err)
	}
	secondCamp, items, err := second.CreateCampaign(ctx, CreateCampaignOpts{RepoSlug: opts.RepoSlug, ExpSlug: opts.ExpSlug, GoalType: domain.GoalOnce})
	if err != nil {
		t.Fatal(err)
	}
	if firstCamp.Slug == secondCamp.Slug {
		t.Fatalf("campaign slug collision: %s", firstCamp.Slug)
	}

	result := make(chan error, 1)
	go func() {
		_, _, err := first.RunNow(ctx, opts)
		result <- err
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("foreground run did not start")
	}
	if _, _, err := second.RunNow(ctx, opts); !errors.Is(err, ErrHostGuardBlocked) {
		t.Fatalf("concurrent foreground admission: %v", err)
	}
	var wg sync.WaitGroup
	second.pollOnce(ctx, ctx, &wg)
	item, err := peer.GetQueueItem(ctx, items[0].ID)
	if err != nil || item.Status != domain.QueueQueued {
		t.Fatalf("queue state during foreground run = %s, %v", item.Status, err)
	}
	resume <- struct{}{}
	if err := <-result; err != nil {
		t.Fatal(err)
	}

	second.pollOnce(ctx, ctx, &wg)
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("queued work failed to start after foreground released capacity")
	}
	if _, _, err := first.RunNow(ctx, opts); !errors.Is(err, ErrHostGuardBlocked) {
		t.Fatalf("foreground admission during queued work: %v", err)
	}
	resume <- struct{}{}
	wg.Wait()
}
