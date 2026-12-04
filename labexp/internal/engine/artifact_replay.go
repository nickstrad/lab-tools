package engine

import (
	"context"
	"fmt"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
)

// replayPin decides which code a replay runs. An artifact-bound run replays
// at its recorded artifact commit (nil pin only with opts.Current or when the
// original run predates artifact recording). A checkout-bound run replays
// whatever is checked out, with a warning when HEAD is not the recorded commit.
func (e *Engine) replayPin(ctx context.Context, prev domain.Run, repo domain.Repo, opts ReplayOptions) (*artifactPin, error) {
	if repo.Artifact == "" {
		if prev.ArtifactCommit != "" {
			e.logger.Warn("replay: the original run used an artifact bundle but this repo is no longer artifact-bound; running the checkout",
				"run_id", prev.ID, "recorded_artifact_commit", prev.ArtifactCommit)
		} else if prev.GitCommit != "" {
			if head := e.currentCheckoutHead(ctx, repo); head != "" && head != prev.GitCommit {
				e.logger.Warn("replay: checkout HEAD differs from the commit the original run recorded; this replay is not exact",
					"run_id", prev.ID, "recorded_commit", prev.GitCommit, "head", head)
			}
		}
		return nil, nil
	}
	if prev.ArtifactCommit == "" {
		e.logger.Warn("replay: the original run did not record an artifact commit; running the current bundle",
			"run_id", prev.ID, "artifact", repo.Artifact)
		return nil, nil
	}
	if prev.ArtifactName != repo.Artifact {
		return nil, fmt.Errorf("%w: run %d used artifact %q, this repo is now bound to %q",
			ErrArtifactReplay, prev.ID, prev.ArtifactName, repo.Artifact)
	}
	if opts.Current {
		if cur := currentArtifactCommit(repo); cur != prev.ArtifactCommit {
			e.logger.Warn("replay --current: running the newest bundle, not the recorded commit",
				"run_id", prev.ID, "recorded_commit", prev.ArtifactCommit, "current_commit", cur)
		}
		return nil, nil
	}
	return &artifactPin{commit: prev.ArtifactCommit, digest: prev.ArtifactDigest}, nil
}

func (e *Engine) currentCheckoutHead(ctx context.Context, repo domain.Repo) string {
	e.mu.Lock()
	probe := e.commitProbe
	e.mu.Unlock()
	if probe == nil {
		probe = gitHead
	}
	return probe(ctx, repo.LocalPath)
}
