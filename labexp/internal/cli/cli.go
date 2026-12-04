package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/engine"
	"github.com/nickstrad/lab-tools/labexp/internal/hostguard"
	"github.com/nickstrad/lab-tools/labexp/internal/httpapi"
	"github.com/nickstrad/lab-tools/labexp/internal/report"
	"github.com/nickstrad/lab-tools/labexp/internal/runner"
	"github.com/nickstrad/lab-tools/labexp/internal/runner/k8s"
	"github.com/nickstrad/lab-tools/labexp/internal/runner/local"
	"github.com/nickstrad/lab-tools/labexp/internal/runner/scenario"
	"github.com/nickstrad/lab-tools/labexp/internal/store"
	"github.com/nickstrad/lab-tools/labexp/internal/telemetry"
)

const usage = "usage: labexp <init|repo|exp|registry|lint|run|campaign|queue|runs|fingerprint|report|replay|query|daemon|gc|version> [flags] [arguments]"

type action func(context.Context, *engine.Engine) (any, error)
type command struct {
	flags         *flag.FlagSet
	positions     []string
	json          bool
	db            string
	artifacts     string
	otlp          string
	csvDir        string
	httpAddr      string
	cgroups       bool
	rotationOrder string
	rotationSeed  int64
	budget        domain.Budget
	stderr        io.Writer
	// direct, when set by prepare, replaces the engine action: the command
	// needs no store (labexp lint). It returns the output and the exit code.
	direct func() (any, int)
}

var errUnsuccessfulRun = errors.New("experiment did not pass")

// Run executes one invocation and returns its process exit code.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	jsonMode := false
	output := func(value any, err error, code int) int {
		if err != nil {
			fmt.Fprintln(stderr, "labexp:", err)
			if !errors.Is(err, errUnsuccessfulRun) {
				value = map[string]string{"error": err.Error()}
			}
		}
		if value != nil && (jsonMode || err == nil || errors.Is(err, errUnsuccessfulRun)) {
			if writeErr := writeOutput(stdout, value, jsonMode); writeErr != nil {
				fmt.Fprintln(stderr, "labexp: write output:", writeErr)
				return 1
			}
		}
		return code
	}

	// Allow the documented global flags before the command as well.
	global := flag.NewFlagSet("labexp", flag.ContinueOnError)
	global.SetOutput(io.Discard)
	home, _ := os.UserHomeDir()
	dataDir := filepath.Join(home, ".local", "share", "labexp")
	if state := os.Getenv("XDG_DATA_HOME"); filepath.IsAbs(state) {
		dataDir = filepath.Join(state, "labexp")
	}
	c := command{stderr: runner.NewSyncWriter(stderr)}
	c.addGlobalFlags(global, setting("LABEXP_DB", filepath.Join(dataDir, "labexp.db")), setting("LABEXP_ARTIFACTS", filepath.Join(dataDir, "artifacts")), false)
	jsonMode = requestedJSON(global, args, false)
	if err := global.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return output(usage, nil, 0)
		}
		return output(nil, err, 2)
	}
	args = global.Args()
	jsonMode = c.json
	if len(args) == 0 || args[0] == "help" {
		jsonMode = requestedJSON(global, args, jsonMode)
		return output(usage, nil, 0)
	}
	name := args[0]
	args = args[1:]
	if name == "version" {
		jsonMode = requestedJSON(global, args, jsonMode)
		if jsonMode {
			return output(versionInfo(), nil, 0)
		}
		return output(versionInfo().String(), nil, 0)
	}
	switch name {
	case "repo", "exp", "registry", "campaign", "queue", "runs", "fingerprint", "report":
		group := flag.NewFlagSet(name, flag.ContinueOnError)
		group.SetOutput(io.Discard)
		c.addGlobalFlags(group, c.db, c.artifacts, c.json)
		if err := group.Parse(args); err != nil {
			jsonMode = requestedJSON(group, args, c.json)
			if errors.Is(err, flag.ErrHelp) {
				return output(groupUsage(name), nil, 0)
			}
			return output(nil, err, 2)
		}
		args = group.Args()
		jsonMode = c.json
		if len(args) == 0 {
			return output(groupUsage(name), nil, 0)
		}
		name += " " + args[0]
		args = args[1:]
	}
	c.flags = flag.NewFlagSet(name, flag.ContinueOnError)
	c.flags.SetOutput(io.Discard)
	c.addGlobalFlags(c.flags, c.db, c.artifacts, c.json)
	do, err := c.prepare(name, args)
	jsonMode = c.json
	if errors.Is(err, flag.ErrHelp) {
		var help strings.Builder
		fmt.Fprintf(&help, "usage: labexp %s [flags] [arguments]\n", name)
		c.flags.SetOutput(&help)
		c.flags.PrintDefaults()
		return output(strings.TrimRight(help.String(), "\n"), nil, 0)
	}
	if err != nil {
		return output(nil, err, 2)
	}

	if c.direct != nil {
		value, code := c.direct()
		return output(value, nil, code)
	}
	ctx = store.WithActor(ctx, "cli")
	value, err := c.execute(ctx, name, do)
	return output(value, err, exitCode(err))
}

