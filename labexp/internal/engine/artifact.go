package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/labext"
	labstore "github.com/nickstrad/lab-tools/labexp/internal/labext/store"
	"github.com/nickstrad/lab-tools/labexp/internal/runner"
	"github.com/nickstrad/lab-tools/labexp/internal/store"
	"github.com/nickstrad/lab-tools/labexp/internal/version"
)

// Artifact-bound items and run identity (plan B13, B7).
//
// A repo with repo.artifact set runs from the labext store: each run resolves
// the artifact's current pointer once, verifies the bundle's digest and runs
// with the bundle directory as the repo's working root. Every run, artifact or
// checkout, records the identity of the code and of the labexp build behind it.

// Failure fingerprints for a run refused before it started.
const (
	FingerprintArtifactMismatch = "infra/artifact_mismatch"
	FingerprintDirtyCheckout    = "infra/dirty_checkout"
)

// artifactUnavailableEvery rate-limits the artifact.unavailable event per repo.
const artifactUnavailableEvery = 10 * time.Minute

// ErrArtifactUnavailable is returned (and no run is created) when an
// artifact-bound item has no good bundle to run. The turn is skipped.
var ErrArtifactUnavailable = errors.New("artifact is not available")

// ErrArtifactReplay is returned when a replay cannot be made exact: the
// recorded commit's bundle is missing and cannot be rebuilt, or its digest
// differs from the recorded one.
var ErrArtifactReplay = errors.New("cannot replay at the recorded artifact commit")

// ReplayOptions tunes Replay.
type ReplayOptions struct {
	// Current replays artifact-bound runs against the newest bundle instead
	// of the recorded commit's bundle.
	Current bool
}

// artifactPin asks for one specific bundle instead of the current pointer.
type artifactPin struct {
	commit, digest string
}

// refusal is a run that is recorded as infra_error without executing.
type refusal struct {
	fingerprint string
	detail      string
}

// turn is what resolution decided for one run.
type turn struct {
	repo     domain.Repo // LocalPath is the bundle dir for artifact-bound repos
	identity runner.RunIdentity
	refusal  *refusal
}

func (t turn) applyTo(run *domain.Run) {
	id := t.identity
	run.ArtifactName, run.ArtifactCommit, run.ArtifactDigest = id.ArtifactName, id.ArtifactCommit, id.ArtifactDigest
	run.GitDirty, run.GitStatusDigest, run.LabexpVersion = id.GitDirty, id.GitStatusDigest, id.LabexpVersion
	if id.ArtifactCommit != "" {
		run.GitCommit = id.ArtifactCommit
	}
}

