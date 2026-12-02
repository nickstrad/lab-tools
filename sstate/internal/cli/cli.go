// Package cli translates sstate command lines into coord service calls and
// renders human or JSON output. It owns no coordination rules.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nickstrad/lab-tools/sstate/internal/coord"
	"github.com/nickstrad/lab-tools/sstate/internal/domain"
	"github.com/nickstrad/lab-tools/sstate/internal/legacy"
	"github.com/nickstrad/lab-tools/sstate/internal/sqlite"
)

// Exit codes.
const (
	ExitOK      = 0
	ExitRuntime = 1 // validation and runtime failures
	ExitUsage   = 2 // flag or command syntax errors
	ExitLease   = 3 // lease contention, not the holder, or own lease expired
)

// Backend is an opened coordination database.
type Backend interface {
	coord.Store
	Close() error
	Path() string
	SchemaVersion(context.Context) (int, error)
}

// Deps are the edge dependencies, injected by cmd/sstate and by tests.
type Deps struct {
	// Open opens dir's database; create=true creates dir and the database.
	Open func(ctx context.Context, dir string, create bool) (Backend, error)
	// Query runs one read-only statement on a separate read-only connection.
	Query  func(ctx context.Context, dir, text string, limit int, timeout time.Duration) (sqlite.QueryResult, error)
	Clock  coord.Clock
	Getenv func(string) string
	Stdin  io.Reader // nil when stdin is a terminal
	Stdout io.Writer
	Stderr io.Writer
	// DirFS, ReadFile and WriteFile isolate filesystem access (import,
	// query --file, export --out). WriteFile must replace atomically.
	DirFS     func(dir string) fs.FS
	ReadFile  func(path string) ([]byte, error)
	WriteFile func(path string, data []byte) error
	// PollInterval is the events --follow default poll interval.
	PollInterval time.Duration
}

const usage = `Usage: sstate <command> [flags] [args]

Commands (flags go before positional arguments):
  init                                  create the coordination dir and database
  plan create [--title T] [--description D] <slug>
  plan list
  chunk add [--title T] [--detail D] [--owner-side S] [--dep slug]... <slug>
  chunk list
  chunk show [--events N] <chunk>
  claim [--ttl 15m] [--scope PATH] <chunk>      acquire (or renew your own) lease
  heartbeat [--ttl 15m] <chunk>                 renew your live lease
  release [--message M] <chunk>                 free your lease early
  start|review|unblock|complete [--message M] <chunk>   holder-only transitions
  block --reason R [--message M] <chunk>        holder-only
  note [--chunk C] <text...>                    append a note (or pipe text on stdin)
  status                                        board view of a plan
  events [--chunk C] [--actor A] [--type T] [--since T|DUR] [--after ID] [--limit N] [--follow]
  export [--out FILE]                           render the board as Markdown
  import-legacy [--plan P] [--ttl 24h] <legacy-folder>
  query [--limit N] [--timeout D] (--sql SQL | --file F | -)   read-only SQL

Common flags: --dir (or SSTATE_DIR), --plan (or SSTATE_PLAN), --actor (or
SSTATE_ACTOR; required on mutating commands), --json (machine-readable output).
Exit codes: 0 ok/help, 1 runtime/validation, 2 usage, 3 lease conflict.
Run 'sstate <command> --help' for a command's flags.`

type usageError struct{ msg string }

func (e *usageError) Error() string { return e.msg }

func usagef(format string, args ...any) error { return &usageError{fmt.Sprintf(format, args...)} }

// ExitCode maps an error to the documented exit code.
func ExitCode(err error) int {
	var ue *usageError
	switch {
	case err == nil:
		return ExitOK
	case errors.As(err, &ue):
		return ExitUsage
	case errors.Is(err, coord.ErrLease):
		return ExitLease
	default:
		return ExitRuntime
	}
}

func errorCode(err error) string {
	var ue *usageError
	switch {
	case errors.As(err, &ue):
		return "usage"
	case errors.Is(err, sqlite.ErrWriteRefused):
		return "write_refused"
	case errors.Is(err, sqlite.ErrNotInitialized):
		return "not_initialized"
	}
	return coord.ErrorCode(err)
}

type errorJSON struct {
	Code      string  `json:"code"`
	Message   string  `json:"message"`
	Exit      int     `json:"exit"`
	Chunk     *string `json:"chunk,omitempty"`
	Holder    *string `json:"holder,omitempty"`
	ExpiresAt *string `json:"expires_at,omitempty"`
}

