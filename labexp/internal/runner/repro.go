package runner

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
)

// Names of the reproduction files written beside result.json.
const (
	ReproFileName   = "REPRO.md"
	ContextFileName = "context.json"
	maxReproPaths   = 60
)

// ArtifactIdentity names the artifact a run executed from. It is absent until
// the artifact store lands (plan B12/B13).
type ArtifactIdentity struct {
	Name   string `json:"name,omitempty"`
	Commit string `json:"commit,omitempty"`
	Digest string `json:"digest,omitempty"`
	// Store is the labext store root the bundle lives in (set by the engine).
	Store string `json:"store,omitempty"`
}

// FailedSeedRepro is a failing seed with the labexp command that reruns it.
type FailedSeedRepro struct {
	domain.FailedSeed
	LabexpReplay string `json:"labexp_replay"`
}

// ReproContext is context.json: everything REPRO.md says, as structured data.
// The optional fields are absent when unknown; later items fill them.
type ReproContext struct {
	SchemaVersion string                 `json:"schema_version"`
	RunID         int64                  `json:"run_id"`
	Experiment    string                 `json:"experiment"`
	Backend       domain.Backend         `json:"backend,omitempty"`
	Status        domain.RunStatus       `json:"status"`
	FailureClass  domain.FailureClass    `json:"failure_class,omitempty"`
	Fingerprint   string                 `json:"failure_fingerprint,omitempty"`
	ExitCode      *int                   `json:"exit_code,omitempty"`
	Signal        string                 `json:"signal,omitempty"`
	GitCommit     string                 `json:"git_commit,omitempty"`
	Toolchain     string                 `json:"toolchain,omitempty"`
	Argv          []string               `json:"argv,omitempty"`
	SeedBase      *int64                 `json:"seed_base,omitempty"`
	SeedCount     *int64                 `json:"seed_count,omitempty"`
	ReplayCmd     string                 `json:"replay_cmd,omitempty"`
	ReplayAll     string                 `json:"labexp_replay_chunk"`
	FailedSeeds   []FailedSeedRepro      `json:"failed_seeds"`
	Assertions    *domain.AssertionsSpec `json:"assertions,omitempty"`
	Paths         []string               `json:"paths_of_interest"`
	FailureLines  []string               `json:"failure_lines"`
	Error         string                 `json:"error,omitempty"`
	StartedAt     string                 `json:"started_at,omitempty"`
	FinishedAt    string                 `json:"finished_at,omitempty"`

	// Optional, filled by later items; omitted while unknown.
	Artifact *ArtifactIdentity `json:"artifact,omitempty"` // B12/B13: name, commit, digest
	// DB and ArtifactRoot name the labexp store this run belongs to, so the
	// replay commands below cannot hit a different (e.g. the live) store.
	DB           string `json:"db,omitempty"`
	ArtifactRoot string `json:"artifact_root,omitempty"`
	// HarnessDir is where the raw harness commands run: the recorded
	// bundle (plus the command's workDir) for artifact-bound items.
	HarnessDir    string `json:"harness_dir,omitempty"`
	Cycle         *int64 `json:"cycle,omitempty"`          // B3: cycle number
	AssertionsOn  *bool  `json:"assertions_on,omitempty"`  // B4: assertions on or off; absent when unknown
	LabexpVersion string `json:"labexp_version,omitempty"` // B7

	AssertionsMode domain.AssertionMode `json:"assertions_mode,omitempty"` // B4: declared mode
}