// artifactStoreRoot is the labext store a repo's artifact lives in: the
// repo's artifactStore, else $LABEXT_STORE, else ~/.local/share/labext.
func artifactStoreRoot(repo domain.Repo) string {
	if repo.ArtifactStore != "" {
		return repo.ArtifactStore
	}
	if v := os.Getenv("LABEXT_STORE"); v != "" {
		return v
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share", "labext")
}

func openArtifactStore(repo domain.Repo) (*labstore.Store, error) {
	return labstore.Open(artifactStoreRoot(repo))
}

// resolveTurn resolves the code a run will execute and the identity to record.
// daemon is true for queue-dispatched runs. A nil pin means "the current
// bundle". It returns ErrArtifactUnavailable (wrapped) when an artifact-bound
// item has nothing to run; every other outcome is a turn, possibly refused.
func (e *Engine) resolveTurn(ctx context.Context, repo domain.Repo, daemon bool, pin *artifactPin) (turn, error) {
	t := turn{repo: repo, identity: runner.RunIdentity{LabexpVersion: version.String()}}
	if repo.Artifact != "" {
		return e.resolveArtifactTurn(ctx, t, pin)
	}
	if repo.LocalPath != "" {
		dirty, digest := gitStatusIdentity(ctx, repo.LocalPath)
		t.identity.GitDirty, t.identity.GitStatusDigest = dirty, digest
		if dirty {
			if daemon {
				t.refusal = &refusal{FingerprintDirtyCheckout, fmt.Sprintf(
					"checkout %s has uncommitted changes (git status digest %s); the daemon only runs clean checkouts", repo.LocalPath, digest)}
			} else {
				e.logger.Warn("running a dirty checkout: this run is not reproducible from its commit",
					"repo", repo.Slug.String(), "local_path", repo.LocalPath, "git_status_digest", digest)
			}
		}
	}
	return t, nil
}

func (e *Engine) resolveArtifactTurn(ctx context.Context, t turn, pin *artifactPin) (turn, error) {
	repo := t.repo
	st, err := openArtifactStore(repo)
	if err != nil {
		return t, fmt.Errorf("%w: %s: %w", ErrArtifactUnavailable, repo.Artifact, err)
	}
	var b labstore.Bundle
	switch {
	case pin == nil:
		b, err = st.Resolve(repo.Artifact)
		if err != nil {
			e.noteArtifactUnavailable(ctx, repo, err)
			return t, fmt.Errorf("%w: %s: %w", ErrArtifactUnavailable, repo.Artifact, err)
		}
	default:
		b, err = st.Lookup(repo.Artifact, pin.commit)
		if errors.Is(err, labstore.ErrNotFound) {
			e.logger.Info("recorded artifact bundle was collected; rebuilding it", "artifact", repo.Artifact, "commit", pin.commit)
			b, err = st.Rebuild(ctx, repo.Artifact, pin.commit)
		}
		if err != nil {
			return t, fmt.Errorf("%w: %s@%s: %w", ErrArtifactReplay, repo.Artifact, pin.commit, err)
		}
		if pin.digest != "" && b.Descriptor.Digest != pin.digest {
			return t, fmt.Errorf("%w: %s@%s has digest %s, the run recorded %s",
				ErrArtifactReplay, repo.Artifact, pin.commit, b.Descriptor.Digest, pin.digest)
		}
	}
	t.identity.ArtifactName = b.Name
	t.identity.ArtifactCommit = b.Commit
	t.identity.ArtifactDigest = b.Descriptor.Digest
	t.repo.LocalPath = b.Dir
	if err := labext.VerifyDigest(b.Dir); err != nil {
		t.refusal = &refusal{FingerprintArtifactMismatch, fmt.Sprintf("artifact %s@%s: %v", b.Name, b.Commit, err)}
	}
	return t, nil
}

// artifactAvailable reports whether a turn for exp could resolve its code now.
// Repos that are not artifact-bound are always available. When the artifact
// has no good bundle it writes a rate-limited artifact.unavailable event and
// reports false, so callers skip the turn instead of burning a run.
func (e *Engine) artifactAvailable(ctx context.Context, repo domain.Repo) bool {
	if repo.Artifact == "" {
		return true
	}
	st, err := openArtifactStore(repo)
	if err == nil {
		_, err = st.Resolve(repo.Artifact)
	}
	if err == nil {
		return true
	}
	e.noteArtifactUnavailable(ctx, repo, err)
	return false
}

// itemArtifactAvailable is artifactAvailable for an experiment's repo. A repo
// that cannot be read counts as available: the later steps report it.
func (e *Engine) itemArtifactAvailable(ctx context.Context, exp domain.Experiment) bool {
	repo, err := e.st.GetRepoByID(ctx, exp.RepoID)
	if err != nil {
		return true
	}
	return e.artifactAvailable(ctx, repo)
}

func (e *Engine) noteArtifactUnavailable(ctx context.Context, repo domain.Repo, cause error) {
	if ctx.Err() != nil || repo.ID <= 0 {
		return
	}
	recent, err := e.st.ListEvents(ctx, store.EventFilter{
		EntityType: "repo", EntityID: repo.ID, EventType: "artifact.unavailable",
		Since: e.now().Add(-artifactUnavailableEvery), Limit: 1,
	})
	if err == nil && len(recent) > 0 {
		return
	}
	rid := repo.ID
	if _, err := e.st.AppendEvent(ctx, domain.Event{
		EntityType: "repo",
		EntityID:   &rid,
		EventType:  "artifact.unavailable",
		PayloadJSON: domain.EncodePayload(map[string]any{
			"artifact": repo.Artifact,
			"store":    artifactStoreRoot(repo),
			"reason":   cause.Error(),
		}),
	}); err != nil && ctx.Err() == nil {
		e.logger.Warn("failed to append artifact.unavailable event", "err", err)
	}
	e.logger.Warn("artifact is not available; skipping its turns", "repo", repo.Slug.String(), "artifact", repo.Artifact, "err", cause)
}

// currentArtifactCommit is the commit of the artifact's current pointer, or "".
func currentArtifactCommit(repo domain.Repo) string {
	st, err := openArtifactStore(repo)
	if err != nil {
		return ""
	}
	p, err := st.Current(repo.Artifact)
	if err != nil {
		return ""
	}
	return p.Commit
}

// gitStatusIdentity reports whether the checkout at dir has uncommitted
// changes, and the sha256 of its `git status --porcelain` output. A directory
// that is not a git work tree is clean with an empty digest.
func gitStatusIdentity(ctx context.Context, dir string) (dirty bool, digest string) {
	if ctx.Err() != nil {
		return false, ""
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return false, ""
	}
	pctx, cancel := context.WithTimeout(ctx, gitSyncTimeout)
	defer cancel()
	cmd := exec.CommandContext(pctx, "git", "-C", dir, "status", "--porcelain")
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = io.Discard
	if cmd.Run() != nil {
		return false, ""
	}
	if strings.TrimSpace(out.String()) == "" {
		return false, ""
	}
	sum := sha256.Sum256(out.Bytes())
	return true, "sha256:" + hex.EncodeToString(sum[:])
}

// refuseRun records a run that was refused before it started: manifest.json
// and result.json are written like any run's, with status infra_error and the
// refusal as the fingerprint.
func refuseRun(req runner.Request, argv []string, r *refusal, started, finished time.Time) (runner.Result, error) {
	manifest := runner.ArtifactManifest{
		SchemaVersion: runner.EvidenceSchemaVersion,
		RunID:         req.RunID,
		RepoSlug:      req.Repo.Slug.String(),
		Experiment:    req.Experiment.Slug.String(),
		Kind:          req.Experiment.Kind,
		Backend:       req.Experiment.Backend,
		SeedMode:      req.Experiment.SeedMode,
		SeedBase:      req.SeedBase,
		SeedCount:     req.SeedCount,
		GitCommit:     req.Identity.ArtifactCommit,
		Argv:          argv,
		Spec:          req.Experiment.Spec.Clone(),
		StartedAt:     domain.FormatTime(started),
		RunIdentity:   req.Identity,
	}
	if err := runner.WriteAtomicJSON(filepath.Join(req.ArtifactDir, "manifest.json"), manifest); err != nil {
		return runner.Result{}, fmt.Errorf("write manifest.json: %w", err)
	}
	res := runner.Result{
		Status:       domain.RunInfraError,
		GitCommit:    req.Identity.ArtifactCommit,
		ResolvedArgv: argv,
		Parsed:       domain.ParseResult{FailureFingerprint: r.fingerprint, FailureClass: domain.FailureClass(r.fingerprint)},
		StartedAt:    started,
		FinishedAt:   finished,
	}
	err := runner.WriteAtomicJSON(filepath.Join(req.ArtifactDir, "result.json"), runner.ArtifactResult{
		SchemaVersion:      runner.EvidenceSchemaVersion,
		RunID:              req.RunID,
		Status:             res.Status,
		FailureFingerprint: r.fingerprint,
		FailureClass:       domain.FailureClass(r.fingerprint),
		StartedAt:          domain.FormatTime(started),
		FinishedAt:         domain.FormatTime(finished),
		Error:              r.detail,
		RunIdentity:        req.Identity,
	})
	if err != nil {
		return runner.Result{}, fmt.Errorf("write result.json: %w", err)
	}
	return res, nil
}
