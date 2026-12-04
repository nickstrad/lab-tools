package engine

import (
	"context"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/store"
)

// ListFingerprints groups non-passing runs by experiment and fingerprint.
// A zero repoSlug lists every experiment.
func (e *Engine) ListFingerprints(ctx context.Context, repoSlug, expSlug domain.Slug, since time.Time) ([]store.FingerprintSummary, error) {
	filter := store.FingerprintFilter{Since: since}
	if repoSlug != (domain.Slug{}) {
		exp, err := e.st.GetExperiment(ctx, repoSlug, expSlug)
		if err != nil {
			return nil, err
		}
		filter.ExperimentID = exp.ID
	}
	return e.st.ListFingerprints(ctx, filter)
}

// NoteFingerprint records a triage state for a fingerprint of an experiment.
func (e *Engine) NoteFingerprint(ctx context.Context, repoSlug, expSlug domain.Slug, fingerprint string, state domain.NoteState, ref, note string) (domain.FingerprintNote, error) {
	exp, err := e.st.GetExperiment(ctx, repoSlug, expSlug)
	if err != nil {
		return domain.FingerprintNote{}, err
	}
	return e.st.SetFingerprintNote(ctx, domain.FingerprintNote{
		ExperimentID: exp.ID, Fingerprint: fingerprint, State: state, Ref: ref, Note: note,
	})
}

// RunFailedSeeds returns every failing seed recorded for a run.
func (e *Engine) RunFailedSeeds(ctx context.Context, runID int64) ([]domain.FailedSeed, error) {
	return e.st.ListRunFailedSeeds(ctx, runID)
}
