// Package config loads, validates, encodes, and renders declarative labexp/v1
// experiment manifests from YAML and canonical JSON.
package config

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
)

// ErrInvalidTemplate indicates a disallowed, malformed, or out-of-mode
// placeholder expression in an experiment template string.
var ErrInvalidTemplate = errors.New("invalid template")

// Allowed template placeholder names. Only the exact forms {{.<Name>}} are
// accepted; arbitrary text/template actions, pipelines, and functions are
// strictly rejected.
const (
	VarSeed        = "Seed"
	VarSeedBase    = "SeedBase"
	VarSeedCount   = "SeedCount"
	VarDuration    = "Duration"
	VarArtifactDir = "ArtifactDir"
	VarWorkDir     = "WorkDir"
)

// TemplateVars supplies concrete values when rendering validated argv/env
// templates for an experiment run.
type TemplateVars struct {
	Seed        int64
	SeedBase    int64
	SeedCount   int64
	Duration    string
	ArtifactDir string
	WorkDir     string
}

type templateToken struct {
	literal string
	varName string // empty for literal segments
}

func templateErr(format string, args ...any) error {
	return fmt.Errorf("%w: %w: %s", domain.ErrInvalid, ErrInvalidTemplate, fmt.Sprintf(format, args...))
}

func parseTemplate(s string) ([]templateToken, error) {
	if !utf8.ValidString(s) {
		return nil, templateErr("template string is not valid UTF-8")
	}
	if strings.ContainsRune(s, 0) {
		return nil, templateErr("template string contains NUL byte")
	}

	var tokens []templateToken
	rest := s
	for len(rest) > 0 {
		openIdx := strings.Index(rest, "{{")
		closeIdx := strings.Index(rest, "}}")

		if closeIdx >= 0 && (openIdx < 0 || closeIdx < openIdx) {
			return nil, templateErr("unmatched closing delimiter '}}' in %q", s)
		}
		if openIdx < 0 {
			tokens = append(tokens, templateToken{literal: rest})
			break
		}
		if openIdx > 0 {
			tokens = append(tokens, templateToken{literal: rest[:openIdx]})
		}
		afterOpen := rest[openIdx+2:]
		endIdx := strings.Index(afterOpen, "}}")
		if endIdx < 0 {
			return nil, templateErr("unclosed template delimiter '{{' in %q", s)
		}
		inner := afterOpen[:endIdx]
		if strings.ContainsAny(inner, "{}") {
			return nil, templateErr("nested or malformed delimiter inside '{{%s}}'", inner)
		}
		name, ok := lookupAllowedVar(inner)
		if !ok {
			return nil, templateErr("disallowed template expression '{{%s}}'", inner)
		}
		tokens = append(tokens, templateToken{varName: name})
		rest = afterOpen[endIdx+2:]
	}
	return tokens, nil
}

func lookupAllowedVar(inner string) (string, bool) {
	switch inner {
	case ".Seed":
		return VarSeed, true
	case ".SeedBase":
		return VarSeedBase, true
	case ".SeedCount":
		return VarSeedCount, true
	case ".Duration":
		return VarDuration, true
	case ".ArtifactDir":
		return VarArtifactDir, true
	case ".WorkDir":
		return VarWorkDir, true
	default:
		return "", false
	}
}

// ExtractPlaceholders parses s with the strict placeholder grammar and returns
// the ordered list of referenced variable names (without leading dot).
func ExtractPlaceholders(s string) ([]string, error) {
	tokens, err := parseTemplate(s)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, tok := range tokens {
		if tok.varName != "" {
			names = append(names, tok.varName)
		}
	}
	return names, nil
}

func allowedForMode(seedMode domain.SeedMode, isScenario bool) map[string]bool {
	allowed := map[string]bool{
		VarArtifactDir: true,
		VarWorkDir:     true,
	}
	switch seedMode {
	case domain.SeedModeNone:
		// Only ArtifactDir and WorkDir for commands.
	case domain.SeedModeLoop:
		allowed[VarSeed] = true
		allowed[VarSeedBase] = true
		allowed[VarSeedCount] = true
	case domain.SeedModeRange:
		allowed[VarSeedBase] = true
		allowed[VarSeedCount] = true
	case domain.SeedModeDuration:
		allowed[VarDuration] = true
	default:
		domain.Assertf(false, "unhandled seedMode %q", seedMode)
	}
	if isScenario {
		allowed[VarSeed] = true
	}
	return allowed
}

func validateTemplateString(field, s string, allowed map[string]bool, seedMode domain.SeedMode) error {
	names, err := ExtractPlaceholders(s)
	if err != nil {
		return fmt.Errorf("%s: %w", field, err)
	}
	for _, name := range names {
		if !allowed[name] {
			return templateErr("%s: placeholder {{.%s}} is not allowed for seedMode %q", field, name, seedMode)
		}
	}
	return nil
}

func rejectTemplatesInKey(field, key string) error {
	if strings.Contains(key, "{{") || strings.Contains(key, "}}") {
		return templateErr("%s %q must not contain template delimiters", field, key)
	}
	return nil
}