func strp(s string) *string { return &s }

type runner struct {
	ctx     context.Context
	d       Deps
	cmd     string
	flags   *flag.FlagSet
	asJSON  bool
	dir     string
	plan    string
	actor   string
	backend Backend
	svc     *coord.Service
}

// Run executes one sstate command line and returns the exit code.
func Run(ctx context.Context, args []string, d Deps) int {
	if ctx == nil || d.Open == nil || d.Query == nil || d.Clock == nil || d.Getenv == nil || d.Stdout == nil || d.Stderr == nil ||
		d.DirFS == nil || d.ReadFile == nil || d.WriteFile == nil {
		panic("cli: missing dependency")
	}
	r := &runner{ctx: ctx, d: d}
	for _, a := range args {
		if a == "--" {
			break
		}
		if a == "--json" || a == "-json" || a == "--json=true" || a == "-json=true" {
			r.asJSON = true
		}
	}
	err := r.dispatch(args)
	if r.backend != nil {
		if cerr := r.backend.Close(); cerr != nil && err == nil {
			err = fmt.Errorf("close database: %w", cerr)
		}
	}
	if errors.Is(err, flag.ErrHelp) {
		return ExitOK
	}
	if err == nil {
		return ExitOK
	}
	code := ExitCode(err)
	fmt.Fprintln(d.Stderr, "sstate:", err)
	if code == ExitUsage && r.flags == nil {
		fmt.Fprintln(d.Stderr, usage)
	}
	if r.asJSON {
		ej := errorJSON{Code: errorCode(err), Message: err.Error(), Exit: code}
		var held *coord.LeaseHeldError
		var nh *coord.NotHolderError
		if errors.As(err, &held) {
			ej.Chunk, ej.Holder, ej.ExpiresAt = strp(held.Chunk.String()), strp(held.Holder.String()), strp(ts(held.ExpiresAt))
		} else if errors.As(err, &nh) {
			ej.Chunk = strp(nh.Chunk.String())
			if !nh.Holder.IsZero() {
				ej.Holder, ej.ExpiresAt = strp(nh.Holder.String()), strp(ts(nh.ExpiresAt))
			}
		}
		b, _ := json.Marshal(struct {
			Error errorJSON `json:"error"`
		}{ej})
		fmt.Fprintln(d.Stdout, string(b))
	}
	return code
}

func (r *runner) dispatch(args []string) error {
	if len(args) == 0 {
		return usagef("a command is required")
	}
	cmd := args[0]
	args = args[1:]
	switch cmd {
	case "-h", "--help", "help":
		fmt.Fprintln(r.d.Stderr, usage)
		return nil
	case "plan", "chunk":
		if len(args) == 0 {
			return usagef("%s needs a subcommand", cmd)
		}
		cmd += " " + args[0]
		args = args[1:]
	}
	r.cmd = cmd
	switch cmd {
	case "init":
		return r.cmdInit(args)
	case "plan create":
		return r.cmdPlanCreate(args)
	case "plan list":
		return r.cmdPlanList(args)
	case "chunk add":
		return r.cmdChunkAdd(args)
	case "chunk list":
		return r.cmdChunkList(args)
	case "chunk show":
		return r.cmdChunkShow(args)
	case "claim":
		return r.cmdClaim(args)
	case "heartbeat":
		return r.cmdHeartbeat(args)
	case "release":
		return r.cmdRelease(args)
	case "start", "review", "unblock", "complete", "block":
		return r.cmdAct(domain.Action(cmd), args)
	case "note":
		return r.cmdNote(args)
	case "status":
		return r.cmdStatus(args)
	case "events":
		return r.cmdEvents(args)
	case "export":
		return r.cmdExport(args)
	case "import-legacy":
		return r.cmdImport(args)
	case "query":
		return r.cmdQuery(args)
	}
	return usagef("unknown command %q", cmd)
}

