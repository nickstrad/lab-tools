package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/store"
	"github.com/nickstrad/lab-tools/labexp/internal/telemetry"
)

// Quarantine (plan §5.4): a failing item leaves rotation without disabling it.
// The state lives in experiments.quarantine_* and is owned by this file; the
// manifest upsert and `exp enable|disable` never touch it. It ends only by
// `exp release` or by an automatic probation pass.

// ActorDaemon attributes automatic quarantine transitions in the events table.
const ActorDaemon = "labexp-daemon"

// quarantineRunWindow bounds how many runs one evaluation reads. A streak
// needs K terminal non-canceled runs; a window this wide cannot realistically
// be filled by canceled or running rows.
const quarantineRunWindow = 64

var (
	// ErrAlreadyQuarantined is returned by a manual quarantine of an item that
	// is already quarantined or on probation. Exit code 3.
	ErrAlreadyQuarantined = errors.New("experiment is already quarantined")
	// ErrNotQuarantined is returned by release of an item that is not
	// quarantined. Exit code 3.
	ErrNotQuarantined = errors.New("experiment is not quarantined")
)

// itemCommit returns the code commit an item's run executed. It is the single
// place that defines "the commit of an item's code" for quarantine purposes:
// the run's artifact commit for artifact-bound items, else the commit recorded
// on the run (runs.git_commit, the checkout's HEAD).
func itemCommit(run domain.Run) string {
	if run.ArtifactCommit != "" {
		return run.ArtifactCommit
	}
	return run.GitCommit
}

// currentItemCommit returns the commit an item would run on right now, or ""
// when it cannot be determined. Like itemCommit it is the one place that
// defines it: the store's current artifact commit for artifact-bound items,
// else the HEAD of the repo's local checkout, the same value the local runner
// records on a run.
func (e *Engine) currentItemCommit(ctx context.Context, exp domain.Experiment) string {
	repo, err := e.st.GetRepoByID(ctx, exp.RepoID)
	if err != nil {
		return ""
	}
	if repo.Artifact != "" {
		return currentArtifactCommit(repo)
	}
	e.mu.Lock()
	probe := e.commitProbe
	e.mu.Unlock()
	if probe == nil {
		probe = gitHead
	}
	return probe(ctx, repo.LocalPath)
}

// SetCommitProbe overrides how the engine reads the current commit of a
// repo's local checkout (intended for deterministic tests). nil restores the
// git-based default.
func (e *Engine) SetCommitProbe(fn func(ctx context.Context, localPath string) string) {
	e.mu.Lock()
	e.commitProbe = fn
	e.mu.Unlock()
}

func gitHead(ctx context.Context, localPath string) string {
	if strings.TrimSpace(localPath) == "" || ctx.Err() != nil {
		return ""
	}
	if info, err := os.Stat(localPath); err != nil || !info.IsDir() {
		return ""
	}
	pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(pctx, "git", "-C", localPath, "rev-parse", "HEAD")
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = io.Discard
	if cmd.Run() != nil {
		return ""
	}
	return strings.TrimSpace(out.String())
}

// QuarantineReport summarizes one reconcile pass.
type QuarantineReport struct {
	Quarantined   []int64 `json:"quarantined_experiment_ids"`
	ProbationRuns []int64 `json:"probation_experiment_ids"`
	Released      []int64 `json:"released_experiment_ids"`
	Requarantined []int64 `json:"requarantined_experiment_ids"`
}

func newQuarantineReport() QuarantineReport {
	return QuarantineReport{Quarantined: []int64{}, ProbationRuns: []int64{}, Released: []int64{}, Requarantined: []int64{}}
}

func (r QuarantineReport) changed() bool {
	return len(r.Quarantined)+len(r.ProbationRuns)+len(r.Released)+len(r.Requarantined) > 0
}

// ReconcileQuarantine applies the trip, probation and release rules to every
// experiment. It is cheap (one bounded run query per experiment) and
// idempotent; the daemon calls it at the start of every refill pass.
func (e *Engine) ReconcileQuarantine(ctx context.Context) (QuarantineReport, error) {
	rep := newQuarantineReport()
	ctx = store.WithActor(ctx, ActorDaemon)
	exps, err := e.st.ListExperiments(ctx, store.ExperimentFilter{})
	if err != nil {
		return rep, err
	}
	for _, exp := range exps {
		if err := ctx.Err(); err != nil {
			return rep, err
		}
		switch exp.Quarantine.State.Normalized() {
		case domain.QuarantineNone:
			if exp.Enabled {
				err = e.maybeTrip(ctx, exp, &rep)
			}
		case domain.QuarantineQuarantined:
			err = e.maybeStartProbation(ctx, exp, &rep)
		case domain.QuarantineProbation:
			err = e.maybeFinishProbation(ctx, exp, &rep)
		}
		if err != nil {
			if errors.Is(err, store.ErrInvalidState) {
				continue // a concurrent operator command won the race
			}
			return rep, fmt.Errorf("quarantine reconcile exp %d: %w", exp.ID, err)
		}
	}
	if rep.changed() {
		e.refreshCachedCounts(ctx)
	}
	return rep, nil
}