// ValidateTemplates verifies that every template string in spec uses only
// permitted placeholders compatible with seedMode.
func ValidateTemplates(spec domain.ExperimentSpec, seedMode domain.SeedMode) error {
	if !seedMode.Valid() {
		return fmt.Errorf("%w: unknown seed mode %q", domain.ErrInvalid, seedMode)
	}

	cmdAllowed := allowedForMode(seedMode, false)
	for i, arg := range spec.Command.Argv {
		if err := validateTemplateString(fmt.Sprintf("command.argv[%d]", i), arg, cmdAllowed, seedMode); err != nil {
			return err
		}
	}
	for _, k := range slices.Sorted(maps.Keys(spec.Command.Env)) {
		if err := rejectTemplatesInKey("command.env key", k); err != nil {
			return err
		}
		if err := validateTemplateString(fmt.Sprintf("command.env[%q]", k), spec.Command.Env[k], cmdAllowed, seedMode); err != nil {
			return err
		}
	}
	if spec.Command.WorkDir != "" {
		if err := validateTemplateString("command.workDir", spec.Command.WorkDir, cmdAllowed, seedMode); err != nil {
			return err
		}
	}

	if spec.Scenario != nil {
		scenAllowed := allowedForMode(seedMode, true)
		for i, d := range spec.Scenario.Drivers {
			for j, arg := range d.Argv {
				field := fmt.Sprintf("scenario.drivers[%d].argv[%d]", i, j)
				if err := validateTemplateString(field, arg, scenAllowed, seedMode); err != nil {
					return err
				}
			}
			for _, k := range slices.Sorted(maps.Keys(d.Env)) {
				if err := rejectTemplatesInKey(fmt.Sprintf("scenario.drivers[%d].env key", i), k); err != nil {
					return err
				}
				field := fmt.Sprintf("scenario.drivers[%d].env[%q]", i, k)
				if err := validateTemplateString(field, d.Env[k], scenAllowed, seedMode); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func resolveVar(name string, vars TemplateVars) (string, error) {
	switch name {
	case VarSeed:
		if vars.Seed <= 0 {
			return "", templateErr("{{.Seed}} requires Seed > 0, got %d", vars.Seed)
		}
		return strconv.FormatInt(vars.Seed, 10), nil
	case VarSeedBase:
		if vars.SeedBase <= 0 {
			return "", templateErr("{{.SeedBase}} requires SeedBase > 0, got %d", vars.SeedBase)
		}
		return strconv.FormatInt(vars.SeedBase, 10), nil
	case VarSeedCount:
		if vars.SeedCount <= 0 {
			return "", templateErr("{{.SeedCount}} requires SeedCount > 0, got %d", vars.SeedCount)
		}
		return strconv.FormatInt(vars.SeedCount, 10), nil
	case VarDuration:
		v, err := domain.CleanLine("template.Duration", vars.Duration, domain.MaxLineLen)
		if err != nil || v == "" {
			return "", templateErr("{{.Duration}} requires a non-empty single-line Duration")
		}
		return v, nil
	case VarArtifactDir:
		v, err := domain.CleanLine("template.ArtifactDir", vars.ArtifactDir, domain.MaxPathLen)
		if err != nil || v == "" {
			return "", templateErr("{{.ArtifactDir}} requires a non-empty single-line ArtifactDir")
		}
		return v, nil
	case VarWorkDir:
		v, err := domain.CleanLine("template.WorkDir", vars.WorkDir, domain.MaxPathLen)
		if err != nil || v == "" {
			return "", templateErr("{{.WorkDir}} requires a non-empty single-line WorkDir")
		}
		return v, nil
	default:
		domain.Assertf(false, "unhandled allowed template variable %q", name)
		return "", templateErr("unknown variable %q", name)
	}
}

// RenderString performs a single-pass, safe substitution of allowed
// placeholders in s using vars. Substituted values are never re-parsed.
func RenderString(s string, vars TemplateVars) (string, error) {
	tokens, err := parseTemplate(s)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, tok := range tokens {
		if tok.varName == "" {
			b.WriteString(tok.literal)
			continue
		}
		val, err := resolveVar(tok.varName, vars)
		if err != nil {
			return "", err
		}
		b.WriteString(val)
	}
	out := b.String()
	if len(out) > domain.MaxArgLen {
		return "", templateErr("rendered value exceeds %d bytes", domain.MaxArgLen)
	}
	return out, nil
}

// RenderArgv renders every element of argv into a freshly allocated slice.
func RenderArgv(argv []string, vars TemplateVars) ([]string, error) {
	if len(argv) > domain.MaxArgvItems {
		return nil, fmt.Errorf("%w: argv has %d items, max is %d", domain.ErrInvalid, len(argv), domain.MaxArgvItems)
	}
	if argv == nil {
		return nil, nil
	}
	out := make([]string, len(argv))
	for i, arg := range argv {
		rendered, err := RenderString(arg, vars)
		if err != nil {
			return nil, fmt.Errorf("argv[%d]: %w", i, err)
		}
		out[i] = rendered
	}
	return out, nil
}

// RenderEnv renders every value of env into a freshly allocated map.
func RenderEnv(env map[string]string, vars TemplateVars) (map[string]string, error) {
	if len(env) > domain.MaxEnvEntries {
		return nil, fmt.Errorf("%w: env has %d entries, max is %d", domain.ErrInvalid, len(env), domain.MaxEnvEntries)
	}
	if env == nil {
		return nil, nil
	}
	out := make(map[string]string, len(env))
	for _, k := range slices.Sorted(maps.Keys(env)) {
		if k == "" || strings.ContainsAny(k, "=\x00\r\n") {
			return nil, fmt.Errorf("%w: env key %q is invalid", domain.ErrInvalid, k)
		}
		if err := rejectTemplatesInKey("env key", k); err != nil {
			return nil, err
		}
		rendered, err := RenderString(env[k], vars)
		if err != nil {
			return nil, fmt.Errorf("env[%q]: %w", k, err)
		}
		out[k] = rendered
	}
	return out, nil
}
