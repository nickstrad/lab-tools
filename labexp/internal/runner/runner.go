// Package runner defines the pluggable execution contract, safe argv/env
// template rendering, bounded log capture, and atomic evidence persistence
// shared by all labexp runner backends (local, k8s, k8s-scenario).
package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/parser"
)

// Sentinel errors returned by runners and template/output helpers.
var (
	ErrInvalidRequest     = errors.New("invalid runner request")
	ErrBackendMismatch    = errors.New("experiment backend does not match runner")
	ErrTemplateVar        = errors.New("invalid or unavailable template variable")
	ErrSystemdUnavailable = errors.New("systemd-run cgroup wrapper unavailable")
)

// Request describes a single execution unit dispatched to a Runner backend.
type Request struct {
	RunID              int64
	Repo               domain.Repo
	Experiment         domain.Experiment
	SeedBase           *int64
	SeedCount          *int64
	Duration           time.Duration
	ArtifactDir        string
	StopOnFirstFailure bool
	LogStream          io.Writer
	// Identity is what the engine resolved about the code and labexp build
	// behind this run (plan B7, B13). Runners record it; they do not probe it.
	// When Identity.ArtifactCommit is set, Repo.LocalPath is the bundle dir.
	Identity RunIdentity
	// Cycle and CyclePosition identify the rotation turn (0 when the run is
	// not a rotation turn); they are recorded in manifest.json and result.json.
	Cycle         int64
	CyclePosition int
}

// Validate checks that req is well-formed and matches expectedBackend (when
// non-empty).
func (req Request) Validate(expectedBackend domain.Backend) error {
	if req.RunID <= 0 {
		return fmt.Errorf("%w: run_id must be > 0, got %d", ErrInvalidRequest, req.RunID)
	}
	if err := req.Experiment.Spec.Validate(req.Experiment.Kind, req.Experiment.Backend, req.Experiment.SeedMode); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidRequest, err)
	}
	if expectedBackend != "" && req.Experiment.Backend != expectedBackend {
		return fmt.Errorf("%w: runner expects %q, experiment uses %q", ErrBackendMismatch, expectedBackend, req.Experiment.Backend)
	}
	artDir, err := domain.CleanLine("request.artifact_dir", req.ArtifactDir, domain.MaxPathLen)
	if err != nil || artDir == "" {
		return fmt.Errorf("%w: artifact_dir is required", ErrInvalidRequest)
	}
	if (req.SeedBase == nil) != (req.SeedCount == nil) {
		return fmt.Errorf("%w: seed_base and seed_count must be set together", ErrInvalidRequest)
	}
	if req.SeedBase != nil {
		if err := domain.ValidateSeedRange(*req.SeedBase, *req.SeedCount); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidRequest, err)
		}
	}
	if req.Duration < 0 {
		return fmt.Errorf("%w: duration must be >= 0, got %s", ErrInvalidRequest, req.Duration)
	}
	switch req.Experiment.SeedMode {
	case domain.SeedModeLoop, domain.SeedModeRange:
		if req.SeedBase == nil || req.SeedCount == nil {
			return fmt.Errorf("%w: seed_mode %q requires seed_base and seed_count", ErrInvalidRequest, req.Experiment.SeedMode)
		}
	case domain.SeedModeDuration:
		if req.Duration <= 0 {
			return fmt.Errorf("%w: seed_mode %q requires positive duration", ErrInvalidRequest, req.Experiment.SeedMode)
		}
	case domain.SeedModeNone:
		// Optional seeds/duration already validated above.
	default:
		return fmt.Errorf("%w: unsupported seed_mode %q", ErrInvalidRequest, req.Experiment.SeedMode)
	}
	return nil
}

// Result captures the terminal outcome, parsed metrics, and measured resource
// consumption of an execution.
type Result struct {
	Status       domain.RunStatus
	ExitCode     *int
	Signal       string
	GitCommit    string
	ImageDigest  string
	Toolchain    string
	ResolvedArgv []string
	Parsed       domain.ParseResult
	Resource     domain.RunResource
	StartedAt    time.Time
	FinishedAt   time.Time
}

