// Package labext defines the labext artifact model: the definition a wrapper
// folder carries (artifact.yaml), the descriptor a built bundle carries
// (artifact.json), the tree digest and the pinned-seed check. It performs no
// network access and imports only the standard library and yaml.
//
// The model follows labexp/labext/ARTIFACT-CONTRACT.md. It names no runner.
package labext

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/nickstrad/lab-tools/labexp/internal/yamlcheck"
)

// ErrInvalid is wrapped by every validation failure on external input.
var ErrInvalid = errors.New("invalid artifact definition")

// ErrNotImplemented is wrapped when a definition is valid in the contract but
// needs a form this builder does not build yet.
var ErrNotImplemented = errors.New("not implemented")

// ValidationError lists every problem found in one document.
type ValidationError struct {
	What     string
	Problems []string
}

func (e *ValidationError) Error() string {
	return fmt.Sprintf("%s: %s", e.What, strings.Join(e.Problems, "; "))
}

// Is makes errors.Is(err, ErrInvalid) true.
func (e *ValidationError) Is(target error) bool { return target == ErrInvalid }

type problems []string

func (p *problems) addf(format string, args ...any) { *p = append(*p, fmt.Sprintf(format, args...)) }

func (p problems) err(what string) error {
	if len(p) == 0 {
		return nil
	}
	return &ValidationError{What: what, Problems: append([]string(nil), p...)}
}

const (
	APIVersion     = "labext/v1"
	KindDefinition = "ArtifactDefinition"
	ContractV1     = 1

	FormSource = "source"
	FormBinary = "binary"
	FormImage  = "image"
)