// NewReproContext builds the context for one non-passing run. artifactDir is
// scanned for files worth opening; failureLines are the first failure lines.
func NewReproContext(run domain.Run, experiment string, spec domain.ExperimentSpec, failedSeeds []domain.FailedSeed, failureLines []string) ReproContext {
	c := ReproContext{
		SchemaVersion: EvidenceSchemaVersion,
		RunID:         run.ID,
		Experiment:    experiment,
		Backend:       run.Backend,
		Status:        run.Status,
		FailureClass:  run.FailureClass,
		Fingerprint:   run.FailureFingerprint,
		ExitCode:      run.ExitCode,
		Signal:        run.Signal,
		GitCommit:     run.GitCommit,
		Toolchain:     run.Toolchain,
		Argv:          slices.Clone(run.Argv),
		SeedBase:      run.SeedBase,
		SeedCount:     run.SeedCount,
		ReplayCmd:     run.ReplayCmd,
		ReplayAll:     fmt.Sprintf("labexp replay %d", run.ID),
		FailedSeeds:   []FailedSeedRepro{},
		FailureLines:  failureLines,
		Paths:         reproPaths(run.ArtifactDir),
		StartedAt:     domain.FormatTime(run.StartedAt),
	}
	if c.FailureLines == nil {
		c.FailureLines = []string{}
	}
	if run.FinishedAt != nil {
		c.FinishedAt = domain.FormatTime(*run.FinishedAt)
	}
	if spec.Interface != nil {
		c.Assertions = spec.Interface.Assertions
	}
	c.AssertionsMode, c.AssertionsOn = run.AssertionsMode, run.AssertionsOn
	// Run identity from B13/B7 and the rotation turn from B3 (filled in the
	// Stage 1 final pass; the run row is the source of truth).
	if run.ArtifactName != "" {
		c.Artifact = &ArtifactIdentity{Name: run.ArtifactName, Commit: run.ArtifactCommit, Digest: run.ArtifactDigest}
	}
	if run.Cycle > 0 {
		cy := run.Cycle
		c.Cycle = &cy
	}
	c.LabexpVersion = run.LabexpVersion
	for _, seed := range failedSeeds {
		c.FailedSeeds = append(c.FailedSeeds, FailedSeedRepro{
			FailedSeed:   seed,
			LabexpReplay: fmt.Sprintf("labexp replay --seed %d %d", seed.Seed, run.ID),
		})
	}
	return c
}

// reproPaths lists the files in a run's artifact dir worth opening: the
// evidence files, then exported files and event logs, bounded and sorted.
func reproPaths(dir string) []string {
	if dir == "" {
		return []string{}
	}
	out := []string{}
	for _, name := range []string{"manifest.json", "result.json", "stdout.log", "stderr.log", "summary.json"} {
		if fi, err := os.Stat(filepath.Join(dir, name)); err == nil && fi.Mode().IsRegular() {
			out = append(out, name)
		}
	}
	var rest []string
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || len(rest) >= maxReproPaths {
			return nil
		}
		rel, rerr := filepath.Rel(dir, p)
		if rerr != nil || !strings.ContainsRune(rel, filepath.Separator) {
			return nil // top-level files were handled above
		}
		rest = append(rest, filepath.ToSlash(rel))
		return nil
	})
	slices.Sort(rest)
	return append(out, rest...)
}

// WriteRepro writes REPRO.md and context.json atomically into dir.
func WriteRepro(dir string, c ReproContext) error {
	if dir == "" {
		return fmt.Errorf("write repro: empty artifact dir")
	}
	if err := WriteAtomicJSON(filepath.Join(dir, ContextFileName), c); err != nil {
		return err
	}
	return WriteAtomicFile(filepath.Join(dir, ReproFileName), []byte(RenderRepro(c)))
}

