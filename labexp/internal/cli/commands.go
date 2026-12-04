package cli

import (
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/engine"
	"github.com/nickstrad/lab-tools/labexp/internal/store"
)

func (c *command) prepare(name string, args []string) (action, error) {
	if name == "daemon" || name == "run" || name == "replay" {
		c.flags.StringVar(&c.otlp, "otlp-url", setting("LABEXP_OTLP_URL", os.Getenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT")), "HTTP OTLP metrics URL")
		c.flags.StringVar(&c.csvDir, "csv-dir", os.Getenv("LABEXP_CSV_DIR"), "optional CSV segment directory")
	}
	switch name {
	case "init":
		return func(_ context.Context, e *engine.Engine) (any, error) {
			return map[string]string{"db": c.db, "artifacts": e.Config().ArtifactRoot}, nil
		}, c.parse(args, 0, 0)
	case "repo add", "repo list", "repo sync":
		return c.prepareRepo(name, args)
	case "exp apply", "exp list", "exp show", "exp enable", "exp disable":
		return c.prepareExperiment(name, args)
	case "exp quarantine", "exp release":
		return c.prepareQuarantine(name, args)
	case "registry sync":
		return c.prepareRegistrySync(args)
	case "lint":
		return nil, c.prepareLint(args)
	case "campaign create":
		return c.prepareCampaign(args)
	case "campaign list", "campaign status", "campaign pause", "campaign resume", "campaign cancel":
		return c.prepareCampaignControl(name, args)
	case "run":
		return c.prepareRun(args)
	case "replay", "runs show", "runs logs":
		return c.prepareRunByID(name, args)
	case "runs list":
		return c.prepareRunsList(args)
	case "fingerprint list", "fingerprint note":
		return c.prepareFingerprint(name, args)
	case "queue list", "queue plan", "queue cancel":
		return c.prepareQueue(name, args)
	case "query":
		limit := c.flags.Int("limit", 1000, "maximum number of rows")
		timeout := c.flags.Duration("timeout", 5*time.Second, "query timeout")
		if err := c.parse(args, 1, 1); err != nil {
			return nil, err
		}
		if *limit <= 0 || *timeout <= 0 {
			return nil, fmt.Errorf("query limit and timeout must be positive")
		}
		return func(ctx context.Context, e *engine.Engine) (any, error) {
			result, err := e.Query(ctx, c.positions[0], *limit, *timeout)
			if err == nil {
				result.Rows = list(result.Rows)
			}
			return result, err
		}, nil
	case "daemon":
		c.flags.StringVar(&c.httpAddr, "http-addr", setting("LABEXP_HTTP_ADDR", ""), "optional numeric loopback address")
		c.flags.BoolVar(&c.cgroups, "systemd-cgroups", false, "run local workloads in systemd user scopes")
		c.flags.StringVar(&c.rotationOrder, "rotation-order", domain.RotationOrderRoundRobin, "cycle order for rotation items: round-robin or shuffle")
		c.flags.Int64Var(&c.rotationSeed, "rotation-seed", 0, "seed for --rotation-order shuffle (0 draws and records a random seed)")
		return c.daemon, c.parseBudget(args)
	case "gc":
		opts := engine.GCOpts{}
		c.flags.BoolVar(&opts.DryRun, "dry-run", false, "preview artifact deletions")
		maxGB := c.flags.Int64("max-gb", 10, "maximum artifact storage in GiB")
		backup := c.flags.Bool("backup-failures", false, "back up prunable failures with artifact-backup")
		keepFile := c.flags.String("keep-artifact-commits", "", "write name@commit lines of artifact builds still referenced by the newest run per fingerprint to this file")
		if err := c.parse(args, 0, 0); err != nil {
			return nil, err
		}
		if *maxGB <= 0 || *maxGB > math.MaxInt64>>30 {
			return nil, fmt.Errorf("max-gb must be between 1 and %d", int64(math.MaxInt64>>30))
		}
		opts.MaxBytes = *maxGB << 30
		if *backup {
			opts.BackupHook = c.backupFailure
		}
		return func(ctx context.Context, e *engine.Engine) (any, error) {
			rep, err := e.GC(ctx, opts)
			if err != nil {
				return rep, err
			}
			if *keepFile != "" {
				if err := writeKeepFile(ctx, e, *keepFile); err != nil {
					return rep, err
				}
			}
			return rep, nil
		}, nil
	case "report status", "report digest":
		return c.prepareReport(name, args)
	default:
		c.json = requestedJSON(c.flags, args, c.json)
		return nil, fmt.Errorf("unknown command %q", name)
	}
}

func (c *command) prepareRepo(name string, args []string) (action, error) {
	switch name {
	case "repo add":
		repo := domain.Repo{}
		c.flags.StringVar(&repo.LocalPath, "path", "", "local repository path")
		c.flags.StringVar(&repo.GitURL, "git-url", "", "Git remote URL")
		c.flags.StringVar(&repo.DefaultRef, "ref", "main", "default Git ref")
		if err := c.parse(args, 1, 1); err != nil {
			return nil, err
		}
		slug, err := domain.ParseSlug(c.positions[0])
		if err != nil {
			return nil, err
		}
		repo.Slug = slug
		if repo.LocalPath == "" {
			return nil, fmt.Errorf("repo add requires --path")
		}
		return func(ctx context.Context, e *engine.Engine) (any, error) {
			return e.AddRepo(ctx, repo)
		}, nil
	case "repo list":
		return func(ctx context.Context, e *engine.Engine) (any, error) {
			rows, err := e.ListRepos(ctx)
			return list(rows), err
		}, c.parse(args, 0, 0)
	default:
		if err := c.parse(args, 0, 1); err != nil {
			return nil, err
		}
		if len(c.positions) == 1 {
			slug, err := domain.ParseSlug(c.positions[0])
			return func(ctx context.Context, e *engine.Engine) (any, error) {
				return e.SyncRepo(ctx, slug)
			}, err
		}
		return func(ctx context.Context, e *engine.Engine) (any, error) {
			repos, err := e.ListRepos(ctx)
			if err != nil {
				return nil, err
			}
			rows := make([]domain.Repo, 0, len(repos))
			for _, repo := range repos {
				row, err := e.SyncRepo(ctx, repo.Slug)
				if err != nil {
					return nil, fmt.Errorf("sync %s: %w", repo.Slug, err)
				}
				rows = append(rows, row)
			}
			return rows, nil
		}, nil
	}
}

func (c *command) prepareExperiment(name string, args []string) (action, error) {
	switch name {
	case "exp apply":
		return func(ctx context.Context, e *engine.Engine) (any, error) {
			result, err := e.ApplyManifestFile(ctx, c.positions[0])
			result.Experiments = list(result.Experiments)
			return result, err
		}, c.parse(args, 1, 1)
	case "exp list":
		repo := c.flags.String("repo", "", "filter by repo slug")
		kind := c.flags.String("kind", "", "filter by experiment kind")
		if err := c.parse(args, 0, 0); err != nil {
			return nil, err
		}
		f, err := experimentFilter(*repo, *kind)
		return func(ctx context.Context, e *engine.Engine) (any, error) {
			rows, err := e.ListExperiments(ctx, f)
			return list(rows), err
		}, err
	default:
		if err := c.parse(args, 1, 1); err != nil {
			return nil, err
		}
		repo, exp, err := pair(c.positions[0])
		return func(ctx context.Context, e *engine.Engine) (any, error) {
			if name != "exp show" {
				if err := e.SetExperimentEnabled(ctx, repo, exp, name == "exp enable"); err != nil {
					return nil, err
				}
			}
			return e.GetExperiment(ctx, repo, exp)
		}, err
	}
}

func experimentFilter(repo, kind string) (store.ExperimentFilter, error) {
	var f store.ExperimentFilter
	var err error
	if repo != "" {
		f.RepoSlug, err = domain.ParseSlug(repo)
	}
	if kind != "" && err == nil {
		f.Kind, err = domain.ParseExperimentKind(kind)
	}
	return f, err
}

func (c *command) prepareRun(args []string) (action, error) {
	opts := engine.RunNowOpts{}
	seed := c.flags.Int64("seed", 0, "single seed")
	seeds := c.flags.String("seeds", "", "inclusive seed interval FIRST..LAST")
	backend := c.flags.String("backend", "", "override execution backend")
	c.flags.DurationVar(&opts.Duration, "duration", 0, "override run duration")
	c.flags.BoolVar(&opts.StopOnFirstFailure, "stop-on-first-failure", false, "stop after the first failing seed")
	c.flags.BoolVar(&c.cgroups, "systemd-cgroups", false, "run local workloads in systemd user scopes")
	follow := c.flags.Bool("follow", false, "stream live output to stderr")
	if err := c.parse(args, 1, 1); err != nil {
		return nil, err
	}
	var err error
	if opts.RepoSlug, opts.ExpSlug, err = pair(c.positions[0]); err != nil {
		return nil, err
	}
	opts.Seed = explicitFlag(c.flags, "seed", *seed)
	if opts.Seed != nil && *opts.Seed <= 0 {
		return nil, fmt.Errorf("seed must be positive")
	}
	if explicitFlag(c.flags, "seeds", *seeds) != nil {
		if opts.Seed != nil {
			return nil, fmt.Errorf("choose one of --seed and --seeds")
		}
		opts.SeedBase, opts.SeedCount, err = seedInterval(*seeds)
		if err != nil {
			return nil, err
		}
	}
	if *backend != "" {
		if opts.BackendOverride, err = domain.ParseBackend(*backend); err != nil {
			return nil, err
		}
	}
	if opts.Duration < 0 {
		return nil, fmt.Errorf("duration must be nonnegative")
	}
	opts.LogStream = c.follow(*follow)
	return func(ctx context.Context, e *engine.Engine) (any, error) {
		return runResult(e.RunNow(ctx, opts))
	}, nil
}

func seedInterval(value string) (*int64, *int64, error) {
	rawFirst, rawLast, ok := strings.Cut(value, "..")
	first, firstErr := strconv.ParseInt(rawFirst, 10, 64)
	last, lastErr := strconv.ParseInt(rawLast, 10, 64)
	if !ok || firstErr != nil || lastErr != nil || first <= 0 || last < first {
		return nil, nil, fmt.Errorf("seeds must be an inclusive positive interval such as 1..100")
	}
	count := last - first + 1
	if err := domain.ValidateSeedRange(first, count); err != nil {
		return nil, nil, err
	}
	return &first, &count, nil
}

func (c *command) follow(enabled bool) io.Writer {
	if !enabled {
		return nil
	}
	return c.stderr
}

func runResult(run domain.Run, resource domain.RunResource, err error) (any, error) {
	if run.ID == 0 && err != nil {
		return nil, err
	}
	if err == nil && run.Status != domain.RunPassed {
		err = fmt.Errorf("%w: run %d %s", errUnsuccessfulRun, run.ID, run.Status)
	}
	return map[string]any{"run": run, "resource": resource}, err
}

func (c *command) prepareRunsList(args []string) (action, error) {
	repo := c.flags.String("repo", "", "filter by repo slug")
	status := c.flags.String("status", "", "filter by run status")
	limit := c.flags.Int("limit", 20, "maximum number of runs")
	if err := c.parse(args, 0, 0); err != nil {
		return nil, err
	}
	if *limit <= 0 {
		return nil, fmt.Errorf("limit must be positive")
	}
	f := store.RunFilter{Limit: *limit}
	var err error
	if *repo != "" {
		f.RepoSlug, err = domain.ParseSlug(*repo)
	}
	if *status != "" && err == nil {
		f.Status, err = domain.ParseRunStatus(*status)
	}
	return func(ctx context.Context, e *engine.Engine) (any, error) {
		rows, err := e.ListRuns(ctx, f)
		return list(rows), err
	}, err
}

func (c *command) prepareRunByID(name string, args []string) (action, error) {
	var seed int64
	var follow, atCommit, current bool
	var tail int
	if name == "replay" {
		c.flags.BoolVar(&atCommit, "at-commit", false, "replay artifact-bound runs at the recorded artifact commit (the default)")
		c.flags.BoolVar(&current, "current", false, "replay artifact-bound runs against the newest bundle instead of the recorded commit")
		c.flags.Int64Var(&seed, "seed", 0, "override recorded seed")
		c.flags.BoolVar(&follow, "follow", false, "stream live output to stderr")
		c.flags.BoolVar(&c.cgroups, "systemd-cgroups", false, "run local workloads in systemd user scopes")
	}
	if name == "runs logs" {
		c.flags.IntVar(&tail, "tail", 200, "maximum number of lines per stream")
	}
	if err := c.parse(args, 1, 1); err != nil {
		return nil, err
	}
	id, err := positiveID(c.positions[0])
	if err != nil {
		return nil, err
	}
	switch name {
	case "replay":
		if atCommit && current {
			return nil, fmt.Errorf("replay: --at-commit and --current are mutually exclusive")
		}
		override := explicitFlag(c.flags, "seed", seed)
		if override != nil && *override <= 0 {
			return nil, fmt.Errorf("seed must be positive")
		}
		return func(ctx context.Context, e *engine.Engine) (any, error) {
			return runResult(e.ReplayWith(ctx, id, override, c.follow(follow), engine.ReplayOptions{Current: current}))
		}, nil
	case "runs logs":
		if tail < 1 {
			return nil, fmt.Errorf("tail must be positive")
		}
		return func(ctx context.Context, e *engine.Engine) (any, error) {
			run, _, err := e.GetRun(ctx, id)
			if err != nil {
				return nil, err
			}
			return readRunLogs(e.Config().ArtifactRoot, run.ArtifactDir, tail, c.json)
		}, nil
	default:
		return func(ctx context.Context, e *engine.Engine) (any, error) {
			run, resource, err := e.GetRun(ctx, id)
			if err != nil {
				return nil, err
			}
			seeds, err := e.RunFailedSeeds(ctx, id)
			if err != nil {
				return nil, err
			}
			return map[string]any{"run": run, "resource": resource, "failed_seeds": list(seeds)}, nil
		}, nil
	}
}