var (
	nameRE   = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)
	envRE    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	flagRE   = regexp.MustCompile(`^-{1,2}[A-Za-z][A-Za-z0-9._-]*$`)
	refRE    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]*$`)
	commitRE = regexp.MustCompile(`^[0-9a-f]{40}$`)
	digestRE = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

// ValidName reports whether s is a legal artifact name (also a directory name).
func ValidName(s string) bool { return nameRE.MatchString(s) }

// ValidCommit reports whether s is a full 40-hex commit id.
func ValidCommit(s string) bool { return commitRE.MatchString(s) }

// Source says where the artifact is built from.
type Source struct {
	Repo string `yaml:"repo" json:"repo"`
	Ref  string `yaml:"ref" json:"ref"`
}

// BuildStub is the documentation-only build block of artifact.yaml. The recipe
// for a form is fixed in code; nothing here is executed.
type BuildStub struct {
	Status string   `yaml:"status,omitempty" json:"status,omitempty"`
	Steps  []string `yaml:"steps,omitempty" json:"steps,omitempty"`
}

// Binding names how one input reaches an entrypoint: exactly one of an
// environment variable, a flag (rendered -name=value) or a bare argument.
type Binding struct {
	Env  string `yaml:"env,omitempty" json:"env,omitempty"`
	Flag string `yaml:"flag,omitempty" json:"flag,omitempty"`
	Arg  bool   `yaml:"arg,omitempty" json:"arg,omitempty"`
}

func (b *Binding) validate(p *problems, where string) {
	n := 0
	if b.Env != "" {
		n++
		if !envRE.MatchString(b.Env) {
			p.addf("%s: env name %q is not a valid variable name", where, b.Env)
		}
	}
	if b.Flag != "" {
		n++
		if !flagRE.MatchString(b.Flag) {
			p.addf("%s: flag %q must look like -name", where, b.Flag)
		}
	}
	if b.Arg {
		n++
	}
	if n != 1 {
		p.addf("%s: a binding is exactly one of env, flag, arg (got %d)", where, n)
	}
}

// Seed describes how an entrypoint takes its seed (contract section 4).
type Seed struct {
	Mode   string   `yaml:"mode" json:"mode"`
	Base   *Binding `yaml:"base,omitempty" json:"base,omitempty"`
	Count  *Binding `yaml:"count,omitempty" json:"count,omitempty"`
	Single *Binding `yaml:"single,omitempty" json:"single,omitempty"`
}

// Range is a numeric legal range for a config entry.
type Range struct {
	Min  int `yaml:"min" json:"min"`
	Max  int `yaml:"max" json:"max"`
	Step int `yaml:"step" json:"step"`
}

// Config is one setting the entrypoint already accepts.
type Config struct {
	Name    string   `yaml:"name" json:"name"`
	Env     string   `yaml:"env,omitempty" json:"env,omitempty"`
	Flag    string   `yaml:"flag,omitempty" json:"flag,omitempty"`
	Arg     bool     `yaml:"arg,omitempty" json:"arg,omitempty"`
	Values  []string `yaml:"values,omitempty" json:"values,omitempty"`
	Range   *Range   `yaml:"range,omitempty" json:"range,omitempty"`
	Default string   `yaml:"default" json:"default"`
}

// Needs lists what the host must supply.
type Needs struct {
	Toolchain string   `yaml:"toolchain,omitempty" json:"toolchain,omitempty"`
	Network   bool     `yaml:"network" json:"network"`
	Services  []string `yaml:"services" json:"services"`
}

// Assertions says how assertions are switched. On/Off hold a map of
// environment variables (mode env) or a list of flags (mode flag).
type Assertions struct {
	Mode string `yaml:"mode" json:"mode"`
	On   any    `yaml:"on,omitempty" json:"on,omitempty"`
	Off  any    `yaml:"off,omitempty" json:"off,omitempty"`
}

// Outputs says what the entrypoint writes (contract section 6).
type Outputs struct {
	Results     string   `yaml:"results" json:"results"`
	Diagnostics *Binding `yaml:"diagnostics" json:"diagnostics"`
	Summary     *Binding `yaml:"summary" json:"summary"`
	TreeWrites  []string `yaml:"treeWrites,omitempty" json:"treeWrites,omitempty"`
}

// Stop says how the entrypoint ends (contract section 8).
type Stop struct {
	Mode string   `yaml:"mode" json:"mode"`
	Path *Binding `yaml:"path,omitempty" json:"path,omitempty"`
}

// Entrypoint is one runnable harness inside the artifact.
type Entrypoint struct {
	Name       string     `yaml:"name" json:"name"`
	Argv       []string   `yaml:"argv" json:"argv"`
	Workdir    string     `yaml:"workdir" json:"workdir"`
	Needs      Needs      `yaml:"needs" json:"needs"`
	Seed       Seed       `yaml:"seed" json:"seed"`
	Config     []Config   `yaml:"config" json:"config"`
	Assertions Assertions `yaml:"assertions" json:"assertions"`
	Outputs    Outputs    `yaml:"outputs" json:"outputs"`
	Stop       Stop       `yaml:"stop" json:"stop"`
	Practices  []string   `yaml:"practices" json:"practices"`
}

var (
	seedModes   = set("range", "single", "duration", "none")
	assertModes = set("always", "env", "flag", "tag", "none")
	resultFmts  = set("go-test-json", "go-fuzz", "summary-json", "pass-fail-lines", "exit-code")
	stopModes   = set("self", "file")
)

func set(v ...string) map[string]bool {
	m := make(map[string]bool, len(v))
	for _, s := range v {
		m[s] = true
	}
	return m
}

func (e *Entrypoint) normalize() {
	if e.Argv == nil {
		e.Argv = []string{}
	}
	if e.Needs.Services == nil {
		e.Needs.Services = []string{}
	}
	if e.Config == nil {
		e.Config = []Config{}
	}
	if e.Practices == nil {
		e.Practices = []string{}
	}
}

func cleanRelative(p string) bool {
	if p == "" || path.IsAbs(p) {
		return false
	}
	c := path.Clean(p)
	return c == p && c != ".." && !strings.HasPrefix(c, "../")
}

func (e *Entrypoint) validate(p *problems, where string) {
	if !nameRE.MatchString(e.Name) {
		p.addf("%s: name %q must match %s", where, e.Name, nameRE)
	}
	if len(e.Argv) == 0 || e.Argv[0] == "" {
		p.addf("%s: argv must be a non-empty list whose first element is a program", where)
	}
	if !cleanRelative(e.Workdir) {
		p.addf("%s: workdir %q must be a clean relative path inside the bundle (\".\" is the root)", where, e.Workdir)
	}
	e.Seed.validate(p, where+".seed")
	cfg := map[string]bool{}
	for i := range e.Config {
		c := &e.Config[i]
		w := fmt.Sprintf("%s.config[%d]", where, i)
		if c.Name == "" {
			p.addf("%s: name is required", w)
		} else if cfg[c.Name] {
			p.addf("%s: duplicate config name %q", w, c.Name)
		}
		cfg[c.Name] = true
		b := Binding{Env: c.Env, Flag: c.Flag, Arg: c.Arg}
		b.validate(p, w)
		hasValues, hasRange := len(c.Values) > 0, c.Range != nil
		if hasValues == hasRange {
			p.addf("%s: exactly one of values or range is required", w)
		}
		if hasRange && (c.Range.Step <= 0 || c.Range.Min > c.Range.Max) {
			p.addf("%s: range needs step > 0 and min <= max", w)
		}
		if hasValues && c.Default != "" && !contains(c.Values, c.Default) {
			p.addf("%s: default %q is not one of values", w, c.Default)
		}
	}
	e.Assertions.validate(p, where+".assertions")
	if !resultFmts[e.Outputs.Results] {
		p.addf("%s.outputs.results: %q is not a contract results format", where, e.Outputs.Results)
	}
	if e.Outputs.Diagnostics != nil {
		e.Outputs.Diagnostics.validate(p, where+".outputs.diagnostics")
	}
	if e.Outputs.Summary != nil {
		e.Outputs.Summary.validate(p, where+".outputs.summary")
	}
	if e.Outputs.Results == "summary-json" && e.Outputs.Summary == nil {
		p.addf("%s.outputs: results summary-json needs a summary binding", where)
	}
	for _, tw := range e.Outputs.TreeWrites {
		if !cleanRelative(tw) {
			p.addf("%s.outputs.treeWrites: %q must be a clean relative path inside the bundle", where, tw)
		}
	}
	switch {
	case !stopModes[e.Stop.Mode]:
		p.addf("%s.stop.mode: %q must be self or file", where, e.Stop.Mode)
	case e.Stop.Mode == "file" && e.Stop.Path == nil:
		p.addf("%s.stop: mode file needs a path binding", where)
	case e.Stop.Mode == "file":
		e.Stop.Path.validate(p, where+".stop.path")
	case e.Stop.Path != nil:
		p.addf("%s.stop: mode self takes no path", where)
	}
	seen := map[string]bool{}
	for _, pr := range e.Practices {
		if pr == "" || seen[pr] {
			p.addf("%s.practices: %q is empty or repeated", where, pr)
		}
		seen[pr] = true
	}
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

func (s *Seed) validate(p *problems, where string) {
	if !seedModes[s.Mode] {
		p.addf("%s.mode: %q must be one of range, single, duration, none", where, s.Mode)
		return
	}
	for _, nb := range []struct {
		n string
		b *Binding
	}{{"base", s.Base}, {"count", s.Count}, {"single", s.Single}} {
		if nb.b != nil {
			nb.b.validate(p, where+"."+nb.n)
		}
	}
	switch s.Mode {
	case "range":
		if s.Base == nil || s.Count == nil {
			p.addf("%s: mode range needs base and count bindings", where)
		}
	case "single":
		if s.Single == nil {
			p.addf("%s: mode single needs a single binding", where)
		}
		if s.Base != nil || s.Count != nil {
			p.addf("%s: mode single takes only a single binding", where)
		}
	case "none":
		if s.Base != nil || s.Count != nil || s.Single != nil {
			p.addf("%s: mode none takes no bindings", where)
		}
	}
}

func (a *Assertions) validate(p *problems, where string) {
	if !assertModes[a.Mode] {
		p.addf("%s.mode: %q must be one of always, env, flag, tag, none", where, a.Mode)
		return
	}
	switch a.Mode {
	case "env":
		for _, side := range []struct {
			n string
			v any
		}{{"on", a.On}, {"off", a.Off}} {
			m, ok := side.v.(map[string]any)
			if !ok {
				p.addf("%s.%s: mode env needs a map of variable to value", where, side.n)
				continue
			}
			for k := range m {
				if !envRE.MatchString(k) {
					p.addf("%s.%s: %q is not a valid variable name", where, side.n, k)
				}
			}
		}
	case "flag":
		for _, side := range []struct {
			n string
			v any
		}{{"on", a.On}, {"off", a.Off}} {
			if _, ok := side.v.([]any); !ok && side.v != nil {
				p.addf("%s.%s: mode flag needs a list of flags", where, side.n)
			}
		}
	default:
		if a.On != nil || a.Off != nil {
			p.addf("%s: mode %s takes no on/off", where, a.Mode)
		}
	}
}

// Definition is a labext/v1 ArtifactDefinition (artifact.yaml): the artifact
// in its own terms, without the per-build fields.
type Definition struct {
	APIVersion  string       `yaml:"apiVersion"`
	Kind        string       `yaml:"kind"`
	Contract    int          `yaml:"contract"`
	Name        string       `yaml:"name"`
	Form        string       `yaml:"form"`
	Source      Source       `yaml:"source"`
	Build       *BuildStub   `yaml:"build,omitempty"`
	Entrypoints []Entrypoint `yaml:"entrypoints"`
}

// ParseDefinition decodes artifact.yaml strictly (unknown fields are
// rejected) and validates it.
func ParseDefinition(data []byte) (Definition, error) {
	if err := yamlcheck.RejectAnchors(data); err != nil {
		return Definition{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	var d Definition
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&d); err != nil {
		if errors.Is(err, io.EOF) {
			return Definition{}, fmt.Errorf("%w: artifact.yaml is empty", ErrInvalid)
		}
		return Definition{}, fmt.Errorf("%w: yaml decode: %v", ErrInvalid, err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return Definition{}, fmt.Errorf("%w: artifact.yaml must contain a single document", ErrInvalid)
	}
	for i := range d.Entrypoints {
		d.Entrypoints[i].normalize()
	}
	if err := d.Validate(); err != nil {
		return Definition{}, err
	}
	return d, nil
}

// Validate checks the definition. Form binary and image are valid contract
// values but are rejected here as Stage 3 work (errors.Is ErrNotImplemented).
func (d *Definition) Validate() error {
	var p problems
	if d.APIVersion != APIVersion {
		p.addf("apiVersion must be %q", APIVersion)
	}
	if d.Kind != KindDefinition {
		p.addf("kind must be %q", KindDefinition)
	}
	if d.Contract != ContractV1 {
		p.addf("contract must be %d (got %d)", ContractV1, d.Contract)
	}
	if !nameRE.MatchString(d.Name) {
		p.addf("name %q must match %s", d.Name, nameRE)
	}
	validateSource(&p, d.Source)
	if len(d.Entrypoints) == 0 {
		p.addf("entrypoints: at least one is required")
	}
	seen := map[string]bool{}
	for i := range d.Entrypoints {
		e := &d.Entrypoints[i]
		if seen[e.Name] {
			p.addf("entrypoints[%d]: duplicate entrypoint name %q", i, e.Name)
		}
		seen[e.Name] = true
		e.validate(&p, fmt.Sprintf("entrypoints[%d] (%s)", i, e.Name))
	}
	if d.Build != nil {
		for _, s := range d.Build.Steps {
			if strings.TrimSpace(s) == "" {
				p.addf("build.steps: empty step")
			}
		}
	}
	switch d.Form {
	case FormSource:
	case FormBinary, FormImage:
		if err := p.err("artifact definition"); err != nil {
			return err
		}
		return fmt.Errorf("%w: form %q is Stage 3 work: %w", ErrNotImplemented, d.Form, ErrInvalid)
	default:
		p.addf("form %q must be source, binary or image", d.Form)
	}
	return p.err("artifact definition")
}

func validateSource(p *problems, s Source) {
	if strings.TrimSpace(s.Repo) == "" || strings.ContainsAny(s.Repo, " \t\n") || strings.HasPrefix(s.Repo, "-") {
		p.addf("source.repo %q must be a non-empty URL or path without spaces and not starting with '-'", s.Repo)
	}
	if !refRE.MatchString(s.Ref) || strings.Contains(s.Ref, "..") || strings.HasSuffix(s.Ref, "/") || strings.HasSuffix(s.Ref, ".lock") {
		p.addf("source.ref %q must be a branch name", s.Ref)
	}
}

// canonicalEntrypoints returns the entrypoints as JSON for equality checks.
func canonicalEntrypoints(e []Entrypoint) ([]byte, error) {
	cp := make([]Entrypoint, len(e))
	copy(cp, e)
	for i := range cp {
		cp[i].normalize()
	}
	return json.Marshal(cp)
}