func (e *Engine) runsAfterFloor(ctx context.Context, exp domain.Experiment) ([]domain.Run, error) {
	return e.st.ListRuns(ctx, store.RunFilter{
		ExperimentID: exp.ID,
		AfterRunID:   exp.Quarantine.FloorRunID,
		Limit:        quarantineRunWindow,
	})
}

func (e *Engine) maybeTrip(ctx context.Context, exp domain.Experiment, rep *QuarantineReport) error {
	k := e.cfg.ConsecutiveFailureLimit
	if k <= 0 {
		return nil
	}
	runs, err := e.runsAfterFloor(ctx, exp)
	if err != nil {
		return err
	}
	v, ok := domain.EvaluateQuarantineTrip(runs, k)
	if !ok {
		return nil
	}
	var newest domain.Run
	for _, r := range runs {
		if r.ID == v.NewestRunID {
			newest = r
		}
	}
	now := e.now()
	due := now.Add(domain.QuarantineCooloff(1))
	q := domain.Quarantine{
		State: domain.QuarantineQuarantined, Reason: v.Reason, Fingerprint: v.Fingerprint,
		QuarantinedAt: &now, SinceRunID: v.NewestRunID, FloorRunID: v.NewestRunID,
		ProbationDueAt: &due, Count: 1, Commit: itemCommit(newest),
	}
	if _, err := e.st.TransitionQuarantine(ctx, store.QuarantineTransition{
		ExperimentID: exp.ID, From: []domain.QuarantineState{domain.QuarantineNone}, To: q,
		EventType: store.EventItemQuarantined,
		Payload: map[string]any{
			"reason": string(v.Reason), "fingerprint": v.Fingerprint, "run_ids": v.RunIDs,
			"commit": q.Commit, "count": 1, "probation_due_at": domain.FormatTime(due),
		},
	}); err != nil {
		return err
	}
	rep.Quarantined = append(rep.Quarantined, exp.ID)
	paused, canceled := e.applyQuarantineEffects(ctx, exp, true)
	e.logger.Warn("item quarantined",
		"experiment_id", exp.ID, "repo", exp.RepoSlug.String(), "experiment", exp.Slug.String(),
		"reason", string(v.Reason), "fingerprint", v.Fingerprint, "run_ids", v.RunIDs,
		"campaigns_paused", paused, "queue_items_canceled", canceled)
	return nil
}

// applyQuarantineEffects cancels the item's queued-but-not-started queue items
// (running work finishes) and, when pauseCampaigns is set, pauses its active
// campaigns. Failures are logged, not returned: the transition already
// happened and the next reconcile pass cancels leftovers again.
func (e *Engine) applyQuarantineEffects(ctx context.Context, exp domain.Experiment, pauseCampaigns bool) (paused, canceled int) {
	items, err := e.st.ListQueueItems(ctx, store.QueueFilter{ExperimentID: exp.ID, Status: domain.QueueQueued})
	if err != nil {
		e.logger.Warn("quarantine: list queued items failed", "experiment_id", exp.ID, "err", err)
	}
	for _, qi := range items {
		if err := e.st.CancelQueueItem(ctx, qi.ID); err != nil {
			if !errors.Is(err, store.ErrInvalidState) {
				e.logger.Warn("quarantine: cancel queue item failed", "queue_item_id", qi.ID, "err", err)
			}
			continue
		}
		canceled++
	}
	if pauseCampaigns {
		camps, err := e.st.ListCampaigns(ctx, store.CampaignFilter{ExperimentID: exp.ID, Status: domain.CampaignActive})
		if err != nil {
			e.logger.Warn("quarantine: list campaigns failed", "experiment_id", exp.ID, "err", err)
		}
		for _, c := range camps {
			if err := e.st.UpdateCampaignStatus(ctx, c.ID, domain.CampaignPaused); err != nil {
				e.logger.Warn("quarantine: pause campaign failed", "campaign_id", c.ID, "err", err)
				continue
			}
			paused++
		}
	}
	if canceled > 0 {
		e.refreshCachedCounts(ctx)
	}
	return paused, canceled
}

