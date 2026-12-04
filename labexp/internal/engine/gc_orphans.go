package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/runner"
)

// orphanGrace is how old an unreferenced run directory must be before GC
// deletes it. Rows are created before directories, so a directory with no row
// is leftover from a deleted row or an aborted start, never an in-flight run.
const orphanGrace = 24 * time.Hour

var runDirName = regexp.MustCompile(`^([0-9]+)(-[A-Za-z0-9._-]+)?$`)

// sweepOrphanRunDirs deletes whole run directories under
// <ArtifactRoot>/<repo>/<experiment>/ that no run row owns. This is the only
// place GC removes a directory together with its result.json and
// manifest.json, and it is limited to directories the database does not know:
//
//   - exactly three levels below the artifact root, named <runid>[-suffix];
//   - no run row references the path and no run row has that id;
//   - not a symlink at any level (nothing is followed), older than 24 h;
//   - the path is re-checked to be inside the artifact root before removal.
func (e *Engine) sweepOrphanRunDirs(ctx context.Context, runs []domain.Run, now time.Time, dryRun bool, report *GCReport) error {
	known := make(map[string]bool, len(runs))
	ids := make(map[int64]bool, len(runs))
	for _, r := range runs {
		known[filepath.Clean(r.ArtifactDir)] = true
		ids[r.ID] = true
	}
	root := e.cfg.ArtifactRoot
	subdirs := func(dir string) []string {
		ents, err := os.ReadDir(dir)
		if err != nil {
			return nil
		}
		var out []string
		for _, ent := range ents {
			if ent.Type().IsDir() { // false for symlinks
				out = append(out, filepath.Join(dir, ent.Name()))
			}
		}
		return out
	}
	for _, repoDir := range subdirs(root) {
		for _, expDir := range subdirs(repoDir) {
			for _, dir := range subdirs(expDir) {
				if err := ctx.Err(); err != nil {
					return err
				}
				m := runDirName.FindStringSubmatch(filepath.Base(dir))
				if m == nil || known[filepath.Clean(dir)] || !isWithinDir(root, dir) {
					continue
				}
				if id, err := strconv.ParseInt(m[1], 10, 64); err != nil || ids[id] {
					continue
				}
				info, err := os.Lstat(dir)
				if err != nil || !info.IsDir() || now.Sub(info.ModTime()) < orphanGrace {
					continue
				}
				size, err := runner.DirSizeBytes(dir)
				if err != nil {
					return err
				}
				if !dryRun {
					if err := os.RemoveAll(dir); err != nil {
						return fmt.Errorf("gc remove orphan run dir %q: %w", dir, err)
					}
				}
				report.OrphanDirsRemoved++
				report.OrphanBytesFreed += size
				report.Actions = append(report.Actions, GCAction{
					ArtifactDir: dir, Action: "removed_orphan_dir", BytesFreed: size,
				})
			}
		}
	}
	return nil
}

// KeptArtifactCommits lists the "name@commit" artifact builds referenced by
// the newest run of every failure fingerprint. ok is false while the artifact
// columns (B13) do not exist.
func (e *Engine) KeptArtifactCommits(ctx context.Context) ([]string, bool, error) {
	return e.st.KeptArtifactCommits(ctx)
}