// newFlags builds a command's flag set with the common flags.
func (r *runner) newFlags(synopsis string, withPlan, withActor bool) *flag.FlagSet {
	f := flag.NewFlagSet("sstate "+r.cmd, flag.ContinueOnError)
	f.SetOutput(r.d.Stderr)
	f.StringVar(&r.dir, "dir", "", "coordination directory (default $SSTATE_DIR)")
	f.BoolVar(&r.asJSON, "json", r.asJSON, "machine-readable JSON output")
	if withPlan {
		f.StringVar(&r.plan, "plan", "", "plan slug (default $SSTATE_PLAN)")
	}
	if withActor {
		f.StringVar(&r.actor, "actor", "", "acting agent identity (default $SSTATE_ACTOR)")
	}
	f.Usage = func() {
		fmt.Fprintf(r.d.Stderr, "Usage: sstate %s %s\n", r.cmd, synopsis)
		f.PrintDefaults()
	}
	r.flags = f
	return f
}

// parse parses flags and checks the positional argument count (-1 = any).
func (r *runner) parse(f *flag.FlagSet, args []string, min, max int) error {
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return &usageError{err.Error()}
	}
	n := f.NArg()
	if n < min || max >= 0 && n > max {
		if n > max && max >= 0 {
			return usagef("%s: unexpected arguments %q (put flags before positional arguments)", r.cmd, f.Args()[max:])
		}
		return usagef("%s: missing argument (see sstate %s --help)", r.cmd, r.cmd)
	}
	return nil
}

func (r *runner) resolveDir() (string, error) {
	dir := r.dir
	if dir == "" {
		dir = r.d.Getenv("SSTATE_DIR")
	}
	if strings.TrimSpace(dir) == "" {
		return "", fmt.Errorf("%w: coordination directory is required (--dir or SSTATE_DIR)", domain.ErrInvalid)
	}
	return dir, nil
}

func (r *runner) open(create bool) error {
	dir, err := r.resolveDir()
	if err != nil {
		return err
	}
	b, err := r.d.Open(r.ctx, dir, create)
	if err != nil {
		return err
	}
	r.backend = b
	r.svc = coord.New(b, r.d.Clock)
	return nil
}

func (r *runner) planSlug() (domain.Slug, error) {
	p := r.plan
	if p == "" {
		p = r.d.Getenv("SSTATE_PLAN")
	}
	if p == "" {
		return domain.Slug{}, fmt.Errorf("%w: plan is required (--plan or SSTATE_PLAN)", domain.ErrInvalid)
	}
	return domain.NewSlug(p)
}

func (r *runner) actorID() (domain.Actor, error) {
	a := r.actor
	if a == "" {
		a = r.d.Getenv("SSTATE_ACTOR")
	}
	return domain.NewActor(a)
}

func (r *runner) emitJSON(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintln(r.d.Stdout, string(b)); err != nil {
		return errors.New("could not write output")
	}
	return nil
}

func (r *runner) printf(format string, args ...any) error {
	if _, err := fmt.Fprintf(r.d.Stdout, format, args...); err != nil {
		return errors.New("could not write output")
	}
	return nil
}

// ---- commands

func (r *runner) cmdInit(args []string) error {
	f := r.newFlags("[--dir DIR]", false, false)
	if err := r.parse(f, args, 0, 0); err != nil {
		return err
	}
	if err := r.open(true); err != nil {
		return err
	}
	v, err := r.backend.SchemaVersion(r.ctx)
	if err != nil {
		return err
	}
	dir, _ := r.resolveDir()
	if r.asJSON {
		return r.emitJSON(initJSON{Dir: dir, DB: r.backend.Path(), SchemaVersion: v})
	}
	return r.printf("initialized %s (schema v%d)\n", r.backend.Path(), v)
}

func (r *runner) cmdPlanCreate(args []string) error {
	f := r.newFlags("[--title T] [--description D] <slug>", false, true)
	title := f.String("title", "", "plan title (default: the slug)")
	desc := f.String("description", "", "plan description")
	if err := r.parse(f, args, 1, 1); err != nil {
		return err
	}
	actor, err := r.actorID()
	if err != nil {
		return err
	}
	slug, err := domain.NewSlug(f.Arg(0))
	if err != nil {
		return err
	}
	if err := r.open(false); err != nil {
		return err
	}
	p, err := r.svc.CreatePlan(r.ctx, actor, slug, *title, *desc)
	if err != nil {
		return err
	}
	if r.asJSON {
		return r.emitJSON(toPlan(p))
	}
	return r.printf("created plan %s\n", p.Slug)
}

