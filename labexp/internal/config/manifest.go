package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/labext"
	"github.com/nickstrad/lab-tools/labexp/internal/yamlcheck"
)

// Manifest schema version, size limits, and defaults.
const (
	APIVersionV1           = "labexp/v1"
	MaxManifestBytes       = 1 << 20 // 1 MiB
	MaxManifestExperiments = 256
	DefaultPriority        = 50
	DefaultGitRef          = "main"

	FormatYAML = "yaml"
	FormatJSON = "json"
)

// ErrManifestTooLarge is returned when a manifest input exceeds MaxManifestBytes.
var ErrManifestTooLarge = errors.New("manifest exceeds size limit")

// Manifest is the declarative labexp/v1 YAML/JSON file format describing a
// repository and its experiment definitions.
type Manifest struct {
	APIVersion  string            `yaml:"apiVersion" json:"apiVersion"`
	Repo        RepoInput         `yaml:"repo" json:"repo"`
	Experiments []ExperimentInput `yaml:"experiments" json:"experiments"`
}

// RepoInput is the declarative repository block in a labexp/v1 manifest.
type RepoInput struct {
	Slug      string `yaml:"slug" json:"slug"`
	GitURL    string `yaml:"gitUrl,omitempty" json:"gitUrl,omitempty"`
	LocalPath string `yaml:"localPath,omitempty" json:"localPath,omitempty"`
	// Artifact binds the repo's items to a labext artifact (plan B13) instead
	// of a checkout. ArtifactStore is its store root ("" = default).
	Artifact      string `yaml:"artifact,omitempty" json:"artifact,omitempty"`
	ArtifactStore string `yaml:"artifactStore,omitempty" json:"artifactStore,omitempty"`
	DefaultRef    string `yaml:"defaultRef,omitempty" json:"defaultRef,omitempty"`
}

// ExperimentInput is one declarative experiment entry in a labexp/v1 manifest.
type ExperimentInput struct {
	Slug              string          `yaml:"slug" json:"slug"`
	Kind              string          `yaml:"kind" json:"kind"`
	Backend           string          `yaml:"backend" json:"backend"`
	SeedMode          string          `yaml:"seedMode" json:"seedMode"`
	Enabled           *bool           `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	Priority          *int            `yaml:"priority,omitempty" json:"priority,omitempty"`
	DefaultChunkSize  int             `yaml:"defaultChunkSize,omitempty" json:"defaultChunkSize,omitempty"`
	MinChunkSize      int             `yaml:"minChunkSize,omitempty" json:"minChunkSize,omitempty"`
	MaxChunkSize      int             `yaml:"maxChunkSize,omitempty" json:"maxChunkSize,omitempty"`
	TargetDurationSec int             `yaml:"targetDurationSec,omitempty" json:"targetDurationSec,omitempty"`
	Command           *CommandInput   `yaml:"command,omitempty" json:"command,omitempty"`
	Resources         ResourceInput   `yaml:"resources" json:"resources"`
	Continuous        ContinuousInput `yaml:"continuous,omitempty" json:"continuous,omitempty"`
	Rotation          *RotationInput  `yaml:"rotation,omitempty" json:"rotation,omitempty"`
	Scenario          *ScenarioInput  `yaml:"scenario,omitempty" json:"scenario,omitempty"`
	Interface         *InterfaceInput `yaml:"interface,omitempty" json:"interface,omitempty"`
}

// CommandInput configures command execution for local or k8s backends.
type CommandInput struct {
	Argv              []string          `yaml:"argv" json:"argv"`
	Env               map[string]string `yaml:"env,omitempty" json:"env,omitempty"`
	WorkDir           string            `yaml:"workDir,omitempty" json:"workDir,omitempty"`
	Parser            string            `yaml:"parser" json:"parser"`
	WritableWorkspace bool              `yaml:"writableWorkspace,omitempty" json:"writableWorkspace,omitempty"`
	ExportPaths       []string          `yaml:"exportPaths,omitempty" json:"exportPaths,omitempty"`
	Image             string            `yaml:"image,omitempty" json:"image,omitempty"`
}

// ResourceInput configures estimated and hard resource bounds.
type ResourceInput struct {
	EstCPUMillis int  `yaml:"estCpuMillis" json:"estCpuMillis"`
	EstMemoryMB  int  `yaml:"estMemoryMb" json:"estMemoryMb"`
	MaxMemoryMB  int  `yaml:"maxMemoryMb" json:"maxMemoryMb"`
	TimeoutSec   int  `yaml:"timeoutSec" json:"timeoutSec"`
	Exclusive    bool `yaml:"exclusive,omitempty" json:"exclusive,omitempty"`
}

// ContinuousInput configures continuous seed refill behavior.
type ContinuousInput struct {
	Enabled     bool  `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	Priority    int   `yaml:"priority,omitempty" json:"priority,omitempty"`
	TargetSeeds int64 `yaml:"targetSeeds,omitempty" json:"targetSeeds,omitempty"`
}