// OutputParser extracts structured seed counts, failure fingerprints, replay
// commands, and custom metrics from a completed invocation's bounded outputs.
type OutputParser func(kind domain.ParserKind, stdout, stderr []byte, exitCode int, summaryPath string) (domain.ParseResult, error)

// TemplateVars holds the allowlisted placeholder values available during argv
// and env substitution.
type TemplateVars struct {
	Seed        *int64
	SeedBase    *int64
	SeedCount   *int64
	Duration    string
	ArtifactDir string
	WorkDir     string
}

// TemplateRenderer expands safe template placeholders inside a single argv or
// env string without invoking a shell.
type TemplateRenderer func(tmpl string, vars TemplateVars) (string, error)

// Runner executes an experiment request on a specific backend.
//
// Contract for Execute:
//   - Returns a non-nil error only for invalid requests or runner-level
//     persistence/setup failures that prevent recording evidence.
//   - Once execution starts and produces a terminal outcome (passed, failed,
//     incomplete, canceled, or infra_error), Execute persists result.json
//     atomically and returns (Result, nil) with Result.Status.Terminal() == true.
type Runner interface {
	Backend() domain.Backend
	Execute(ctx context.Context, req Request) (Result, error)
}

// DefaultTemplateRenderer expands strictly allowlisted placeholders
// ({{.Seed}}, {{.SeedBase}}, {{.SeedCount}}, {{.Duration}}, {{.ArtifactDir}},
// {{.WorkDir}}) without shell evaluation. Unknown or unclosed placeholders
// return ErrTemplateVar.
func DefaultTemplateRenderer(tmpl string, vars TemplateVars) (string, error) {
	if !strings.Contains(tmpl, "{{") && !strings.Contains(tmpl, "}}") {
		return tmpl, nil
	}
	var out strings.Builder
	out.Grow(len(tmpl))

	i := 0
	for i < len(tmpl) {
		openIdx := strings.Index(tmpl[i:], "{{")
		closeIdx := strings.Index(tmpl[i:], "}}")
		if closeIdx != -1 && (openIdx == -1 || closeIdx < openIdx) {
			return "", fmt.Errorf("%w: unmatched '}}' in %q", ErrTemplateVar, tmpl)
		}
		if openIdx == -1 {
			out.WriteString(tmpl[i:])
			break
		}
		out.WriteString(tmpl[i : i+openIdx])
		exprStart := i + openIdx + 2
		exprEndRel := strings.Index(tmpl[exprStart:], "}}")
		if exprEndRel == -1 {
			return "", fmt.Errorf("%w: unclosed '{{' in %q", ErrTemplateVar, tmpl)
		}
		key := strings.TrimSpace(tmpl[exprStart : exprStart+exprEndRel])
		if strings.Contains(key, "{{") {
			return "", fmt.Errorf("%w: nested '{{' in %q", ErrTemplateVar, tmpl)
		}
		val, err := lookupTemplateVar(key, vars)
		if err != nil {
			return "", err
		}
		out.WriteString(val)
		i = exprStart + exprEndRel + 2
	}
	return out.String(), nil
}

func lookupTemplateVar(key string, vars TemplateVars) (string, error) {
	switch key {
	case ".Seed":
		if vars.Seed == nil {
			return "", fmt.Errorf("%w: {{.Seed}} is not available for this run mode", ErrTemplateVar)
		}
		return strconv.FormatInt(*vars.Seed, 10), nil
	case ".SeedBase":
		if vars.SeedBase == nil {
			return "", fmt.Errorf("%w: {{.SeedBase}} is not available for this run mode", ErrTemplateVar)
		}
		return strconv.FormatInt(*vars.SeedBase, 10), nil
	case ".SeedCount":
		if vars.SeedCount == nil {
			return "", fmt.Errorf("%w: {{.SeedCount}} is not available for this run mode", ErrTemplateVar)
		}
		return strconv.FormatInt(*vars.SeedCount, 10), nil
	case ".Duration":
		if vars.Duration == "" {
			return "", fmt.Errorf("%w: {{.Duration}} is not available for this run mode", ErrTemplateVar)
		}
		return vars.Duration, nil
	case ".ArtifactDir":
		if vars.ArtifactDir == "" {
			return "", fmt.Errorf("%w: {{.ArtifactDir}} is empty", ErrTemplateVar)
		}
		return vars.ArtifactDir, nil
	case ".WorkDir":
		if vars.WorkDir == "" {
			return "", fmt.Errorf("%w: {{.WorkDir}} is empty", ErrTemplateVar)
		}
		return vars.WorkDir, nil
	default:
		return "", fmt.Errorf("%w: unknown placeholder {{%s}}", ErrTemplateVar, key)
	}
}

