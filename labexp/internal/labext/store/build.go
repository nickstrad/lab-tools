package store

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/labext"
)

// Outcomes of Sync.
const (
	OutcomeBuilt      = "built"          // a new bundle was built and is current
	OutcomeUnchanged  = "unchanged"      // the head commit already has a bundle and is current
	OutcomeRepointed  = "repointed"      // the head's bundle existed; the pointer was moved to it
	OutcomeFailed     = "failed"         // the head commit failed to build; recorded, pointer unchanged
	OutcomeSkipFailed = "skipped-failed" // the head commit failed before; not retried
)

// SyncOptions tune one Sync.
type SyncOptions struct {
	RetryFailed bool // build a commit even though it failed before
}

// SyncResult reports what Sync did for one artifact.
type SyncResult struct {
	Name       string `json:"name"`
	Ref        string `json:"ref"`
	Commit     string `json:"commit"`
	Outcome    string `json:"outcome"`
	Digest     string `json:"digest,omitempty"`
	DurationMS int64  `json:"duration_ms,omitempty"`
	Log        string `json:"log,omitempty"` // relative to the store root
	Error      string `json:"error,omitempty"`
}

func (s *Store) env() []string {
	var env []string
	for _, e := range os.Environ() {
		if strings.HasPrefix(e, "GOFLAGS=") || strings.HasPrefix(e, "GOWORK=") ||
			strings.HasPrefix(e, "GIT_DIR=") || strings.HasPrefix(e, "GIT_WORK_TREE=") ||
			strings.HasPrefix(e, "GIT_TERMINAL_PROMPT=") || strings.HasPrefix(e, "GIT_ALLOW_PROTOCOL=") {
			continue
		}
		env = append(env, e)
	}
	return append(env, "GOFLAGS=-mod=readonly", "GOWORK=off", "GIT_TERMINAL_PROMPT=0",
		"GIT_ALLOW_PROTOCOL=file:http:https:ssh:git")
}

// command prepares an exec.Cmd that is killed with its whole process group on
// context cancellation.
func (s *Store) command(ctx context.Context, dir, prog string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, prog, args...)
	cmd.Dir = dir
	cmd.Env = s.env()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 5 * time.Second
	return cmd
}

func (s *Store) git(ctx context.Context, gitDir string, args ...string) (string, error) {
	full := args
	if gitDir != "" {
		full = append([]string{"--git-dir=" + gitDir}, args...)
	}
	cmd := s.command(ctx, "", s.opt.Git, full...)
	var out, errb strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(errb.String()))
	}
	return strings.TrimSpace(out.String()), nil
}

// ensureClone keeps the builder-owned bare clone of def's repo and fetches
// def.Source.Ref into refs/heads/<ref>. Only the pushed ref counts: this
// never looks at a working checkout.
func (s *Store) ensureClone(ctx context.Context, def labext.Definition) (string, error) {
	clone := s.clonePath(def.Name)
	if _, err := os.Stat(filepath.Join(clone, "HEAD")); err != nil {
		if err := os.MkdirAll(filepath.Dir(clone), 0o755); err != nil {
			return "", err
		}
		tmp := clone + ".partial"
		if err := os.RemoveAll(tmp); err != nil {
			return "", err
		}
		if _, err := s.git(ctx, "", "clone", "--bare", "--quiet", "--", def.Source.Repo, tmp); err != nil {
			_ = os.RemoveAll(tmp)
			return "", fmt.Errorf("clone %s: %w", def.Source.Repo, err)
		}
		if err := os.RemoveAll(clone); err != nil {
			return "", err
		}
		if err := os.Rename(tmp, clone); err != nil {
			return "", err
		}
	}
	if _, err := s.git(ctx, clone, "remote", "set-url", "origin", def.Source.Repo); err != nil {
		return "", err
	}
	ref := def.Source.Ref
	if _, err := s.git(ctx, clone, "fetch", "--prune", "--quiet", "origin", "+refs/heads/"+ref+":refs/heads/"+ref); err != nil {
		return "", fmt.Errorf("fetch %s@%s: %w", def.Source.Repo, ref, err)
	}
	return clone, nil
}