// RotationInput opts an item into the daemon's cycle scheduler.
type RotationInput struct {
	Enabled        bool `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	Weight         int  `yaml:"weight,omitempty" json:"weight,omitempty"`
	PerCommit      bool `yaml:"perCommit,omitempty" json:"perCommit,omitempty"`
	MinIntervalSec int  `yaml:"minIntervalSec,omitempty" json:"minIntervalSec,omitempty"`
}

// ScenarioSetupInput configures SUT deployment for a k8s-scenario experiment.
type ScenarioSetupInput struct {
	KustomizeRef        string `yaml:"kustomizeRef,omitempty" json:"kustomizeRef,omitempty"`
	ManifestPath        string `yaml:"manifestPath,omitempty" json:"manifestPath,omitempty"`
	WaitReadyTimeoutSec int    `yaml:"waitReadyTimeoutSec,omitempty" json:"waitReadyTimeoutSec,omitempty"`
}

// ScenarioDriverInput configures a workload or canary container in a scenario.
type ScenarioDriverInput struct {
	Name  string            `yaml:"name" json:"name"`
	Image string            `yaml:"image" json:"image"`
	Argv  []string          `yaml:"argv" json:"argv"`
	Env   map[string]string `yaml:"env,omitempty" json:"env,omitempty"`
}

// ScenarioFaultInput configures a timed fault injection action.
type ScenarioFaultInput struct {
	At       string `yaml:"at" json:"at"`
	Action   string `yaml:"action" json:"action"`
	Selector string `yaml:"selector" json:"selector"`
	Duration string `yaml:"duration,omitempty" json:"duration,omitempty"`
	Replicas *int   `yaml:"replicas,omitempty" json:"replicas,omitempty"`
}

// ScenarioAssertionInput configures a scenario verification assertion.
type ScenarioAssertionInput struct {
	Name   string `yaml:"name" json:"name"`
	Type   string `yaml:"type" json:"type"`
	Driver string `yaml:"driver,omitempty" json:"driver,omitempty"`
	Query  string `yaml:"query,omitempty" json:"query,omitempty"`
}

// ScenarioInput configures a Release-It! soak/fault scenario on k3s.
type ScenarioInput struct {
	Namespace  string                   `yaml:"namespace" json:"namespace"`
	Setup      ScenarioSetupInput       `yaml:"setup" json:"setup"`
	Drivers    []ScenarioDriverInput    `yaml:"drivers" json:"drivers"`
	Faults     []ScenarioFaultInput     `yaml:"faults,omitempty" json:"faults,omitempty"`
	Assertions []ScenarioAssertionInput `yaml:"assertions,omitempty" json:"assertions,omitempty"`
	Teardown   string                   `yaml:"teardown,omitempty" json:"teardown,omitempty"`
}

// InterfaceInput declares the optional repo-interface contract an experiment's
// command implements. It is validated and persisted only.
type InterfaceInput struct {
	Version      int              `yaml:"version" json:"version"`
	Capabilities []string         `yaml:"capabilities" json:"capabilities"`
	Assertions   *AssertionsInput `yaml:"assertions,omitempty" json:"assertions,omitempty"`
	Knobs        []KnobInput      `yaml:"knobs,omitempty" json:"knobs,omitempty"`
}

// AssertionsInput configures how runtime assertions are switched on or off.
type AssertionsInput struct {
	Mode string              `yaml:"mode" json:"mode"`
	Env  *AssertionEnvInput  `yaml:"env,omitempty" json:"env,omitempty"`
	Tag  *AssertionTagInput  `yaml:"tag,omitempty" json:"tag,omitempty"`
	Flag *AssertionFlagInput `yaml:"flag,omitempty" json:"flag,omitempty"`
}

// AssertionEnvInput switches assertions via environment variables.
type AssertionEnvInput struct {
	On  map[string]string `yaml:"on" json:"on"`
	Off map[string]string `yaml:"off,omitempty" json:"off,omitempty"`
}

// AssertionTagInput switches assertions via Go build tag lists.
type AssertionTagInput struct {
	On  string `yaml:"on,omitempty" json:"on,omitempty"`
	Off string `yaml:"off,omitempty" json:"off,omitempty"`
}

// AssertionFlagInput switches assertions via extra argv flags.
type AssertionFlagInput struct {
	On  []string `yaml:"on" json:"on"`
	Off []string `yaml:"off,omitempty" json:"off,omitempty"`
}

// KnobInput declares one tunable config knob (values or range).
type KnobInput struct {
	Name   string          `yaml:"name" json:"name"`
	Values []string        `yaml:"values,omitempty" json:"values,omitempty"`
	Range  *KnobRangeInput `yaml:"range,omitempty" json:"range,omitempty"`
}

// KnobRangeInput declares a numeric knob range.
type KnobRangeInput struct {
	Min  float64 `yaml:"min" json:"min"`
	Max  float64 `yaml:"max" json:"max"`
	Step float64 `yaml:"step" json:"step"`
}

// LoadFile reads and validates a labexp/v1 manifest from path, enforcing
// MaxManifestBytes and inferring format from the file extension when known.
func LoadFile(path string) (Manifest, error) {
	f, err := os.Open(path)
	if err != nil {
		return Manifest{}, fmt.Errorf("open manifest %q: %w", path, err)
	}
	defer func() { _ = f.Close() }()

	data, err := io.ReadAll(io.LimitReader(f, MaxManifestBytes+1))
	if err != nil {
		return Manifest{}, fmt.Errorf("read manifest %q: %w", path, err)
	}
	if len(data) > MaxManifestBytes {
		return Manifest{}, fmt.Errorf("%w: manifest %q exceeds %d bytes", ErrManifestTooLarge, path, MaxManifestBytes)
	}

	format := ""
	switch strings.ToLower(filepath.Ext(path)) {
	case ".json":
		format = FormatJSON
	case ".yaml", ".yml":
		format = FormatYAML
	}

	m, err := Parse(data, format)
	if err != nil {
		return Manifest{}, fmt.Errorf("parse manifest %q: %w", path, err)
	}
	return m, nil
}

// Parse decodes and validates a labexp/v1 manifest from YAML or JSON.
// When format is empty, JSON is selected if the trimmed payload is a JSON
// object; otherwise YAML is used. Unknown fields and trailing documents are
// strictly rejected.
func Parse(data []byte, format string) (Manifest, error) {
	if len(data) > MaxManifestBytes {
		return Manifest{}, fmt.Errorf("%w: %d bytes > max %d", ErrManifestTooLarge, len(data), MaxManifestBytes)
	}
	if !utf8.Valid(data) {
		return Manifest{}, fmt.Errorf("%w: manifest is not valid UTF-8", domain.ErrInvalid)
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return Manifest{}, fmt.Errorf("%w: manifest is empty", domain.ErrInvalid)
	}

	resolvedFormat := strings.ToLower(strings.TrimSpace(format))
	if resolvedFormat == "" {
		if trimmed[0] == '{' && json.Valid(trimmed) {
			resolvedFormat = FormatJSON
		} else {
			resolvedFormat = FormatYAML
		}
	}

	var m Manifest
	switch resolvedFormat {
	case FormatJSON:
		if err := decodeJSONStrict(trimmed, &m); err != nil {
			return Manifest{}, err
		}
	case FormatYAML, "yml":
		if err := decodeYAMLStrict(trimmed, &m); err != nil {
			return Manifest{}, err
		}
	default:
		return Manifest{}, fmt.Errorf("%w: unsupported manifest format %q", domain.ErrInvalid, format)
	}

	m.normalize()
	if err := m.Validate(); err != nil {
		return Manifest{}, err
	}
	return m, nil
}

func (m *Manifest) normalize() {
	for i := range m.Experiments {
		exp := &m.Experiments[i]
		if exp.Command != nil {
			if len(exp.Command.Env) == 0 {
				exp.Command.Env = nil
			}
			if len(exp.Command.ExportPaths) == 0 {
				exp.Command.ExportPaths = nil
			}
			if len(exp.Command.Argv) == 0 && exp.Command.Env == nil && exp.Command.WorkDir == "" &&
				exp.Command.Parser == "" && !exp.Command.WritableWorkspace && exp.Command.ExportPaths == nil &&
				exp.Command.Image == "" {
				exp.Command = nil
			}
		}
		if exp.Scenario != nil {
			for j := range exp.Scenario.Drivers {
				if len(exp.Scenario.Drivers[j].Env) == 0 {
					exp.Scenario.Drivers[j].Env = nil
				}
			}
			if len(exp.Scenario.Faults) == 0 {
				exp.Scenario.Faults = nil
			}
			if len(exp.Scenario.Assertions) == 0 {
				exp.Scenario.Assertions = nil
			}
		}
		if exp.Interface != nil {
			exp.Interface.normalize()
		}
	}
}

// normalize maps empty collections to nil so YAML/JSON round-trips are stable.
func (in *InterfaceInput) normalize() {
	if len(in.Capabilities) == 0 {
		in.Capabilities = nil
	}
	if len(in.Knobs) == 0 {
		in.Knobs = nil
	}
	for i := range in.Knobs {
		if len(in.Knobs[i].Values) == 0 {
			in.Knobs[i].Values = nil
		}
	}
	if a := in.Assertions; a != nil {
		if a.Env != nil {
			if len(a.Env.On) == 0 {
				a.Env.On = nil
			}
			if len(a.Env.Off) == 0 {
				a.Env.Off = nil
			}
		}
		if a.Flag != nil {
			if len(a.Flag.On) == 0 {
				a.Flag.On = nil
			}
			if len(a.Flag.Off) == 0 {
				a.Flag.Off = nil
			}
		}
	}
}

func decodeJSONStrict(data []byte, dst *Manifest) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("%w: json decode: %v", domain.ErrInvalid, err)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return fmt.Errorf("%w: json manifest must contain a single object without trailing data", domain.ErrInvalid)
	}
	return nil
}

func decodeYAMLStrict(data []byte, dst *Manifest) error {
	if err := yamlcheck.RejectAnchors(data); err != nil {
		return fmt.Errorf("%w: %w", domain.ErrInvalid, err)
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(dst); err != nil {
		if errors.Is(err, io.EOF) {
			return fmt.Errorf("%w: yaml manifest is empty", domain.ErrInvalid)
		}
		return fmt.Errorf("%w: yaml decode: %v", domain.ErrInvalid, err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return fmt.Errorf("%w: yaml manifest must contain a single document", domain.ErrInvalid)
	}
	return nil
}

// EncodeYAML validates m and encodes it as canonical YAML.
func EncodeYAML(m Manifest) ([]byte, error) {
	if err := m.Validate(); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(m); err != nil {
		_ = enc.Close()
		return nil, fmt.Errorf("encode yaml: %w", err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("close yaml encoder: %w", err)
	}
	if buf.Len() > MaxManifestBytes {
		return nil, fmt.Errorf("%w: encoded yaml is %d bytes", ErrManifestTooLarge, buf.Len())
	}
	return buf.Bytes(), nil
}

// EncodeJSON validates m and encodes it as canonical indented JSON.
func EncodeJSON(m Manifest) ([]byte, error) {
	if err := m.Validate(); err != nil {
		return nil, err
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode json: %w", err)
	}
	b = append(b, '\n')
	if len(b) > MaxManifestBytes {
		return nil, fmt.Errorf("%w: encoded json is %d bytes", ErrManifestTooLarge, len(b))
	}
	return b, nil
}

// Validate checks manifest schema version, repo fields, experiment specs,
// duplicate slugs, and strict template safety without mutating m.
func (m Manifest) Validate() error {
	_, _, err := m.convert(0)
	return err
}

// ToDomain validates and converts m into a domain.Repo (ID=0) and
// []domain.Experiment (RepoID=0, RepoSlug set). All experiment invariants other
// than RepoID are validated before returning.
func (m Manifest) ToDomain() (domain.Repo, []domain.Experiment, error) {
	repo, exps, err := m.convert(0)
	if err != nil {
		return domain.Repo{}, nil, err
	}
	domain.Assert(repo.Validate() == nil, "Manifest.ToDomain produced invalid repo")
	for _, exp := range exps {
		check := exp
		check.RepoID = 1
		domain.Assertf(check.Validate() == nil, "Manifest.ToDomain produced invalid experiment %q", exp.Slug)
	}
	return repo, exps, nil
}

// ToDomainWithRepoID validates and converts m into a domain.Repo and
// []domain.Experiment bound to repoID (> 0), verifying every domain.Experiment
// passes Validate().
func (m Manifest) ToDomainWithRepoID(repoID int64) (domain.Repo, []domain.Experiment, error) {
	if repoID <= 0 {
		return domain.Repo{}, nil, fmt.Errorf("%w: repoID must be > 0, got %d", domain.ErrInvalid, repoID)
	}
	repo, exps, err := m.convert(repoID)
	if err != nil {
		return domain.Repo{}, nil, err
	}
	domain.Assert(repo.Validate() == nil, "Manifest.ToDomainWithRepoID produced invalid repo")
	for _, exp := range exps {
		domain.Assertf(exp.Validate() == nil, "Manifest.ToDomainWithRepoID produced invalid experiment %q", exp.Slug)
	}
	return repo, exps, nil
}

func (m Manifest) convert(repoID int64) (domain.Repo, []domain.Experiment, error) {
	if m.APIVersion != APIVersionV1 {
		return domain.Repo{}, nil, fmt.Errorf("%w: apiVersion must be %q, got %q", domain.ErrInvalid, APIVersionV1, m.APIVersion)
	}

	repoSlug, err := domain.ParseSlug(m.Repo.Slug)
	if err != nil {
		return domain.Repo{}, nil, fmt.Errorf("repo.slug: %w", err)
	}
	defaultRef := m.Repo.DefaultRef
	if defaultRef == "" {
		defaultRef = DefaultGitRef
	}
	repo := domain.Repo{
		ID:            repoID,
		Slug:          repoSlug,
		GitURL:        m.Repo.GitURL,
		LocalPath:     m.Repo.LocalPath,
		Artifact:      m.Repo.Artifact,
		ArtifactStore: m.Repo.ArtifactStore,
		DefaultRef:    defaultRef,
		MetadataJSON:  json.RawMessage(`{}`),
	}
	if err := repo.Validate(); err != nil {
		return domain.Repo{}, nil, fmt.Errorf("repo: %w", err)
	}
	if repo.Artifact != "" && !labext.ValidName(repo.Artifact) {
		return domain.Repo{}, nil, fmt.Errorf("%w: repo.artifact %q is not a valid artifact name", domain.ErrInvalid, repo.Artifact)
	}
	if repo.Artifact != "" && repo.ArtifactStore != "" && !filepath.IsAbs(repo.ArtifactStore) {
		return domain.Repo{}, nil, fmt.Errorf("%w: repo.artifactStore %q must be an absolute path", domain.ErrInvalid, repo.ArtifactStore)
	}

	if len(m.Experiments) == 0 {
		return domain.Repo{}, nil, fmt.Errorf("%w: manifest must define at least one experiment", domain.ErrInvalid)
	}
	if len(m.Experiments) > MaxManifestExperiments {
		return domain.Repo{}, nil, fmt.Errorf("%w: manifest has %d experiments, max is %d", domain.ErrInvalid, len(m.Experiments), MaxManifestExperiments)
	}

	seen := make(map[string]struct{}, len(m.Experiments))
	exps := make([]domain.Experiment, 0, len(m.Experiments))
	for i, in := range m.Experiments {
		exp, err := convertExperiment(in, repoID, repoSlug)
		if err != nil {
			return domain.Repo{}, nil, fmt.Errorf("experiments[%d] (%q): %w", i, in.Slug, err)
		}
		key := exp.Slug.String()
		if _, dup := seen[key]; dup {
			return domain.Repo{}, nil, fmt.Errorf("%w: duplicate experiment slug %q", domain.ErrInvalid, key)
		}
		seen[key] = struct{}{}
		exps = append(exps, exp)
		// V9: a local item runs from exactly one of an artifact or a checkout.
		if exp.Backend == domain.BackendLocal && repo.Artifact == "" && repo.LocalPath == "" {
			return domain.Repo{}, nil, fmt.Errorf("%w: experiments[%d] (%q) uses backend local: set exactly one of repo.artifact or repo.localPath", domain.ErrInvalid, i, in.Slug)
		}
	}
	return repo, exps, nil
}

func convertExperiment(in ExperimentInput, repoID int64, repoSlug domain.Slug) (domain.Experiment, error) {
	slug, err := domain.ParseSlug(in.Slug)
	if err != nil {
		return domain.Experiment{}, fmt.Errorf("slug: %w", err)
	}
	kind, err := domain.ParseExperimentKind(in.Kind)
	if err != nil {
		return domain.Experiment{}, fmt.Errorf("kind: %w", err)
	}
	backend, err := domain.ParseBackend(in.Backend)
	if err != nil {
		return domain.Experiment{}, fmt.Errorf("backend: %w", err)
	}
	seedMode, err := domain.ParseSeedMode(in.SeedMode)
	if err != nil {
		return domain.Experiment{}, fmt.Errorf("seedMode: %w", err)
	}

	var cmd domain.CommandSpec
	if in.Command != nil {
		parserKind := domain.ParserKind(in.Command.Parser)
		if in.Command.Parser != "" {
			parsed, err := domain.ParseParserKind(in.Command.Parser)
			if err != nil {
				return domain.Experiment{}, fmt.Errorf("command.parser: %w", err)
			}
			parserKind = parsed
		}
		cmd = domain.CommandSpec{
			Argv:              cloneStrings(in.Command.Argv),
			Env:               cloneStringMap(in.Command.Env),
			WorkDir:           in.Command.WorkDir,
			Parser:            parserKind,
			WritableWorkspace: in.Command.WritableWorkspace,
			ExportPaths:       cloneStrings(in.Command.ExportPaths),
			Image:             in.Command.Image,
		}
		for k := range in.Command.Env {
			if strings.HasPrefix(k, "LABEXP_") {
				return domain.Experiment{}, fmt.Errorf("%w: command.env key %q uses the reserved LABEXP_ prefix (labexp sets these itself)", domain.ErrInvalid, k)
			}
		}
	}

	var scen *domain.ScenarioSpec
	if in.Scenario != nil {
		scen = convertScenario(in.Scenario)
	}

	spec := domain.ExperimentSpec{
		DefaultChunkSize:  in.DefaultChunkSize,
		MinChunkSize:      in.MinChunkSize,
		MaxChunkSize:      in.MaxChunkSize,
		TargetDurationSec: in.TargetDurationSec,
		Command:           cmd,
		Resources: domain.ResourceSpec{
			EstCPUMillis: in.Resources.EstCPUMillis,
			EstMemoryMB:  in.Resources.EstMemoryMB,
			MaxMemoryMB:  in.Resources.MaxMemoryMB,
			TimeoutSec:   in.Resources.TimeoutSec,
			Exclusive:    in.Resources.Exclusive,
		},
		Continuous: domain.ContinuousSpec{
			Enabled:     in.Continuous.Enabled,
			Priority:    in.Continuous.Priority,
			TargetSeeds: in.Continuous.TargetSeeds,
		},
		Scenario:  scen,
		Interface: convertInterface(in.Interface),
	}
	if r := in.Rotation; r != nil {
		spec.Rotation = &domain.RotationSpec{Enabled: r.Enabled, Weight: r.Weight, PerCommit: r.PerCommit, MinIntervalSec: r.MinIntervalSec}
	}

	if err := spec.Validate(kind, backend, seedMode); err != nil {
		return domain.Experiment{}, err
	}
	if err := ValidateTemplates(spec, seedMode); err != nil {
		return domain.Experiment{}, err
	}

	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	priority := DefaultPriority
	if in.Priority != nil {
		if *in.Priority < 0 || *in.Priority > domain.MaxPriority {
			return domain.Experiment{}, fmt.Errorf("%w: priority %d outside [0, %d]", domain.ErrInvalid, *in.Priority, domain.MaxPriority)
		}
		priority = *in.Priority
	} else if in.Continuous.Priority > 0 {
		priority = in.Continuous.Priority
	}

	return domain.Experiment{
		RepoID:     repoID,
		RepoSlug:   repoSlug,
		Slug:       slug,
		Kind:       kind,
		Backend:    backend,
		SeedMode:   seedMode,
		Spec:       spec,
		Enabled:    enabled,
		Priority:   priority,
		Exclusive:  spec.Resources.Exclusive,
		SeedCursor: 1,
		SeedTarget: spec.Continuous.TargetSeeds,
	}, nil
}

func convertScenario(in *ScenarioInput) *domain.ScenarioSpec {
	drivers := make([]domain.ScenarioDriver, len(in.Drivers))
	for i, d := range in.Drivers {
		drivers[i] = domain.ScenarioDriver{
			Name:  d.Name,
			Image: d.Image,
			Argv:  cloneStrings(d.Argv),
			Env:   cloneStringMap(d.Env),
		}
	}
	var faults []domain.ScenarioFault
	if len(in.Faults) > 0 {
		faults = make([]domain.ScenarioFault, len(in.Faults))
		for i, f := range in.Faults {
			var rep *int
			if f.Replicas != nil {
				v := *f.Replicas
				rep = &v
			}
			faults[i] = domain.ScenarioFault{
				At:       f.At,
				Action:   f.Action,
				Selector: f.Selector,
				Duration: f.Duration,
				Replicas: rep,
			}
		}
	}
	var assertions []domain.ScenarioAssertion
	if len(in.Assertions) > 0 {
		assertions = make([]domain.ScenarioAssertion, len(in.Assertions))
		for i, a := range in.Assertions {
			assertions[i] = domain.ScenarioAssertion{
				Name:   a.Name,
				Type:   a.Type,
				Driver: a.Driver,
				Query:  a.Query,
			}
		}
	}
	return &domain.ScenarioSpec{
		Namespace: in.Namespace,
		Setup: domain.ScenarioSetup{
			KustomizeRef:        in.Setup.KustomizeRef,
			ManifestPath:        in.Setup.ManifestPath,
			WaitReadyTimeoutSec: in.Setup.WaitReadyTimeoutSec,
		},
		Drivers:    drivers,
		Faults:     faults,
		Assertions: assertions,
		Teardown:   in.Teardown,
	}
}

func convertInterface(in *InterfaceInput) *domain.InterfaceSpec {
	if in == nil {
		return nil
	}
	out := &domain.InterfaceSpec{Version: in.Version}
	if in.Capabilities != nil {
		out.Capabilities = make([]domain.Capability, len(in.Capabilities))
		for i, c := range in.Capabilities {
			out.Capabilities[i] = domain.Capability(c)
		}
	}
	if a := in.Assertions; a != nil {
		as := &domain.AssertionsSpec{Mode: domain.AssertionMode(a.Mode)}
		if a.Env != nil {
			as.Env = &domain.AssertionEnvSpec{On: cloneStringMap(a.Env.On), Off: cloneStringMap(a.Env.Off)}
		}
		if a.Tag != nil {
			as.Tag = &domain.AssertionTagSpec{On: a.Tag.On, Off: a.Tag.Off}
		}
		if a.Flag != nil {
			as.Flag = &domain.AssertionFlagSpec{On: cloneStrings(a.Flag.On), Off: cloneStrings(a.Flag.Off)}
		}
		out.Assertions = as
	}
	if in.Knobs != nil {
		out.Knobs = make([]domain.KnobSpec, len(in.Knobs))
		for i, k := range in.Knobs {
			ks := domain.KnobSpec{Name: k.Name, Values: cloneStrings(k.Values)}
			if k.Range != nil {
				ks.Range = &domain.KnobRange{Min: k.Range.Min, Max: k.Range.Max, Step: k.Range.Step}
			}
			out.Knobs[i] = ks
		}
	}
	return out
}

func cloneStrings(src []string) []string {
	if src == nil {
		return nil
	}
	out := make([]string, len(src))
	copy(out, src)
	return out
}

func cloneStringMap(src map[string]string) map[string]string {
	if src == nil {
		return nil
	}
	out := make(map[string]string, len(src))
	maps.Copy(out, src)
	return out
}