// RenderArgv resolves every element of argv with renderer (defaulting to
// DefaultTemplateRenderer when nil) and returns a newly allocated slice.
func RenderArgv(argv []string, vars TemplateVars, renderer TemplateRenderer) ([]string, error) {
	if renderer == nil {
		renderer = DefaultTemplateRenderer
	}
	resolved := make([]string, len(argv))
	for i, arg := range argv {
		r, err := renderer(arg, vars)
		if err != nil {
			return nil, fmt.Errorf("render argv[%d]: %w", i, err)
		}
		if _, err := domain.CleanText("resolved argv", r, domain.MaxArgLen); err != nil {
			return nil, fmt.Errorf("render argv[%d]: %w", i, err)
		}
		resolved[i] = r
	}
	return resolved, nil
}

// RenderEnv resolves every value in env with renderer (defaulting to
// DefaultTemplateRenderer when nil) and returns a newly allocated map.
func RenderEnv(env map[string]string, vars TemplateVars, renderer TemplateRenderer) (map[string]string, error) {
	if len(env) == 0 {
		return nil, nil
	}
	if renderer == nil {
		renderer = DefaultTemplateRenderer
	}
	resolved := make(map[string]string, len(env))
	for k, v := range env {
		r, err := renderer(v, vars)
		if err != nil {
			return nil, fmt.Errorf("render env[%q]: %w", k, err)
		}
		if _, err := domain.CleanText("resolved env", r, domain.MaxArgLen); err != nil {
			return nil, fmt.Errorf("render env[%q]: %w", k, err)
		}
		resolved[k] = r
	}
	return resolved, nil
}

// FormatDuration formats a positive run duration concisely (e.g. "5m", "30s",
// "2h", "1m30s") while remaining valid input for time.ParseDuration.
func FormatDuration(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	if d%time.Hour == 0 {
		return fmt.Sprintf("%dh", d/time.Hour)
	}
	if d%time.Minute == 0 {
		return fmt.Sprintf("%dm", d/time.Minute)
	}
	if d < time.Minute && d%time.Second == 0 {
		return fmt.Sprintf("%ds", d/time.Second)
	}
	return d.String()
}

// FormatReplayCmd formats a deterministic, single-line, POSIX-quoted command
// string suitable for human replay and domain.ParseResult.ReplayCmd storage.
func FormatReplayCmd(argv []string, env map[string]string) string {
	var parts []string
	if len(env) > 0 {
		keys := slices.Sorted(maps.Keys(env))
		for _, k := range keys {
			if strings.HasPrefix(k, "LABEXP_") {
				continue
			}
			parts = append(parts, k+"="+shellQuote(env[k]))
		}
	}
	for _, arg := range argv {
		parts = append(parts, shellQuote(arg))
	}
	cmd := strings.Join(parts, " ")
	cmd = strings.ReplaceAll(cmd, "\r", " ")
	cmd = strings.ReplaceAll(cmd, "\n", " ")
	if len(cmd) > domain.MaxTextLen {
		cmd = cmd[:domain.MaxTextLen]
	}
	return cmd
}

func shellQuote(s string) string {
	if s == "" {
		return "''"
	}
	safe := true
	for _, r := range s {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') ||
			r == '/' || r == '.' || r == '_' || r == '-' || r == ':' || r == '=' || r == '+' || r == '@' || r == ',') {
			safe = false
			break
		}
	}
	if safe {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// DefaultOutputParser dispatches to the parser selected by the experiment manifest.
func DefaultOutputParser(kind domain.ParserKind, stdout, stderr []byte, exitCode int, summaryPath string) (domain.ParseResult, error) {
	return parser.Parse(kind, stdout, stderr, exitCode, summaryPath)
}
