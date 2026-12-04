package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/engine"
	"github.com/nickstrad/lab-tools/labexp/internal/report"
)

// prepareReport wires `labexp report status|digest` (plan section 6.3). Both
// are read-only against the store and never need the daemon.
func (c *command) prepareReport(name string, args []string) (action, error) {
	home, _ := os.UserHomeDir()
	out := c.flags.String("out", setting("LABEXP_OPS_DIR", filepath.Join(home, "AI", "labexp-ops")), "directory for STATUS.md / DIGEST.md")
	storeRoot := c.flags.String("labext-store", setting("LABEXT_STORE", filepath.Join(home, ".local", "share", "labext")), "labext artifact store root")
	now := c.flags.String("now", "", "treat this RFC3339 time as now (test hook)")
	unit := c.flags.String("unit", "labexp-daemon", "systemd user unit whose is-active state is reported")
	day := new(string)
	if name == "report digest" {
		day = c.flags.String("day", "", "UTC day YYYY-MM-DD (default: the previous UTC day)")
	}
	if err := c.parse(args, 0, 0); err != nil {
		return nil, err
	}
	opts := report.Options{DBPath: c.db, ArtifactDir: c.artifacts, LabextStore: *storeRoot, OutDir: *out, Day: *day, Unit: *unit}
	if *now != "" {
		t, err := time.Parse(time.RFC3339, *now)
		if err != nil {
			return nil, fmt.Errorf("%w: --now must be RFC3339: %v", domain.ErrInvalid, err)
		}
		opts.Now = t.UTC()
	}
	if name == "report status" {
		return func(ctx context.Context, _ *engine.Engine) (any, error) {
			st, err := report.RunStatus(ctx, opts)
			if err != nil {
				return nil, err
			}
			if c.json {
				return st, nil
			}
			return fmt.Sprintf("wrote %s: %s", st.WrittenTo, st.TopLine), nil
		}, nil
	}
	return func(ctx context.Context, _ *engine.Engine) (any, error) {
		d, err := report.RunDigest(ctx, opts)
		if err != nil {
			return nil, err
		}
		if c.json {
			return d, nil
		}
		return fmt.Sprintf("wrote %s", strings.Join(d.WrittenTo, ", ")), nil
	}, nil
}

// writeKeepFile writes the artifact commits the newest run of every failure
// fingerprint still needs, one name@commit per line. Lines starting with # are
// notes. Without B13's columns the file holds only a note.
func writeKeepFile(ctx context.Context, e *engine.Engine, path string) error {
	refs, ok, err := e.KeptArtifactCommits(ctx)
	if err != nil {
		return err
	}
	var b strings.Builder
	switch {
	case !ok:
		b.WriteString("# runs.artifact_name/artifact_commit do not exist yet (B13 not applied): no artifact commits are referenced\n")
	case len(refs) == 0:
		b.WriteString("# no artifact-bound failure fingerprints: no artifact commits are referenced\n")
	}
	for _, r := range refs {
		b.WriteString(r + "\n")
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0o644); err != nil {
		return fmt.Errorf("write keep file: %w", err)
	}
	return os.Rename(tmp, path)
}