// Sync brings one artifact up to date with the pushed head of its ref. It
// returns an error only for problems that are not about a commit (lock,
// clone, fetch, filesystem). A commit that fails to build is recorded and
// reported as OutcomeFailed with a nil error.
func (s *Store) Sync(ctx context.Context, def labext.Definition, opt SyncOptions) (SyncResult, error) {
	res := SyncResult{Name: def.Name, Ref: def.Source.Ref}
	if err := def.Validate(); err != nil {
		return res, err
	}
	unlock, err := s.lock(nil)
	if err != nil {
		return res, err
	}
	defer unlock()
	if err := s.sweepTemp(def.Name); err != nil {
		return res, err
	}
	clone, err := s.ensureClone(ctx, def)
	if err != nil {
		return res, err
	}
	commit, err := s.git(ctx, clone, "rev-parse", "--verify", "--quiet", "refs/heads/"+def.Source.Ref+"^{commit}")
	if err != nil || !labext.ValidCommit(commit) {
		return res, fmt.Errorf("resolve %s@%s: no such pushed branch", def.Source.Repo, def.Source.Ref)
	}
	res.Commit = commit

	if b, err := s.Lookup(def.Name, commit); err == nil {
		res.Digest = b.Descriptor.Digest
		cur, cerr := s.Current(def.Name)
		if cerr == nil && cur.Commit == commit {
			res.Outcome = OutcomeUnchanged
			return res, nil
		}
		if err := s.writePointer(def.Name, b); err != nil {
			return res, fmt.Errorf("update pointer: %w", err)
		}
		res.Outcome = OutcomeRepointed
		return res, nil
	} else if !errors.Is(err, ErrNotFound) {
		return res, err
	}
	if !opt.RetryFailed {
		failed, err := s.failedBefore(def.Name, commit)
		if err != nil {
			return res, err
		}
		if failed {
			res.Outcome = OutcomeSkipFailed
			return res, nil
		}
	}
	rec, b, err := s.attempt(ctx, def, clone, commit, KindBuild, "")
	if err != nil {
		return res, err
	}
	res.DurationMS, res.Log, res.Digest, res.Error = rec.DurationMS, rec.Log, rec.Digest, rec.Error
	if rec.Status == StatusFailed {
		res.Outcome = OutcomeFailed
		return res, nil
	}
	if err := s.writePointer(def.Name, b); err != nil {
		return res, fmt.Errorf("update pointer: %w", err)
	}
	res.Outcome = OutcomeBuilt
	return res, nil
}

// Rebuild recreates the bundle of a collected commit from the builder's clone
// and the descriptor copy kept at build time. The new bundle must have the
// original digest, or it is discarded with an error wrapping
// labext.ErrDigestMismatch. The current pointer is not changed. It waits for
// the store lock until ctx ends. If the bundle exists it is returned as is.
func (s *Store) Rebuild(ctx context.Context, name, commit string) (Bundle, error) {
	if err := checkName(name); err != nil {
		return Bundle{}, err
	}
	if err := checkCommit(commit); err != nil {
		return Bundle{}, err
	}
	unlock, err := s.lock(func() bool {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(200 * time.Millisecond):
			return true
		}
	})
	if err != nil {
		return Bundle{}, err
	}
	defer unlock()
	if b, err := s.Lookup(name, commit); err == nil {
		return b, nil
	}
	data, err := os.ReadFile(s.descPath(name, commit))
	if errors.Is(err, os.ErrNotExist) {
		return Bundle{}, fmt.Errorf("%w: no descriptor record for %s@%s (it was never built here)", ErrNotFound, name, commit)
	}
	if err != nil {
		return Bundle{}, err
	}
	old, err := labext.DecodeDescriptor(data)
	if err != nil {
		return Bundle{}, fmt.Errorf("descriptor record %s@%s: %w", name, commit, err)
	}
	clone := s.clonePath(name)
	if _, err := s.git(ctx, clone, "cat-file", "-e", commit+"^{commit}"); err != nil {
		return Bundle{}, fmt.Errorf("%w: commit %s is not in the clone of %s", ErrNotFound, commit, name)
	}
	if err := s.sweepTemp(name); err != nil {
		return Bundle{}, err
	}
	rec, b, err := s.attempt(ctx, old.Definition(), clone, commit, KindRebuild, old.Digest)
	if err != nil {
		return Bundle{}, err
	}
	if rec.Status == StatusFailed {
		if strings.Contains(rec.Error, labext.ErrDigestMismatch.Error()) {
			return Bundle{}, fmt.Errorf("%w: %s", labext.ErrDigestMismatch, rec.Error)
		}
		return Bundle{}, fmt.Errorf("rebuild %s@%s failed: %s (log %s)", name, commit, rec.Error, rec.Log)
	}
	return b, nil
}