func exitCode(err error) int {
	switch {
	case err == nil:
		return 0
	case errors.Is(err, engine.ErrAlreadyQuarantined), errors.Is(err, engine.ErrNotQuarantined):
		return 3
	case errors.Is(err, store.ErrBusy), errors.Is(err, engine.ErrHostGuardBlocked), errors.Is(err, engine.ErrAlreadyRunning), errors.Is(err, engine.ErrNoRunner), errors.Is(err, context.DeadlineExceeded):
		return 3
	default:
		return 1
	}
}

func (c *command) addGlobalFlags(fs *flag.FlagSet, db, artifacts string, jsonMode bool) {
	fs.StringVar(&c.db, "db", db, "database path")
	fs.StringVar(&c.artifacts, "artifacts", artifacts, "artifact directory")
	fs.BoolVar(&c.json, "json", jsonMode, "write JSON to stdout")
}

func groupUsage(name string) string {
	groups := map[string]string{
		"repo": "add|list|sync", "exp": "apply|list|show|enable|disable|quarantine|release", "registry": "sync",
		"campaign": "create|list|status|pause|resume|cancel", "queue": "list|plan|cancel",
		"runs": "list|show|logs", "fingerprint": "list|note", "report": "status|digest",
	}
	return fmt.Sprintf("usage: labexp %s <%s> [flags] [arguments]", name, groups[name])
}

// parse accepts the plan's documented interleaving of positional arguments
// and flags while delegating flag values and syntax to flag.FlagSet.
func (c *command) parse(args []string, least, most int) error {
	jsonMode := requestedJSON(c.flags, args, c.json)
	for len(args) != 0 {
		if args[0] == "--" {
			c.positions = append(c.positions, args[1:]...)
			break
		}
		if !strings.HasPrefix(args[0], "-") || args[0] == "-" {
			c.positions = append(c.positions, args[0])
			args = args[1:]
			continue
		}
		n, _, _, _ := flagParts(c.flags, args)
		if err := c.flags.Parse(args[:n]); err != nil {
			c.json = jsonMode
			return err
		}
		args = args[n:]
	}
	if len(c.positions) < least || len(c.positions) > most {
		if least == most {
			return fmt.Errorf("%s requires %d positional argument(s)", c.flags.Name(), least)
		}
		return fmt.Errorf("%s accepts %d to %d positional arguments", c.flags.Name(), least, most)
	}
	return nil
}

// requestedJSON preserves JSON output when another flag fails to parse.
func requestedJSON(fs *flag.FlagSet, args []string, current bool) bool {
	for len(args) > 0 && args[0] != "--" {
		n, key, value, hasValue := flagParts(fs, args)
		if key == "json" {
			switch {
			case !hasValue:
				current = true
			default:
				if parsed, err := strconv.ParseBool(value); err == nil {
					current = parsed
				}
			}
		}
		args = args[n:]
	}
	return current
}

func flagParts(fs *flag.FlagSet, args []string) (width int, key, value string, hasValue bool) {
	option, isFlag := strings.CutPrefix(args[0], "-")
	if !isFlag || option == "" {
		return 1, "", "", false
	}
	key, value, hasValue = strings.Cut(strings.TrimPrefix(option, "-"), "=")
	if f := fs.Lookup(key); f != nil && !hasValue && len(args) > 1 {
		b, ok := f.Value.(interface{ IsBoolFlag() bool })
		if !ok || !b.IsBoolFlag() {
			return 2, key, "", false
		}
	}
	return 1, key, value, hasValue
}