func (r *runner) cmdPlanList(args []string) error {
	f := r.newFlags("", false, false)
	if err := r.parse(f, args, 0, 0); err != nil {
		return err
	}
	if err := r.open(false); err != nil {
		return err
	}
	plans, err := r.svc.Plans(r.ctx)
	if err != nil {
		return err
	}
	if r.asJSON {
		out := make([]planJSON, 0, len(plans))
		for _, p := range plans {
			out = append(out, toPlan(p))
		}
		return r.emitJSON(out)
	}
	if len(plans) == 0 {
		return r.printf("no plans\n")
	}
	for _, p := range plans {
		if err := r.printf("%s\t%s\tcreated %s\n", p.Slug, cell(p.Title), localTime(p.CreatedAt)); err != nil {
			return err
		}
	}
	return nil
}

type slugList []domain.Slug

func (s *slugList) String() string { return fmt.Sprint(*s) }
func (s *slugList) Set(v string) error {
	sl, err := domain.NewSlug(v)
	if err != nil {
		return err
	}
	*s = append(*s, sl)
	return nil
}

func (r *runner) cmdChunkAdd(args []string) error {
	f := r.newFlags("[--title T] [--detail D] [--owner-side S] [--dep slug]... <slug>", true, true)
	title := f.String("title", "", "chunk title (default: the slug)")
	detail := f.String("detail", "", "chunk detail text")
	var side *string
	f.Func("owner-side", "seat family the chunk is planned for (e.g. astra, opus)", func(v string) error { side = &v; return nil })
	var deps slugList
	f.Var(&deps, "dep", "dependency chunk slug in the same plan (repeatable)")
	if err := r.parse(f, args, 1, 1); err != nil {
		return err
	}
	actor, err := r.actorID()
	if err != nil {
		return err
	}
	plan, err := r.planSlug()
	if err != nil {
		return err
	}
	slug, err := domain.NewSlug(f.Arg(0))
	if err != nil {
		return err
	}
	if err := r.open(false); err != nil {
		return err
	}
	v, err := r.svc.AddChunk(r.ctx, actor, plan, coord.ChunkSpec{Slug: slug, Title: *title, Detail: *detail, OwnerSide: side, DependsOn: deps})
	if err != nil {
		return err
	}
	if r.asJSON {
		return r.emitJSON(toChunk(v, r.d.Clock.Now()))
	}
	return r.printf("added chunk %s to plan %s\n", v.Chunk.Slug, plan)
}

func (r *runner) cmdChunkList(args []string) error {
	f := r.newFlags("", true, false)
	if err := r.parse(f, args, 0, 0); err != nil {
		return err
	}
	plan, err := r.planSlug()
	if err != nil {
		return err
	}
	if err := r.open(false); err != nil {
		return err
	}
	b, err := r.svc.Board(r.ctx, plan)
	if err != nil {
		return err
	}
	if r.asJSON {
		return r.emitJSON(toBoard(b).Chunks)
	}
	return writeBoard(r.d.Stdout, b)
}

func (r *runner) cmdChunkShow(args []string) error {
	f := r.newFlags("[--events N] <chunk>", true, false)
	n := f.Int("events", 20, "number of recent events to show (0 = all)")
	if err := r.parse(f, args, 1, 1); err != nil {
		return err
	}
	if *n < 0 {
		return usagef("--events must not be negative")
	}
	plan, err := r.planSlug()
	if err != nil {
		return err
	}
	chunk, err := domain.NewSlug(f.Arg(0))
	if err != nil {
		return err
	}
	if err := r.open(false); err != nil {
		return err
	}
	d, err := r.svc.ShowChunk(r.ctx, plan, chunk, *n)
	if err != nil {
		return err
	}
	now := r.d.Clock.Now()
	if r.asJSON {
		j := chunkShowJSON{chunkJSON: toChunk(d.ChunkView, now), Leases: []leaseJSON{}, Events: toEvents(d.Events)}
		for _, l := range d.Leases {
			j.Leases = append(j.Leases, toLease(l, chunk, now))
		}
		return r.emitJSON(j)
	}
	c := d.Chunk
	side := "-"
	if c.OwnerSide != nil {
		side = *c.OwnerSide
	}
	holder, exp := leaseSummary(d.Lease, now)
	deps := slugStrings(d.DependsOn)
	var b strings.Builder
	fmt.Fprintf(&b, "%s/%s — %s\nstatus: %s\n", plan, c.Slug, c.Title, c.Status)
	if c.Status == domain.StatusBlocked {
		fmt.Fprintf(&b, "blocked on: %s\n", c.BlockedOn)
	}
	fmt.Fprintf(&b, "owner side: %s\ndepends on: %s\nholder: %s\nlease expires: %s\n", side, cell(strings.Join(deps, ", ")), holder, exp)
	if d.Lease != nil {
		fmt.Fprintf(&b, "scope: %s\n", cell(d.Lease.Scope))
	}
	fmt.Fprintf(&b, "updated: %s\n", localTime(c.UpdatedAt))
	if c.Detail != "" {
		fmt.Fprintf(&b, "\n%s\n", c.Detail)
	}
	fmt.Fprintf(&b, "\nleases: %d\n", len(d.Leases))
	if err := r.printf("%s\nevents:\n", b.String()); err != nil {
		return err
	}
	return writeEvents(r.d.Stdout, d.Events)
}

