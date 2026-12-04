// Package cli implements the labext command: build, rebuild, list, show, gc.
// Exit codes: 0 ok, 1 runtime error, 2 usage error, 3 blocked (a build
// failed, or another labext process holds the store lock).
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/nickstrad/lab-tools/labexp/internal/labext"
	"github.com/nickstrad/lab-tools/labexp/internal/labext/store"
)

const usage = "usage: labext <build|rebuild|list|show|verify|gc> [flags] [arguments]"

type usageError struct{ msg string }

func (e usageError) Error() string { return e.msg }

type env struct {
	ctx    context.Context
	stdout io.Writer
	stderr io.Writer
}

// Run executes one invocation and returns the process exit code.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	e := env{ctx: ctx, stdout: stdout, stderr: stderr}
	if len(args) == 0 {
		fmt.Fprintln(stderr, "labext:", usage)
		return 2
	}
	cmd, rest := args[0], args[1:]
	var code int
	var err error
	switch cmd {
	case "build":
		code, err = e.build(rest)
	case "rebuild":
		code, err = e.rebuild(rest)
	case "list":
		code, err = e.list(rest)
	case "show":
		code, err = e.show(rest)
	case "verify":
		code, err = e.verify(rest)
	case "gc":
		code, err = e.gc(rest)
	case "-h", "--help", "help":
		fmt.Fprintln(stdout, usage)
		return 0
	default:
		fmt.Fprintf(stderr, "labext: unknown command %q\n%s\n", cmd, usage)
		return 2
	}
	if err != nil {
		var ue usageError
		switch {
		case errors.Is(err, flag.ErrHelp):
			return 0
		case errors.As(err, &ue):
			fmt.Fprintln(stderr, "labext:", err)
			return 2
		case errors.Is(err, store.ErrBusy):
			fmt.Fprintln(stderr, "labext:", err)
			return 3
		default:
			fmt.Fprintln(stderr, "labext:", err)
			return 1
		}
	}
	return code
}