func (c *command) execute(ctx context.Context, name string, do action) (result any, resultErr error) {
	if strings.TrimSpace(c.artifacts) == "" {
		return nil, fmt.Errorf("%w: artifact directory is required", domain.ErrInvalid)
	}
	root, err := filepath.Abs(c.artifacts)
	if err != nil {
		return nil, err
	}
	if name == "init" || name == "run" || name == "replay" || name == "daemon" {
		if err := os.MkdirAll(root, 0o700); err != nil {
			return nil, fmt.Errorf("create artifact directory: %w", err)
		}
	}
	if strings.HasPrefix(name, "report ") {
		return do(ctx, nil) // read-only: never opens the store for writing or migrates it
	}
	st, err := store.Open(ctx, c.db)
	if err != nil {
		return nil, err
	}
	defer func() { resultErr = errors.Join(resultErr, st.Close()) }()
	logger := slog.New(slog.NewTextHandler(c.stderr, nil))
	var sinks []telemetry.Emitter
	if c.csvDir != "" {
		csv, err := telemetry.NewCSVEmitter(telemetry.CSVConfig{Dir: c.csvDir})
		if err != nil {
			return nil, err
		}
		sinks = append(sinks, csv)
	}
	if c.otlp != "" {
		cfg := telemetry.OTELConfig{Endpoint: c.otlp}
		if name == "daemon" {
			cfg.ExportInterval = 30 * time.Second
		}
		otel, err := telemetry.NewOTELEmitter(ctx, cfg)
		if err != nil {
			return nil, err
		}
		sinks = append(sinks, otel)
	}
	emitter := telemetry.NewMultiEmitter(sinks...)
	if len(sinks) > 0 {
		defer func() {
			closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := emitter.Close(closeCtx); err != nil {
				fmt.Fprintln(c.stderr, "labexp: close telemetry:", err)
			}
		}()
	}
	var guard *hostguard.Guard
	if name == "daemon" || name == "run" || name == "replay" {
		guard, err = hostguard.NewSystemGuard(hostguard.DefaultLimits(), root)
		if err != nil && !errors.Is(err, hostguard.ErrUnsupportedPlatform) {
			return nil, err
		}
	}
	home, _ := os.UserHomeDir()
	kubectl := &k8s.ExecKubectl{
		Bin:        os.Getenv("LABEXP_KUBECTL"),
		Kubeconfig: setting("LABEXP_KUBECONFIG", setting("KUBECONFIG", filepath.Join(home, ".kube", "lab-platform.yaml"))),
	}
	runners := map[domain.Backend]runner.Runner{
		domain.BackendLocal: local.New(local.Options{Logger: logger, UseSystemdCgroups: c.cgroups}),
		domain.BackendK8s:   k8s.New(k8s.Options{Logger: logger, Kubectl: kubectl, ResultsPVC: setting("LABEXP_RESULTS_PVC", "labexp-results")}),
	}
	if name == "daemon" || name == "run" || name == "replay" {
		backend, err := scenario.NewKubernetesBackend(scenario.KubernetesOptions{
			Kubectl: kubectl, PrometheusURL: os.Getenv("LABEXP_PROMETHEUS_URL"),
		})
		if err != nil {
			return nil, err
		}
		runners[domain.BackendK8sScenario] = scenario.New(scenario.Options{Backend: backend})
	}
	cfg := engine.Config{ArtifactRoot: root, Budget: c.budget, RotationOrder: c.rotationOrder, RotationSeed: c.rotationSeed}
	if name == "daemon" {
		cfg.HeartbeatFile = filepath.Join(filepath.Dir(c.db), report.HeartbeatFileName)
	}
	e, err := engine.New(cfg, st, runners, emitter, guard, logger)
	if err != nil {
		return nil, err
	}
	return do(ctx, e)
}

func (c *command) daemon(ctx context.Context, e *engine.Engine) (any, error) {
	if c.httpAddr == "" {
		return map[string]string{"status": "stopped"}, e.RunDaemon(ctx)
	}
	listener, err := httpapi.Listen(c.httpAddr)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	server := httpapi.New(e)
	serverErr := make(chan error, 1)
	go func() {
		err := server.Serve(listener)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		serverErr <- err
		cancel()
	}()
	err = e.RunDaemon(ctx)
	cancel()
	closeCtx, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer closeCancel()
	closeErr := server.Shutdown(closeCtx)
	if closeErr != nil {
		_ = server.Close()
	}
	return map[string]string{"status": "stopped"}, errors.Join(err, closeErr, <-serverErr)
}

func setting(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

func pair(value string) (domain.Slug, domain.Slug, error) {
	repo, exp, ok := strings.Cut(value, "/")
	if !ok {
		return domain.Slug{}, domain.Slug{}, fmt.Errorf("%w: expected repo/experiment", domain.ErrInvalid)
	}
	r, err := domain.ParseSlug(repo)
	if err != nil {
		return r, domain.Slug{}, err
	}
	e, err := domain.ParseSlug(exp)
	return r, e, err
}

func positiveID(raw string) (int64, error) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("%w: expected a positive ID", domain.ErrInvalid)
	}
	return id, nil
}

func list[T any](rows []T) []T {
	if rows == nil {
		return []T{}
	}
	return rows
}

func explicitFlag[T any](fs *flag.FlagSet, name string, value T) *T {
	var result *T
	fs.Visit(func(f *flag.Flag) {
		if f.Name == name {
			result = &value
		}
	})
	return result
}