func slugStrings(s []domain.Slug) []string {
	out := []string{}
	for _, v := range s {
		out = append(out, v.String())
	}
	return out
}

func ttlFlag(f *flag.FlagSet, def time.Duration) *time.Duration {
	v := def
	f.Func("ttl", fmt.Sprintf("lease time-to-live (default %s, %s–%s)", def, domain.MinTTL, domain.MaxTTL), func(s string) error {
		d, err := domain.ParseTTL(s)
		if err != nil {
			return err
		}
		v = d
		return nil
	})
	return &v
}

// chunkCommand parses the common <chunk> + plan + actor shape.
func (r *runner) chunkCommand(f *flag.FlagSet, args []string) (domain.Actor, domain.Slug, domain.Slug, error) {
	if err := r.parse(f, args, 1, 1); err != nil {
		return domain.Actor{}, domain.Slug{}, domain.Slug{}, err
	}
	actor, err := r.actorID()
	if err != nil {
		return actor, domain.Slug{}, domain.Slug{}, err
	}
	plan, err := r.planSlug()
	if err != nil {
		return actor, plan, domain.Slug{}, err
	}
	chunk, err := domain.NewSlug(f.Arg(0))
	if err != nil {
		return actor, plan, chunk, err
	}
	return actor, plan, chunk, r.open(false)
}

func (r *runner) cmdClaim(args []string) error {
	f := r.newFlags("[--ttl 15m] [--scope PATH] <chunk>", true, true)
	ttl := ttlFlag(f, domain.DefaultTTL)
	scope := f.String("scope", "", "folder/path the lease covers (default: unspecified)")
	actor, plan, chunk, err := r.chunkCommand(f, args)
	if err != nil {
		return err
	}
	res, err := r.svc.Claim(r.ctx, coord.ClaimRequest{Actor: actor, Plan: plan, Chunk: chunk, TTL: *ttl, Scope: *scope})
	if err != nil {
		return err
	}
	now := r.d.Clock.Now()
	if r.asJSON {
		j := claimJSON{Outcome: string(res.Outcome), Lease: toLease(res.Lease, chunk, now), Chunk: toChunk(res.Chunk, now)}
		if res.Previous != nil {
			p := toLease(*res.Previous, chunk, now)
			j.Previous = &p
		}
		return r.emitJSON(j)
	}
	msg := map[domain.ClaimOutcome]string{domain.ClaimAcquire: "claimed", domain.ClaimRenew: "renewed your lease on", domain.ClaimTakeover: "took over expired lease on"}[res.Outcome]
	extra := ""
	if res.Previous != nil {
		extra = fmt.Sprintf("; previous holder %s expired %s", res.Previous.Holder, localTime(res.Previous.ExpiresAt))
	}
	return r.printf("%s %s/%s as %s (lease %d, expires %s, in %s)%s\n", msg, plan, chunk, actor, res.Lease.ID,
		localTime(res.Lease.ExpiresAt), roundDur(res.Lease.ExpiresAt.Sub(now)), extra)
}

func (r *runner) cmdHeartbeat(args []string) error {
	f := r.newFlags("[--ttl 15m] <chunk>", true, true)
	ttl := ttlFlag(f, domain.DefaultTTL)
	actor, plan, chunk, err := r.chunkCommand(f, args)
	if err != nil {
		return err
	}
	l, err := r.svc.Heartbeat(r.ctx, actor, plan, chunk, *ttl)
	if err != nil {
		return err
	}
	if r.asJSON {
		return r.emitJSON(toLease(l, chunk, r.d.Clock.Now()))
	}
	return r.printf("renewed lease %d on %s/%s until %s\n", l.ID, plan, chunk, localTime(l.ExpiresAt))
}

