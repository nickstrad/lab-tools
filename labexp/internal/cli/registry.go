package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"github.com/nickstrad/lab-tools/labexp/internal/engine"
	"github.com/nickstrad/lab-tools/labexp/internal/lint"
)

// labextDirFlag registers --labext-dir. The default is $LABEXT_DIR, else the
// labext folder of the lab-tools checkout.
func (c *command) labextDirFlag() *string {
	home, _ := os.UserHomeDir()
	def := setting("LABEXT_DIR", filepath.Join(home, "Software", "lab-tools", "labexp", "labext"))
	return c.flags.String("labext-dir", def, "labext directory holding queue.yaml (env LABEXT_DIR)")
}

func (c *command) prepareRegistrySync(args []string) (action, error) {
	dir := c.labextDirFlag()
	dry := c.flags.Bool("dry-run", false, "print the plan (add/update/disable/unchanged) without writing")
	if err := c.parse(args, 0, 0); err != nil {
		return nil, err
	}
	return func(ctx context.Context, e *engine.Engine) (any, error) {
		res, err := e.SyncRegistry(ctx, *dir, *dry)
		if err != nil {
			return nil, err
		}
		if c.json {
			return res, nil
		}
		return renderSync(res), nil
	}, nil
}

func renderSync(res engine.RegistrySyncResult) string {
	var b strings.Builder
	mode := "synced"
	if res.DryRun {
		mode = "dry run, nothing written"
	}
	fmt.Fprintf(&b, "registry sync from %s (%s)\n", res.LabextDir, mode)
	tw := tabwriter.NewWriter(&b, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ACTION\tITEM\tPOS\tENABLED\tNOTE")
	for _, a := range res.Actions {
		pos := "-"
		if a.QueuePosition != nil {
			pos = fmt.Sprint(*a.QueuePosition)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%t\t%s\n", a.Action, a.Item, pos, a.Enabled, a.Reason)
	}
	_ = tw.Flush()
	fmt.Fprintf(&b, "added %d, updated %d, disabled %d, unchanged %d, repos changed %d",
		res.Added, res.Updated, res.Disabled, res.Unchanged, res.ReposChanged)
	return b.String()
}

func (c *command) prepareLint(args []string) error {
	dir := c.labextDirFlag()
	strict := c.flags.Bool("strict", false, "warnings fail the lint too")
	if err := c.parse(args, 0, 1<<20); err != nil {
		return err
	}
	manifests := append([]string(nil), c.positions...)
	c.direct = func() (any, int) {
		var rep lint.Report
		if len(manifests) == 0 {
			rep = lint.Dir(*dir)
		} else {
			rep = lint.Manifests(manifests)
		}
		code := 0
		if rep.Failed(*strict) {
			code = 1
		}
		if c.json {
			return rep, code
		}
		return strings.TrimRight(lint.Text(rep), "\n"), code
	}
	return nil
}