func defaultStore() string {
	if v := os.Getenv("LABEXT_STORE"); v != "" {
		return v
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share", "labext")
}

func defaultLabextDir() string {
	if v := os.Getenv("LABEXT_DIR"); v != "" {
		return v
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Software", "lab-tools", "labexp", "labext")
}

func newFlags(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet("labext "+name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs
}

func parse(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return usageError{err.Error()}
	}
	return nil
}

func (e env) writeJSON(v any) error {
	enc := json.NewEncoder(e.stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func (e env) build(args []string) (int, error) {
	fs := newFlags("build", e.stderr)
	dir := fs.String("labext-dir", defaultLabextDir(), "folder holding one <artifact>/artifact.yaml per artifact")
	root := fs.String("store", defaultStore(), "artifact store root")
	all := fs.Bool("all", false, "build every artifact in --labext-dir")
	retry := fs.Bool("retry-failed", false, "build a commit again even though it failed before")
	asJSON := fs.Bool("json", false, "machine-readable output")
	if err := parse(fs, args); err != nil {
		return 0, err
	}
	names := fs.Args()
	if *all == (len(names) > 0) {
		return 0, usageError{"build needs --all or one or more artifact names, not both"}
	}
	if *all {
		var err error
		if names, err = labext.DiscoverNames(*dir); err != nil {
			return 0, err
		}
	}
	st, err := store.Open(*root)
	if err != nil {
		return 0, err
	}
	results := []store.SyncResult{}
	code := 0
	for _, name := range names {
		def, err := labext.LoadDefinition(*dir, name)
		if err != nil {
			results = append(results, store.SyncResult{Name: name, Outcome: "error", Error: err.Error()})
			code = max(code, 1)
			continue
		}
		res, err := st.Sync(e.ctx, def, store.SyncOptions{RetryFailed: *retry})
		if err != nil {
			if errors.Is(err, store.ErrBusy) {
				return 0, err
			}
			res.Outcome, res.Error = "error", err.Error()
			code = max(code, 1)
		} else if res.Outcome == store.OutcomeFailed {
			code = max(code, 3)
		}
		results = append(results, res)
		if e.ctx.Err() != nil {
			break
		}
	}
	if *asJSON {
		if err := e.writeJSON(results); err != nil {
			return 1, err
		}
	} else {
		for _, r := range results {
			c := r.Commit
			if len(c) > 12 {
				c = c[:12]
			}
			fmt.Fprintf(e.stdout, "%-14s %-15s %s", r.Name, r.Outcome, c)
			if r.Digest != "" {
				fmt.Fprintf(e.stdout, " %s", r.Digest)
			}
			if r.Error != "" {
				fmt.Fprintf(e.stdout, " error: %s", r.Error)
			}
			if r.Log != "" && r.Outcome == store.OutcomeFailed {
				fmt.Fprintf(e.stdout, " log: %s", filepath.Join(st.Root(), r.Log))
			}
			fmt.Fprintln(e.stdout)
		}
	}
	return code, nil
}

func splitRef(s string) (name, commit string) {
	name, commit, _ = strings.Cut(s, "@")
	return
}

func (e env) rebuild(args []string) (int, error) {
	fs := newFlags("rebuild", e.stderr)
	root := fs.String("store", defaultStore(), "artifact store root")
	asJSON := fs.Bool("json", false, "machine-readable output")
	if err := parse(fs, args); err != nil {
		return 0, err
	}
	if fs.NArg() != 1 || !strings.Contains(fs.Arg(0), "@") {
		return 0, usageError{"rebuild needs NAME@COMMIT (full commit)"}
	}
	name, commit := splitRef(fs.Arg(0))
	st, err := store.Open(*root)
	if err != nil {
		return 0, err
	}
	b, err := st.Rebuild(e.ctx, name, commit)
	if err != nil {
		return 0, err
	}
	if *asJSON {
		return 0, e.writeJSON(showView(st, b))
	}
	fmt.Fprintf(e.stdout, "%s@%s %s %s\n", b.Name, b.Commit, b.Descriptor.Digest, b.Dir)
	return 0, nil
}

type listRow struct {
	Name      string              `json:"name"`
	Current   *store.Pointer      `json:"current"`
	Bundles   int                 `json:"bundles"`
	LastBuild *store.BuildRecord  `json:"last_build"`
	Failed    []store.BuildRecord `json:"failed_commits"`
}

func (e env) list(args []string) (int, error) {
	fs := newFlags("list", e.stderr)
	root := fs.String("store", defaultStore(), "artifact store root")
	asJSON := fs.Bool("json", false, "machine-readable output")
	if err := parse(fs, args); err != nil {
		return 0, err
	}
	if fs.NArg() != 0 {
		return 0, usageError{"list takes no arguments"}
	}
	st, err := store.Open(*root)
	if err != nil {
		return 0, err
	}
	names, err := st.Names()
	if err != nil {
		return 0, err
	}
	rows := []listRow{}
	for _, n := range names {
		row := listRow{Name: n, Failed: []store.BuildRecord{}}
		if p, err := st.Current(n); err == nil {
			row.Current = &p
		}
		bs, err := st.List(n)
		if err != nil {
			return 0, err
		}
		row.Bundles = len(bs)
		recs, err := st.Builds(n)
		if err != nil {
			return 0, err
		}
		if len(recs) > 0 {
			last := recs[len(recs)-1]
			row.LastBuild = &last
		}
		have := map[string]bool{}
		for _, b := range bs {
			have[b.Commit] = true
		}
		latest := map[string]store.BuildRecord{}
		for _, r := range recs {
			if r.Kind == store.KindBuild {
				latest[r.Commit] = r
			}
		}
		for _, r := range recs {
			if l, ok := latest[r.Commit]; ok && l.Status == store.StatusFailed && !have[r.Commit] && r == l {
				row.Failed = append(row.Failed, r)
			}
		}
		rows = append(rows, row)
	}
	if *asJSON {
		return 0, e.writeJSON(rows)
	}
	if len(rows) == 0 {
		fmt.Fprintln(e.stdout, "no artifacts in", st.Root())
	}
	for _, r := range rows {
		cur := "-"
		if r.Current != nil {
			cur = r.Current.Commit[:12]
		}
		last := "-"
		if r.LastBuild != nil {
			last = r.LastBuild.Status + " " + r.LastBuild.Commit[:12]
		}
		fmt.Fprintf(e.stdout, "%-16s current %-12s bundles %-3d last build: %s, failed commits: %d\n", r.Name, cur, r.Bundles, last, len(r.Failed))
	}
	return 0, nil
}

type showDoc struct {
	Name       string              `json:"name"`
	Commit     string              `json:"commit"`
	Dir        string              `json:"dir"`
	Current    bool                `json:"current"`
	Descriptor labext.Descriptor   `json:"descriptor"`
	Builds     []store.BuildRecord `json:"builds"`
}

func showView(st *store.Store, b store.Bundle) showDoc {
	d := showDoc{Name: b.Name, Commit: b.Commit, Dir: b.Dir, Descriptor: b.Descriptor, Builds: []store.BuildRecord{}}
	if p, err := st.Current(b.Name); err == nil && p.Commit == b.Commit {
		d.Current = true
	}
	if recs, err := st.Builds(b.Name); err == nil {
		for _, r := range recs {
			if r.Commit == b.Commit {
				d.Builds = append(d.Builds, r)
			}
		}
	}
	return d
}

func (e env) show(args []string) (int, error) {
	fs := newFlags("show", e.stderr)
	root := fs.String("store", defaultStore(), "artifact store root")
	asJSON := fs.Bool("json", false, "machine-readable output")
	if err := parse(fs, args); err != nil {
		return 0, err
	}
	if fs.NArg() != 1 {
		return 0, usageError{"show needs NAME or NAME@COMMIT"}
	}
	name, commit := splitRef(fs.Arg(0))
	st, err := store.Open(*root)
	if err != nil {
		return 0, err
	}
	var b store.Bundle
	if commit == "" {
		b, err = st.Resolve(name)
	} else {
		var full string
		if full, err = st.ExpandCommit(name, commit); err == nil {
			b, err = st.Lookup(name, full)
		}
	}
	if err != nil {
		return 0, err
	}
	doc := showView(st, b)
	if *asJSON {
		return 0, e.writeJSON(doc)
	}
	d := b.Descriptor
	fmt.Fprintf(e.stdout, "artifact   %s (%s form, contract %d)\n", d.Name, d.Form, d.Contract)
	fmt.Fprintf(e.stdout, "commit     %s%s\n", d.Source.Commit, map[bool]string{true: "  (current)", false: ""}[doc.Current])
	fmt.Fprintf(e.stdout, "source     %s @ %s\n", d.Source.Repo, d.Source.Ref)
	fmt.Fprintf(e.stdout, "digest     %s\n", d.Digest)
	fmt.Fprintf(e.stdout, "built      %s by %s with %s\n", d.Built.At.Format("2006-01-02T15:04:05Z07:00"), d.Built.By, d.Built.Toolchain)
	fmt.Fprintf(e.stdout, "dir        %s\n", b.Dir)
	for _, ep := range d.Entrypoints {
		fmt.Fprintf(e.stdout, "entrypoint %-24s seed %-8s %s\n", ep.Name, ep.Seed.Mode, strings.Join(ep.Argv, " "))
	}
	for _, r := range doc.Builds {
		fmt.Fprintf(e.stdout, "build      %s %s %s %dms log %s\n", r.StartedAt.Format("2006-01-02T15:04:05Z07:00"), r.Kind, r.Status, r.DurationMS, r.Log)
	}
	return 0, nil
}

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

func (e env) gc(args []string) (int, error) {
	fs := newFlags("gc", e.stderr)
	root := fs.String("store", defaultStore(), "artifact store root")
	keep := fs.Int("keep", store.DefaultKeep, "newest good commits to keep per artifact")
	dry := fs.Bool("dry-run", false, "report what would be deleted, delete nothing")
	asJSON := fs.Bool("json", false, "machine-readable output")
	var named multiFlag
	fs.Var(&named, "keep-commit", "keep name@commit regardless (repeatable)")
	if err := parse(fs, args); err != nil {
		return 0, err
	}
	if fs.NArg() != 0 || *keep < 1 {
		return 0, usageError{"gc takes no arguments and --keep must be at least 1"}
	}
	var refs []store.CommitRef
	for _, n := range named {
		r, err := store.ParseCommitRef(n)
		if err != nil {
			return 0, usageError{err.Error()}
		}
		refs = append(refs, r)
	}
	st, err := store.Open(*root)
	if err != nil {
		return 0, err
	}
	res, err := st.GC(store.GCOptions{Keep: *keep, KeepCommits: refs, DryRun: *dry})
	if err != nil {
		return 0, err
	}
	if *asJSON {
		return 0, e.writeJSON(res)
	}
	verb := "deleted"
	if res.DryRun {
		verb = "would delete"
	}
	for _, a := range res.Artifacts {
		fmt.Fprintf(e.stdout, "%s: kept %d, %s %d (%d bytes)\n", a.Name, len(a.Kept), verb, len(a.Deleted), a.FreedBytes)
		for _, k := range a.Kept {
			fmt.Fprintf(e.stdout, "  keep   %s (%s)\n", k.Commit, strings.Join(k.Why, ","))
		}
		for _, d := range a.Deleted {
			fmt.Fprintf(e.stdout, "  %-6s %s\n", map[bool]string{true: "would", false: "delete"}[res.DryRun], d)
		}
		for _, p := range a.Problems {
			fmt.Fprintf(e.stdout, "  problem %s\n", p)
		}
	}
	return 0, nil
}

func (e env) verify(args []string) (int, error) {
	fs := newFlags("verify", e.stderr)
	root := fs.String("store", defaultStore(), "artifact store root")
	dirFlag := fs.String("dir", "", "verify the bundle at this directory instead of NAME[@COMMIT]")
	asJSON := fs.Bool("json", false, "machine-readable output")
	if err := parse(fs, args); err != nil {
		return 0, err
	}
	if (*dirFlag == "") == (fs.NArg() != 1) || fs.NArg() > 1 {
		return 0, usageError{"verify needs NAME[@COMMIT] or --dir DIR"}
	}
	dir := *dirFlag
	if dir == "" {
		name, commit := splitRef(fs.Arg(0))
		st, err := store.Open(*root)
		if err != nil {
			return 0, err
		}
		var b store.Bundle
		if commit == "" {
			b, err = st.Resolve(name)
		} else {
			var full string
			if full, err = st.ExpandCommit(name, commit); err == nil {
				b, err = st.Lookup(name, full)
			}
		}
		if err != nil {
			return 0, err
		}
		dir = b.Dir
	}
	verr := labext.VerifyDigest(dir)
	out := map[string]any{"dir": dir, "ok": verr == nil}
	if verr != nil {
		out["error"] = verr.Error()
	}
	if *asJSON {
		if err := e.writeJSON(out); err != nil {
			return 1, err
		}
	} else if verr != nil {
		fmt.Fprintf(e.stdout, "FAIL %s: %v\n", dir, verr)
	} else {
		fmt.Fprintf(e.stdout, "ok %s\n", dir)
	}
	if verr != nil {
		return 3, nil
	}
	return 0, nil
}