func (r *runner) cmdRelease(args []string) error {
	f := r.newFlags("[--message M] <chunk>", true, true)
	msg := f.String("message", "", "optional note recorded with the release")
	actor, plan, chunk, err := r.chunkCommand(f, args)
	if err != nil {
		return err
	}
	v, err := r.svc.Release(r.ctx, actor, plan, chunk, *msg)
	if err != nil {
		return err
	}
	if r.asJSON {
		return r.emitJSON(toChunk(v, r.d.Clock.Now()))
	}
	return r.printf("released %s/%s (status %s)\n", plan, chunk, v.Chunk.Status)
}

func (r *runner) cmdAct(action domain.Action, args []string) error {
	syn := "[--message M] <chunk>"
	if action == domain.ActionBlock {
		syn = "--reason R [--message M] <chunk>"
	}
	f := r.newFlags(syn, true, true)
	msg := f.String("message", "", "optional note recorded with the change")
	reason := new(string)
	if action == domain.ActionBlock {
		reason = f.String("reason", "", "what blocks the chunk and who unblocks it (required)")
	}
	actor, plan, chunk, err := r.chunkCommand(f, args)
	if err != nil {
		return err
	}
	v, err := r.svc.Act(r.ctx, actor, plan, chunk, action, *reason, *msg)
	if err != nil {
		return err
	}
	if r.asJSON {
		return r.emitJSON(toChunk(v, r.d.Clock.Now()))
	}
	extra := ""
	if action == domain.ActionComplete {
		extra = "; lease released"
	}
	return r.printf("%s/%s is now %s%s\n", plan, chunk, v.Chunk.Status, extra)
}

func (r *runner) readStdin(limit int) (string, error) {
	if r.d.Stdin == nil {
		return "", nil
	}
	b, err := io.ReadAll(io.LimitReader(r.d.Stdin, int64(limit)+1))
	if err != nil {
		return "", errors.New("could not read stdin")
	}
	if len(b) > limit {
		return "", fmt.Errorf("%w: stdin longer than %d bytes", domain.ErrInvalid, limit)
	}
	return string(b), nil
}

func (r *runner) cmdNote(args []string) error {
	f := r.newFlags("[--chunk C] <text...>", true, true)
	chunkFlag := f.String("chunk", "", "chunk the note is about")
	if err := r.parse(f, args, 0, -1); err != nil {
		return err
	}
	actor, err := r.actorID()
	if err != nil {
		return err
	}
	plan, err := r.planSlug()
	if err != nil {
		return err
	}
	var chunk *domain.Slug
	if *chunkFlag != "" {
		c, err := domain.NewSlug(*chunkFlag)
		if err != nil {
			return err
		}
		chunk = &c
	}
	text := strings.Join(f.Args(), " ")
	if f.NArg() == 0 {
		if text, err = r.readStdin(domain.MaxTextLen); err != nil {
			return err
		}
	}
	if strings.TrimSpace(text) == "" {
		return usagef("note: text is required (arguments or piped stdin)")
	}
	if err := r.open(false); err != nil {
		return err
	}
	e, err := r.svc.Note(r.ctx, actor, plan, chunk, text)
	if err != nil {
		return err
	}
	if r.asJSON {
		return r.emitJSON(toEvent(e))
	}
	return r.printf("noted (event %d)\n", e.Event.ID)
}

func (r *runner) cmdStatus(args []string) error {
	f := r.newFlags("", true, false)
	if err := r.parse(f, args, 0, 0); err != nil {
		return err
	}
	plan, err := r.planSlug()
	if err != nil {
		return err
	}
	if err := r.open(false); err != nil {
		return err
	}
	b, err := r.svc.Board(r.ctx, plan)
	if err != nil {
		return err
	}
	if r.asJSON {
		return r.emitJSON(toBoard(b))
	}
	return writeBoard(r.d.Stdout, b)
}

