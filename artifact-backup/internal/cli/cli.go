package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/nickstrad/lab-tools/artifact-backup/internal/backup"
	"github.com/nickstrad/lab-tools/artifact-backup/internal/domain"
)

type Metrics interface {
	Emit(ctx context.Context, job, command string, start, end time.Time, stats backup.Stats, failed bool) error
}

type Config struct {
	Env       func(string) string
	MakeStore func(string) (backup.Store, error)
	Source    backup.Source
	Metrics   Metrics
}

func Run(ctx context.Context, args []string, out, stderr io.Writer, config Config) int {
	usage := func() {
		fmt.Fprintln(stderr, "Usage: artifact-backup sync [-repos owner/repo,...] | artifact-backup backup FILE")
	}
	if len(args) == 0 {
		usage()
		return 2
	}
	command := args[0]
	if command == "--help" || command == "-h" || command == "help" {
		usage()
		return 0
	}
	if command != "sync" && command != "backup" {
		usage()
		return 2
	}
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(stderr)
	var repoList *string
	if command == "sync" {
		repoList = flags.String("repos", config.Env("BACKUP_REPOSITORIES"), "comma-separated GitHub owner/repo names")
	}
	flags.Usage = usage
	if err := flags.Parse(args[1:]); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if (command == "sync" && flags.NArg() != 0) || (command == "backup" && flags.NArg() != 1) {
		usage()
		return 2
	}

	start := time.Now()
	job := config.Env("BACKUP_JOB")
	if job == "" {
		job = "lab"
	}
	log := slog.New(slog.NewJSONHandler(stderr, nil)).With("tool", "artifact-backup", "command", command, "run_id", start.UTC().Format(time.RFC3339Nano))
	stats := backup.Stats{}
	runErr := execute(ctx, command, flags, repoList, out, config, &stats)
	end := time.Now()
	if runErr != nil {
		log.Error("backup run failed", "error", runErr.Error(), "stats", stats)
	} else {
		log.Info("backup run completed", "stats", stats, "duration_seconds", end.Sub(start).Seconds())
	}
	if config.Metrics != nil {
		metricsCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if err := config.Metrics.Emit(metricsCtx, job, command, start, end, stats, runErr != nil); err != nil {
			log.Error("could not deliver run metrics", "error", err.Error())
			return 1
		}
	}
	if runErr != nil {
		return 1
	}
	return 0
}

func execute(ctx context.Context, command string, flags *flag.FlagSet, repoList *string, out io.Writer, config Config, stats *backup.Stats) error {
	duration := 2 * time.Hour
	if raw := config.Env("BACKUP_TIMEOUT"); raw != "" {
		parsed, err := time.ParseDuration(raw)
		if err != nil || parsed <= 0 {
			stats.LocalFailed++
			return fmt.Errorf("BACKUP_TIMEOUT must be a positive duration")
		}
		duration = parsed
	}
	ctx, cancel := context.WithTimeout(ctx, duration)
	defer cancel()
	var repos []domain.Repository
	if repoList != nil {
		seen := make(map[domain.Repository]bool)
		for _, raw := range strings.Split(*repoList, ",") {
			repo, err := domain.ParseRepository(strings.TrimSpace(raw))
			if err != nil {
				stats.LocalFailed++
				return fmt.Errorf("invalid BACKUP_REPOSITORIES or -repos: %w", err)
			}
			if !seen[repo] {
				repos = append(repos, repo)
				seen[repo] = true
			}
		}
	}
	store, err := config.MakeStore(config.Env("BACKUP_DESTINATION"))
	if err != nil {
		stats.LocalFailed++
		return err
	}
	service := backup.Service{Store: store, Source: config.Source, TempDir: config.Env("BACKUP_TMPDIR")}
	encode := json.NewEncoder(out).Encode
	if command == "sync" {
		return service.Sync(ctx, repos, stats, func(result backup.Result) error { return encode(result) })
	}
	result, err := service.Save(ctx, flags.Arg(0), stats)
	if err != nil {
		return err
	}
	if err := encode(result); err != nil {
		stats.LocalFailed++
		return err
	}
	return nil
}