func (e *Engine) maybeStartProbation(ctx context.Context, exp domain.Experiment, rep *QuarantineReport) error {
	e.applyQuarantineEffects(ctx, exp, false)
	q := exp.Quarantine
	if q.Reason == domain.QuarantineReasonManual {
		return nil // only `exp release` ends a manual quarantine
	}
	trigger := ""
	if cur := e.currentItemCommit(ctx, exp); cur != "" && q.Commit != "" && cur != q.Commit {
		trigger = "new_commit"
	} else if q.ProbationDueAt != nil && !e.now().Before(*q.ProbationDueAt) {
		trigger = "cooloff"
	}
	if trigger == "" {
		return nil
	}
	floor, err := e.st.MaxRunID(ctx, exp.ID)
	if err != nil {
		return err
	}
	q.State = domain.QuarantineProbation
	q.FloorRunID = floor
	if _, err := e.st.TransitionQuarantine(ctx, store.QuarantineTransition{
		ExperimentID: exp.ID, From: []domain.QuarantineState{domain.QuarantineQuarantined}, To: q,
		EventType: store.EventItemProbationStarted,
		Payload: map[string]any{
			"trigger": trigger, "reason": string(q.Reason), "fingerprint": q.Fingerprint,
			"since_run_id": q.SinceRunID, "commit": q.Commit, "count": q.Count,
		},
	}); err != nil {
		return err
	}
	rep.ProbationRuns = append(rep.ProbationRuns, exp.ID)
	e.logger.Info("item probation started", "repo", exp.RepoSlug.String(), "experiment", exp.Slug.String(), "trigger", trigger)
	return nil
}

func (e *Engine) maybeFinishProbation(ctx context.Context, exp domain.Experiment, rep *QuarantineReport) error {
	q := exp.Quarantine
	runs, err := e.runsAfterFloor(ctx, exp)
	if err != nil {
		return err
	}
	// The probation turn is the oldest run after the floor that is a verdict.
	for i := len(runs) - 1; i >= 0; i-- {
		r := runs[i]
		outcome := domain.ProbationVerdict(q.Reason, q.Fingerprint, r)
		if outcome == domain.ProbationPending {
			continue
		}
		return e.applyProbationOutcome(ctx, exp, r, outcome, rep)
	}
	return nil
}

func (e *Engine) applyProbationOutcome(ctx context.Context, exp domain.Experiment, r domain.Run, outcome domain.ProbationOutcome, rep *QuarantineReport) error {
	q := exp.Quarantine
	from := []domain.QuarantineState{domain.QuarantineProbation}
	base := map[string]any{
		"run_id": r.ID, "run_ids": []int64{r.ID}, "run_status": string(r.Status),
		"reason": string(q.Reason), "fingerprint": q.Fingerprint,
	}
	switch outcome {
	case domain.ProbationPassed:
		base["why"] = "probation_passed"
		_, err := e.st.TransitionQuarantine(ctx, store.QuarantineTransition{
			ExperimentID: exp.ID, From: from, To: domain.Quarantine{State: domain.QuarantineNone, FloorRunID: r.ID},
			EventType: store.EventItemReleased, Payload: base,
		})
		if err == nil {
			rep.Released = append(rep.Released, exp.ID)
		}
		return err
	case domain.ProbationFreshStreak:
		// Different failure: not the same problem. Back to rotation; the
		// probation run (still above the floor) is the first run of a new streak.
		base["why"] = "probation_different_failure"
		base["new_fingerprint"] = r.FailureFingerprint
		_, err := e.st.TransitionQuarantine(ctx, store.QuarantineTransition{
			ExperimentID: exp.ID, From: from, To: domain.Quarantine{State: domain.QuarantineNone, FloorRunID: q.FloorRunID},
			EventType: store.EventItemReleased, Payload: base,
		})
		if err == nil {
			rep.Released = append(rep.Released, exp.ID)
		}
		return err
	case domain.ProbationRequarantine:
		now := e.now()
		q.State = domain.QuarantineQuarantined
		q.Count++
		q.QuarantinedAt = &now
		due := now.Add(domain.QuarantineCooloff(q.Count))
		q.ProbationDueAt = &due
		q.SinceRunID, q.FloorRunID, q.Commit = r.ID, r.ID, itemCommit(r)
		base["count"] = q.Count
		base["commit"] = q.Commit
		base["probation_due_at"] = domain.FormatTime(due)
		_, err := e.st.TransitionQuarantine(ctx, store.QuarantineTransition{
			ExperimentID: exp.ID, From: from, To: q, EventType: store.EventItemRequarantined, Payload: base,
		})
		if err == nil {
			rep.Requarantined = append(rep.Requarantined, exp.ID)
			e.logger.Warn("item re-quarantined", "repo", exp.RepoSlug.String(), "experiment", exp.Slug.String(), "count", q.Count)
		}
		return err
	}
	return nil
}