func (r *runner) cmdEvents(args []string) error {
	f := r.newFlags("[--chunk C] [--actor A] [--type T] [--since T|DUR] [--after ID] [--limit N] [--follow]", true, false)
	chunkFlag := f.String("chunk", "", "only events about this chunk (needs --plan)")
	actorFlag := f.String("actor", "", "only events by this actor")
	typeFlag := f.String("type", "", "only events of this type")
	since := f.String("since", "", "only events at or after an RFC 3339 time, or within a duration such as 2h")
	after := f.Int64("after", 0, "only events with id greater than this")
	limit := f.Int("limit", 100, "newest N matching events (0 = all)")
	follow := f.Bool("follow", false, "keep printing new events until interrupted (JSON: one object per line)")
	interval := f.Duration("interval", r.d.PollInterval, "poll interval for --follow")
	if err := r.parse(f, args, 0, 0); err != nil {
		return err
	}
	if *limit < 0 || *after < 0 {
		return usagef("--limit and --after must not be negative")
	}
	if *follow && (*interval < 10*time.Millisecond || *interval > time.Hour) {
		return usagef("--interval must be between 10ms and 1h")
	}
	q := coord.EventQuery{AfterID: *after, Limit: *limit}
	plan := r.plan
	if plan == "" {
		plan = r.d.Getenv("SSTATE_PLAN")
	}
	if plan != "" {
		p, err := domain.NewSlug(plan)
		if err != nil {
			return err
		}
		q.Plan = &p
	}
	if *chunkFlag != "" {
		c, err := domain.NewSlug(*chunkFlag)
		if err != nil {
			return err
		}
		q.Chunk = &c
	}
	if *actorFlag != "" {
		a, err := domain.NewActor(*actorFlag)
		if err != nil {
			return err
		}
		q.Actor = a.String()
	}
	if *typeFlag != "" {
		t, err := domain.ParseEventType(*typeFlag)
		if err != nil {
			return err
		}
		q.Type = t
	}
	if *since != "" {
		t, err := domain.ParseSince(*since, r.d.Clock.Now())
		if err != nil {
			return err
		}
		q.Since = t
	}
	if err := r.open(false); err != nil {
		return err
	}
	evs, err := r.svc.Events(r.ctx, q)
	if err != nil {
		return err
	}
	if !*follow {
		if r.asJSON {
			return r.emitJSON(toEvents(evs))
		}
		return writeEvents(r.d.Stdout, evs)
	}
	q.Limit = 0
	for {
		for _, e := range evs {
			if r.asJSON {
				err = r.emitJSON(toEvent(e))
			} else {
				err = writeEvents(r.d.Stdout, []coord.EventView{e})
			}
			if err != nil {
				return err
			}
			q.AfterID = e.Event.ID
		}
		t := time.NewTimer(*interval)
		select {
		case <-r.ctx.Done():
			t.Stop()
			return nil
		case <-t.C:
		}
		if evs, err = r.svc.Events(r.ctx, q); err != nil {
			if r.ctx.Err() != nil {
				return nil
			}
			return err
		}
	}
}

func (r *runner) cmdExport(args []string) error {
	f := r.newFlags("[--out FILE]", true, false)
	out := f.String("out", "", "write to FILE atomically (temp file + rename) instead of stdout")
	recent := f.Int("events", 20, "recent events to include (0 = none)")
	if err := r.parse(f, args, 0, 0); err != nil {
		return err
	}
	if *recent < 0 {
		return usagef("--events must not be negative")
	}
	plan, err := r.planSlug()
	if err != nil {
		return err
	}
	if err := r.open(false); err != nil {
		return err
	}
	b, err := r.svc.Board(r.ctx, plan)
	if err != nil {
		return err
	}
	var evs []coord.EventView
	if *recent > 0 {
		if evs, err = r.svc.Events(r.ctx, coord.EventQuery{Plan: &plan, Limit: *recent}); err != nil {
			return err
		}
	}
	md := renderMarkdown(b, evs)
	if *out == "" {
		if r.asJSON {
			return usagef("export --json requires --out (the Markdown goes to the file)")
		}
		if _, err := r.d.Stdout.Write(md); err != nil {
			return errors.New("could not write output")
		}
		return nil
	}
	if err := r.d.WriteFile(*out, md); err != nil {
		return fmt.Errorf("write %s: %w", *out, err)
	}
	if r.asJSON {
		return r.emitJSON(exportJSON{Plan: plan.String(), Out: *out, Bytes: len(md)})
	}
	return r.printf("exported %s to %s\n", plan, *out)
}