// sweepTemp removes scratch trees left by a crashed build. The caller holds
// the store lock, so none can belong to a live build.
func (s *Store) sweepTemp(name string) error {
	ents, err := os.ReadDir(s.artDir(name))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), ".tmp-") && e.IsDir() {
			if err := removeTree(filepath.Join(s.artDir(name), e.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

// attempt builds one commit, records the attempt and, on success, installs
// the bundle. A build failure is returned as a failed record, not an error.
// expectDigest, when set, must match the built digest.
func (s *Store) attempt(ctx context.Context, def labext.Definition, clone, commit, kind, expectDigest string) (BuildRecord, Bundle, error) {
	start := s.opt.Now().UTC()
	rec := BuildRecord{Kind: kind, Commit: commit, StartedAt: start}
	logRel := filepath.Join("artifacts", def.Name, "logs", fmt.Sprintf("%s-%s-%s.log", commit[:12], start.Format("20060102T150405Z"), kind))
	rec.Log = logRel
	logPath := filepath.Join(s.root, logRel)
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		return rec, Bundle{}, err
	}
	lf, err := os.Create(logPath)
	if err != nil {
		return rec, Bundle{}, err
	}
	fmt.Fprintf(lf, "== labext %s %s@%s commit %s at %s\n", kind, def.Name, def.Source.Ref, commit, start.Format(time.RFC3339))

	tmp, err := os.MkdirTemp(s.artDir(def.Name), ".tmp-"+commit[:12]+"-")
	if err != nil {
		_ = lf.Close()
		return rec, Bundle{}, err
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		_ = lf.Close()
		return rec, Bundle{}, err
	}
	desc, buildErr := s.produce(ctx, def, clone, commit, tmp, lf)
	if buildErr == nil && expectDigest != "" && desc.Digest != expectDigest {
		buildErr = fmt.Errorf("%w: rebuilt %s but the original was %s", labext.ErrDigestMismatch, desc.Digest, expectDigest)
	}
	var bundle Bundle
	if buildErr == nil {
		bundle, buildErr = s.install(def.Name, commit, tmp, desc)
	}
	rec.DurationMS = s.opt.Now().Sub(start).Milliseconds()
	if buildErr != nil {
		fmt.Fprintf(lf, "== FAILED: %v\n", buildErr)
		rec.Status, rec.Error = StatusFailed, firstLine(buildErr.Error())
		if err := removeTree(tmp); err != nil {
			fmt.Fprintf(lf, "== cleanup: %v\n", err)
		}
		if ctx.Err() != nil {
			// Cancelled (shutdown), not a property of the commit: do not record a failure.
			_ = lf.Close()
			return rec, Bundle{}, ctx.Err()
		}
	} else {
		fmt.Fprintf(lf, "== OK digest %s in %dms\n", desc.Digest, rec.DurationMS)
		rec.Status, rec.Digest = StatusOK, desc.Digest
	}
	if err := lf.Close(); err != nil {
		return rec, bundle, err
	}
	if rec.Status == StatusOK && kind == KindBuild {
		if err := s.keepDescriptor(def.Name, commit, bundle); err != nil {
			return rec, bundle, err
		}
	}
	if err := s.appendRecord(def.Name, rec); err != nil {
		return rec, bundle, fmt.Errorf("record build: %w", err)
	}
	return rec, bundle, nil
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 500 {
		s = s[:500]
	}
	return s
}

func (s *Store) keepDescriptor(name, commit string, b Bundle) error {
	data, err := b.Descriptor.Encode()
	if err != nil {
		return err
	}
	return writeFileAtomic(s.descPath(name, commit), data, 0o644)
}

// install moves a finished scratch tree into place as the bundle for commit.
func (s *Store) install(name, commit, tmp string, desc labext.Descriptor) (Bundle, error) {
	dst := s.bundleDir(name, commit)
	if _, err := os.Lstat(dst); err == nil {
		return Bundle{}, fmt.Errorf("bundle %s already exists", dst)
	}
	if err := os.Rename(tmp, dst); err != nil {
		return Bundle{}, fmt.Errorf("install bundle: %w", err)
	}
	if err := syncDir(s.artDir(name)); err != nil {
		return Bundle{}, err
	}
	return Bundle{Name: name, Commit: commit, Dir: dst, Descriptor: desc}, nil
}

// step runs one logged command in dir.
func (s *Store) step(ctx context.Context, lf io.Writer, dir string, timeout time.Duration, prog string, args ...string) error {
	fmt.Fprintf(lf, "== run: %s %s (in %s)\n", prog, strings.Join(args, " "), dir)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := s.command(ctx, dir, prog, args...)
	cmd.Stdout, cmd.Stderr = lf, lf
	if err := cmd.Run(); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("%s %s: timed out after %s", prog, args[0], timeout)
		}
		return fmt.Errorf("%s %s: %w", prog, args[0], err)
	}
	return nil
}