// RenderRepro renders REPRO.md.
func RenderRepro(c ReproContext) string {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }

	line("# Reproduce run %d", c.RunID)
	line("")
	line("- Experiment: `%s`", c.Experiment)
	class := string(c.FailureClass)
	if class == "" {
		class = "none"
	}
	line("- Status / class: `%s` / `%s`", c.Status, class)
	if c.Fingerprint != "" {
		line("- Fingerprint: `%s`", c.Fingerprint)
	}
	if c.GitCommit != "" {
		line("- Commit: `%s`", c.GitCommit)
	}
	if c.Toolchain != "" {
		line("- Toolchain: `%s`", c.Toolchain)
	}
	if c.Artifact != nil {
		line("- Artifact: `%s` commit `%s` digest `%s`", c.Artifact.Name, c.Artifact.Commit, c.Artifact.Digest)
		if c.Artifact.Store != "" {
			line("- Artifact store: `%s` (bundle `%s/artifacts/%s/%s/`; `labext show %s@%s --store %s`)",
				c.Artifact.Store, c.Artifact.Store, c.Artifact.Name, c.Artifact.Commit, c.Artifact.Name, c.Artifact.Commit, c.Artifact.Store)
		}
	}
	if c.Cycle != nil {
		line("- Rotation cycle: %d", *c.Cycle)
	}
	if c.LabexpVersion != "" {
		line("- labexp: `%s`", c.LabexpVersion)
	}
	if c.ExitCode != nil {
		line("- Exit code: %d", *c.ExitCode)
	}
	if c.Signal != "" {
		line("- Signal: %s", c.Signal)
	}
	if c.SeedBase != nil && c.SeedCount != nil {
		line("- Chunk seeds: %d..%d (%d seeds)", *c.SeedBase, *c.SeedBase+*c.SeedCount-1, *c.SeedCount)
	} else {
		line("- Chunk seeds: none (seedless run)")
	}
	line("- Started / finished: %s / %s", orDash(c.StartedAt), orDash(c.FinishedAt))
	if c.Error != "" {
		line("- Error: %s", c.Error)
	}
	line("- Assertions: %s", domain.DescribeAssertions(domain.AssertionsState{Mode: c.AssertionsMode, On: c.AssertionsOn}, c.Assertions))
	line("")

	line("## Replay")
	line("")
	if c.Artifact != nil {
		line("Replay runs the recorded artifact commit's bundle (rebuilt if it was collected), so it is exact; add `--current` to run the newest bundle instead.")
		line("")
	}
	if c.DB != "" {
		line("The labexp commands below carry this run's store (`LABEXP_DB`, `LABEXP_ARTIFACTS`).")
		line("")
	}
	if c.HarnessDir != "" {
		line("Run the raw harness commands from `%s` (the recorded source, read-only).", c.HarnessDir)
		line("")
	}
	line("Whole chunk, as recorded:")
	line("")
	line("```sh")
	line("%s", c.ReplayAll)
	line("```")
	line("")
	if len(c.FailedSeeds) == 0 {
		line("No failing seed was identified in the output.")
		if c.ReplayCmd != "" {
			line("")
			line("Harness reproduction command:")
			line("")
			line("```sh")
			line("%s", c.ReplayCmd)
			line("```")
		}
	} else {
		line("Failing seeds (%d):", len(c.FailedSeeds))
		for _, seed := range c.FailedSeeds {
			line("")
			label := strconv.FormatInt(seed.Seed, 10)
			if seed.Test != "" {
				label += "  (" + seed.Test + ")"
			}
			line("### seed %s", label)
			line("")
			line("```sh")
			line("%s", seed.LabexpReplay)
			line("```")
			if seed.ReplayCmd != "" || seed.Pin != "" {
				line("")
				line("Raw harness lines:")
				line("")
				line("```text")
				if seed.ReplayCmd != "" {
					line("REPLAY: %s", seed.ReplayCmd)
				}
				if seed.Pin != "" {
					line("PIN: %s", seed.Pin)
				}
				line("```")
			}
		}
	}
	line("")

	line("## Paths of interest")
	line("")
	if len(c.Paths) == 0 {
		line("(none)")
	}
	for _, p := range c.Paths {
		line("- `%s`", p)
	}
	line("")

	line("## First %d failure lines", len(c.FailureLines))
	line("")
	line("```text")
	for _, l := range c.FailureLines {
		line("%s", l)
	}
	line("```")
	return b.String()
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