func (r *runner) cmdImport(args []string) error {
	f := r.newFlags("[--plan P] [--ttl 24h] <legacy-folder>", true, true)
	ttl := ttlFlag(f, domain.DefaultImportTTL)
	if err := r.parse(f, args, 1, 1); err != nil {
		return err
	}
	actor, err := r.actorID()
	if err != nil {
		return err
	}
	folder := filepath.Clean(f.Arg(0))
	name := r.plan
	if name == "" {
		name = filepath.Base(folder)
	}
	slug, err := domain.NewSlug(name)
	if err != nil {
		return fmt.Errorf("plan name from folder: %w (use --plan)", err)
	}
	lp, err := legacy.Read(r.d.DirFS(folder), slug)
	if err != nil {
		return fmt.Errorf("read legacy folder %s: %w", folder, err)
	}
	if err := r.open(false); err != nil {
		return err
	}
	res, err := r.svc.ImportLegacy(r.ctx, actor, lp, *ttl)
	if err != nil {
		return err
	}
	if r.asJSON {
		w := res.Warnings
		if w == nil {
			w = []string{}
		}
		return r.emitJSON(importJSON{Plan: toPlan(res.Plan), Chunks: res.Chunks, Leases: res.Leases, Notes: res.Notes, Warnings: w})
	}
	for _, w := range res.Warnings {
		fmt.Fprintln(r.d.Stderr, "sstate: warning:", w)
	}
	return r.printf("imported plan %s: %d chunks, %d leases, %d notes\n", res.Plan.Slug, res.Chunks, res.Leases, res.Notes)
}

func (r *runner) cmdQuery(args []string) error {
	f := r.newFlags("[--limit N] [--timeout D] (--sql SQL | --file F | -)", false, false)
	sqlText := f.String("sql", "", "the SELECT statement to run")
	file := f.String("file", "", "read the statement from a .sql file")
	limit := f.Int("limit", 1000, "maximum rows to print")
	timeout := f.Duration("timeout", 30*time.Second, "query deadline")
	if err := r.parse(f, args, 0, 1); err != nil {
		return err
	}
	stdin := f.NArg() == 1
	if stdin && f.Arg(0) != "-" {
		return usagef("query: the only positional argument is '-' (read SQL from stdin)")
	}
	sources := 0
	for _, set := range []bool{*sqlText != "", *file != "", stdin} {
		if set {
			sources++
		}
	}
	if sources != 1 {
		return usagef("query: give exactly one of --sql, --file or -")
	}
	if *limit < 1 || *limit > 1000000 || *timeout <= 0 || *timeout > time.Hour {
		return usagef("query: --limit must be 1–1000000 and --timeout within (0, 1h]")
	}
	text := *sqlText
	var err error
	switch {
	case *file != "":
		b, rerr := r.d.ReadFile(*file)
		if rerr != nil {
			return fmt.Errorf("read %s: %w", *file, rerr)
		}
		text = string(b)
	case stdin:
		if r.d.Stdin == nil {
			return usagef("query: '-' needs SQL piped on stdin")
		}
		if text, err = r.readStdin(sqlite.MaxQueryLen); err != nil {
			return err
		}
	}
	dir, err := r.resolveDir()
	if err != nil {
		return err
	}
	res, err := r.d.Query(r.ctx, dir, text, *limit, *timeout)
	if err != nil {
		return err
	}
	if res.Truncated {
		fmt.Fprintf(r.d.Stderr, "sstate: output truncated at %d rows (raise --limit)\n", *limit)
	}
	if r.asJSON {
		b, err := queryJSON(res.Columns, res.Rows)
		if err != nil {
			return err
		}
		if _, err := r.d.Stdout.Write(b); err != nil {
			return errors.New("could not write output")
		}
		return nil
	}
	return queryTable(r.d.Stdout, res.Columns, res.Rows)
}

// AtomicWriteFile writes data to path via a temp file in the same
// directory, fsync and rename, so readers never see a partial file.
func AtomicWriteFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	cleanup := func(e error) error { tmp.Close(); os.Remove(name); return e }
	if _, err := tmp.Write(data); err != nil {
		return cleanup(err)
	}
	if err := tmp.Chmod(0o664); err != nil {
		return cleanup(err)
	}
	if err := tmp.Sync(); err != nil {
		return cleanup(err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		os.Remove(name)
		return err
	}
	return nil
}