// produce exports commit into dir, runs the fixed recipe for the definition's
// form and leaves a complete, read-only bundle (with artifact.json) in dir.
func (s *Store) produce(ctx context.Context, def labext.Definition, clone, commit, dir string, lf io.Writer) (labext.Descriptor, error) {
	if def.Form != labext.FormSource {
		return labext.Descriptor{}, fmt.Errorf("%w: form %q", labext.ErrNotImplemented, def.Form)
	}
	// 1. export the commit
	fmt.Fprintf(lf, "== export: git archive %s\n", commit)
	arch := s.command(ctx, "", s.opt.Git, "--git-dir="+clone, "archive", "--format=tar", commit)
	arch.Stderr = lf
	pipe, err := arch.StdoutPipe()
	if err != nil {
		return labext.Descriptor{}, err
	}
	if err := arch.Start(); err != nil {
		return labext.Descriptor{}, fmt.Errorf("git archive: %w", err)
	}
	exErr := extractTar(pipe, dir)
	if exErr != nil {
		_, _ = io.Copy(io.Discard, pipe)
	}
	if err := arch.Wait(); err != nil && exErr == nil {
		exErr = fmt.Errorf("git archive: %w", err)
	}
	if exErr != nil {
		return labext.Descriptor{}, fmt.Errorf("export: %w", exErr)
	}
	exported, err := labext.TreeDigest(dir)
	if err != nil {
		return labext.Descriptor{}, err
	}
	// 2. the tree must compile and vet clean. -o /dev/null: a lone main
	// package would otherwise write its binary into the bundle.
	if err := s.step(ctx, lf, dir, s.opt.Timeout, s.opt.Go, "build", "-o", "/dev/null", "./..."); err != nil {
		return labext.Descriptor{}, err
	}
	if err := s.step(ctx, lf, dir, s.opt.Timeout, s.opt.Go, "vet", "./..."); err != nil {
		return labext.Descriptor{}, err
	}
	// 3. V3: pinned-seed files parse
	checked, err := labext.CheckSeeds(dir)
	if err != nil {
		return labext.Descriptor{}, fmt.Errorf("V3 pinned seeds: %w", err)
	}
	fmt.Fprintf(lf, "== V3 pinned seeds ok: %d file(s) %v\n", len(checked), checked)
	// 4. descriptor
	var ver strings.Builder
	cmd := s.command(ctx, dir, s.opt.Go, "env", "GOVERSION")
	cmd.Stdout, cmd.Stderr = &ver, lf
	if err := cmd.Run(); err != nil {
		return labext.Descriptor{}, fmt.Errorf("go env GOVERSION: %w", err)
	}
	digest, err := labext.TreeDigest(dir)
	if err != nil {
		return labext.Descriptor{}, err
	}
	if digest != exported {
		return labext.Descriptor{}, fmt.Errorf("the build recipe changed the exported tree (%s became %s)", exported, digest)
	}
	desc := labext.NewDescriptor(def, commit, labext.Built{
		At: s.opt.Now().UTC().Truncate(time.Microsecond), By: s.opt.By, Toolchain: strings.TrimSpace(ver.String()),
	}, digest)
	if err := desc.Validate(); err != nil {
		return labext.Descriptor{}, fmt.Errorf("V12: %w", err)
	}
	data, err := desc.Encode()
	if err != nil {
		return labext.Descriptor{}, err
	}
	if err := os.WriteFile(filepath.Join(dir, labext.DescriptorFile), data, 0o644); err != nil {
		return labext.Descriptor{}, err
	}
	// 5. V12: what was written validates and agrees with artifact.yaml
	written, err := os.ReadFile(filepath.Join(dir, labext.DescriptorFile))
	if err != nil {
		return labext.Descriptor{}, err
	}
	back, err := labext.DecodeDescriptor(written)
	if err != nil {
		return labext.Descriptor{}, fmt.Errorf("V12: %w", err)
	}
	if err := back.AgreesWith(def); err != nil {
		return labext.Descriptor{}, fmt.Errorf("V12: %w", err)
	}
	if back.Source.Commit != commit {
		return labext.Descriptor{}, fmt.Errorf("V12: descriptor commit %s is not %s", back.Source.Commit, commit)
	}
	if err := labext.VerifyDigest(dir); err != nil {
		return labext.Descriptor{}, fmt.Errorf("V12: %w", err)
	}
	fmt.Fprintf(lf, "== V12 descriptor ok\n")
	// 6. immutable
	if err := makeReadOnly(dir); err != nil {
		return labext.Descriptor{}, fmt.Errorf("make read-only: %w", err)
	}
	return back, nil
}