// probationTurnInFlight reports whether an item on probation already has a
// run in flight, so refill must not give it a second turn.
func (e *Engine) probationTurnInFlight(ctx context.Context, exp domain.Experiment) (bool, error) {
	runs, err := e.runsAfterFloor(ctx, exp)
	if err != nil {
		return false, err
	}
	for _, r := range runs {
		if !r.Status.Terminal() {
			return true, nil
		}
	}
	return false, nil
}

// ---- operator commands ----

// QuarantineExperiment quarantines an item by hand. A manual quarantine has
// no automatic probation: only ReleaseExperiment ends it.
func (e *Engine) QuarantineExperiment(ctx context.Context, repoSlug, expSlug domain.Slug, note string) (domain.Experiment, error) {
	note, err := domain.CleanLine("quarantine reason", note, domain.MaxLineLen)
	if err != nil {
		return domain.Experiment{}, err
	}
	if note == "" {
		return domain.Experiment{}, fmt.Errorf("%w: a reason is required", domain.ErrInvalid)
	}
	exp, err := e.st.GetExperiment(ctx, repoSlug, expSlug)
	if err != nil {
		return domain.Experiment{}, err
	}
	floor, err := e.st.MaxRunID(ctx, exp.ID)
	if err != nil {
		return domain.Experiment{}, err
	}
	now := e.now()
	updated, err := e.st.TransitionQuarantine(ctx, store.QuarantineTransition{
		ExperimentID: exp.ID, From: []domain.QuarantineState{domain.QuarantineNone},
		To: domain.Quarantine{
			State: domain.QuarantineQuarantined, Reason: domain.QuarantineReasonManual, Note: note,
			QuarantinedAt: &now, SinceRunID: floor, FloorRunID: floor, Count: 1,
		},
		EventType: store.EventItemQuarantined,
		Payload:   map[string]any{"reason": string(domain.QuarantineReasonManual), "note": note, "run_ids": []int64{}},
	})
	if errors.Is(err, store.ErrInvalidState) {
		return domain.Experiment{}, fmt.Errorf("%w: %s/%s", ErrAlreadyQuarantined, repoSlug, expSlug)
	}
	if err != nil {
		return domain.Experiment{}, err
	}
	e.applyQuarantineEffects(ctx, exp, true)
	e.refreshCachedCounts(ctx)
	return updated, nil
}

// ReleaseExperiment clears a quarantine (or probation) and records who did it.
// The run history before the release does not count toward a new streak.
func (e *Engine) ReleaseExperiment(ctx context.Context, repoSlug, expSlug domain.Slug, actor string) (domain.Experiment, error) {
	exp, err := e.st.GetExperiment(ctx, repoSlug, expSlug)
	if err != nil {
		return domain.Experiment{}, err
	}
	floor, err := e.st.MaxRunID(ctx, exp.ID)
	if err != nil {
		return domain.Experiment{}, err
	}
	q := exp.Quarantine
	updated, err := e.st.TransitionQuarantine(ctx, store.QuarantineTransition{
		ExperimentID: exp.ID,
		From:         []domain.QuarantineState{domain.QuarantineQuarantined, domain.QuarantineProbation},
		To:           domain.Quarantine{State: domain.QuarantineNone, FloorRunID: floor},
		EventType:    store.EventItemReleased,
		Payload: map[string]any{
			"why": "operator_release", "actor": actor, "reason": string(q.Reason), "fingerprint": q.Fingerprint,
			"run_ids": []int64{},
		},
	})
	if errors.Is(err, store.ErrInvalidState) {
		return domain.Experiment{}, fmt.Errorf("%w: %s/%s", ErrNotQuarantined, repoSlug, expSlug)
	}
	if err != nil {
		return domain.Experiment{}, err
	}
	e.refreshCachedCounts(ctx)
	return updated, nil
}

// ListQuarantined returns every experiment that is quarantined or on probation.
func (e *Engine) ListQuarantined(ctx context.Context) ([]domain.Experiment, error) {
	all, err := e.st.ListExperiments(ctx, store.ExperimentFilter{})
	if err != nil {
		return nil, err
	}
	out := []domain.Experiment{}
	for _, x := range all {
		if x.Quarantine.Active() {
			out = append(out, x)
		}
	}
	return out, nil
}

// quarantineGauges builds the per-item 0/1 samples for labexp_item_quarantined
// (1 while quarantined or on probation). Labels are repo and experiment slugs,
// both bounded by the registry size.
func quarantineGauges(exps []domain.Experiment) []telemetry.ItemQuarantine {
	out := make([]telemetry.ItemQuarantine, 0, len(exps))
	for _, x := range exps {
		out = append(out, telemetry.ItemQuarantine{
			Repo: x.RepoSlug.String(), Experiment: x.Slug.String(), Quarantined: x.Quarantine.Active(),
		})
	}
	return out
}
