// Package lint implements `labexp lint`: static checks on wrapper manifests,
// the labext queue and the artifact definitions they bind to (INTERFACE.md
// section 8: V1, V2, V4, V7, V8, V10, V11). It never touches the store.
package lint

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/config"
	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/labext"
	"github.com/nickstrad/lab-tools/labexp/internal/yamlcheck"
)

// Severity of a finding. Errors fail the lint; warnings fail it only with --strict.
type Severity string

const (
	Error   Severity = "error"
	Warning Severity = "warning"
)

// Finding is one problem.
type Finding struct {
	Severity Severity `json:"severity"`
	Code     string   `json:"code"`
	Where    string   `json:"where"`
	Message  string   `json:"message"`
}

// Item is the informational report for one wrapped experiment.
type Item struct {
	Item         string   `json:"item"`
	Level        string   `json:"level"`
	Capabilities []string `json:"capabilities"`
	Listed       bool     `json:"listed"`
}

// Report is the result of a lint run.
type Report struct {
	Source   string    `json:"source"`
	Errors   int       `json:"errors"`
	Warnings int       `json:"warnings"`
	Findings []Finding `json:"findings"`
	Items    []Item    `json:"items"`
}

// Failed reports whether the lint should exit nonzero.
func (r Report) Failed(strict bool) bool {
	return r.Errors > 0 || (strict && r.Warnings > 0)
}

func (r *Report) add(sev Severity, code, where, format string, args ...any) {
	r.Findings = append(r.Findings, Finding{Severity: sev, Code: code, Where: where, Message: fmt.Sprintf(format, args...)})
	if sev == Error {
		r.Errors++
	} else {
		r.Warnings++
	}
}

func newReport(source string) *Report {
	return &Report{Source: source, Findings: []Finding{}, Items: []Item{}}
}

// Dir lints the whole labext directory: queue.yaml, every wrapper it lists,
// and the artifact definitions.
func Dir(dir string) Report {
	r := newReport(dir)
	q, err := labext.LoadQueue(dir)
	if err != nil {
		r.add(Error, parseCode(err, "V11"), labext.QueueFile, "%v", err)
		return *r
	}
	listedWrappers := map[string]bool{}
	for _, w := range q.Queue {
		listedWrappers[w.Wrapper] = true
		lintWrapper(r, dir, w)
	}
	names, err := labext.DiscoverNames(dir)
	if err == nil {
		for _, n := range names {
			if !listedWrappers[n] {
				r.add(Warning, "V11", n, "wrapper folder has an artifact.yaml but is not listed in queue.yaml")
			}
		}
	}
	return *r
}

// Manifests lints just the given manifests. V10 runs against an artifact.yaml
// in the same folder when there is one. V11 needs the queue and is skipped.
func Manifests(paths []string) Report {
	r := newReport(strings.Join(paths, ", "))
	for _, p := range paths {
		def := siblingDefinition(r, p)
		m, ok := loadManifest(r, p, p)
		if !ok {
			continue
		}
		lintManifest(r, m, def, p, nil)
	}
	return *r
}

func siblingDefinition(r *Report, manifestPath string) *labext.Definition {
	ap := filepath.Join(filepath.Dir(manifestPath), labext.DefinitionFile)
	if _, err := os.Stat(ap); err != nil {
		return nil
	}
	return loadDefinition(r, ap, ap)
}

func loadDefinition(r *Report, path, where string) *labext.Definition {
	data, err := os.ReadFile(path)
	if err != nil {
		r.add(Error, "V10", where, "read artifact definition: %v", err)
		return nil
	}
	d, err := labext.ParseDefinition(data)
	if err != nil {
		r.add(Error, parseCode(err, "V10"), where, "artifact definition: %v", err)
		return nil
	}
	return &d
}

func loadManifest(r *Report, path, where string) (config.Manifest, bool) {
	m, err := config.LoadFile(path)
	if err != nil {
		r.add(Error, parseCode(err, "V1"), where, "%v", err)
		return config.Manifest{}, false
	}
	return m, true
}

// parseCode maps a parse failure to the validation item it enforces.
func parseCode(err error, fallback string) string {
	switch {
	case errors.Is(err, yamlcheck.ErrAnchor):
		return "V8"
	case strings.Contains(err.Error(), "reserved LABEXP_ prefix"):
		return "V7"
	}
	return fallback
}

func lintWrapper(r *Report, dir string, w labext.QueueWrapper) {
	where := w.Wrapper
	def := loadDefinition(r, labext.ResolvePath(dir, w.Artifact), where+": "+w.Artifact)
	if def != nil && def.Name != w.Wrapper {
		r.add(Error, "V11", where, "artifact definition is named %q, not %q", def.Name, w.Wrapper)
	}
	m, ok := loadManifest(r, labext.ResolvePath(dir, w.Manifest), where+": "+w.Manifest)
	if !ok {
		return
	}
	if def != nil && m.Repo.Slug != def.Name {
		r.add(Warning, "V11", where, "manifest repo.slug %q differs from the artifact name %q", m.Repo.Slug, def.Name)
	}
	listed := map[string]bool{}
	for _, it := range w.Items {
		listed[it.Name] = true
	}
	inManifest := map[string]bool{}
	for _, e := range m.Experiments {
		inManifest[e.Slug] = true
	}
	for _, it := range w.Items {
		if !inManifest[it.Name] {
			r.add(Error, "V11", where+"/"+it.Name, "queue item is not an experiment in %s", w.Manifest)
		}
		if def != nil && entrypoint(def, it.Name) == nil {
			r.add(Error, "V11", where+"/"+it.Name, "queue item is not an entrypoint in %s", w.Artifact)
		}
	}
	lintManifest(r, m, def, w.Manifest, listed)
}

func entrypoint(d *labext.Definition, name string) *labext.Entrypoint {
	for i := range d.Entrypoints {
		if d.Entrypoints[i].Name == name {
			return &d.Entrypoints[i]
		}
	}
	return nil
}

// lintManifest runs the per-experiment checks. listed is the queue's item set
// for this wrapper (nil when lint runs on bare manifests: V11 is then skipped
// and every item counts as listed).
func lintManifest(r *Report, m config.Manifest, def *labext.Definition, file string, listed map[string]bool) {
	for _, e := range m.Experiments {
		item := m.Repo.Slug + "/" + e.Slug
		isListed := listed == nil || listed[e.Slug]
		if !isListed {
			r.add(Warning, "V11", item, "experiment is in %s but not listed in queue.yaml, so it is not registered", file)
		}
		caps := capSet(e)
		r.Items = append(r.Items, Item{Item: item, Level: Level(caps), Capabilities: capList(e), Listed: isListed})
		checkV2(r, item, e, caps)
		checkV4(r, item, e)
		checkAssertionsDeclared(r, item, e)
		if def == nil {
			continue
		}
		ep := entrypoint(def, e.Slug)
		if ep == nil {
			r.add(Error, "V10", item, "no entrypoint named %q in the artifact definition", e.Slug)
			continue
		}
		checkV10(r, item, e, ep)
	}
}

func capList(e config.ExperimentInput) []string {
	if e.Interface == nil || e.Interface.Capabilities == nil {
		return []string{}
	}
	return slices.Clone(e.Interface.Capabilities)
}

func capSet(e config.ExperimentInput) map[string]bool {
	s := map[string]bool{}
	for _, c := range capList(e) {
		s[c] = true
	}
	return s
}

// Level is the conformance level (INTERFACE.md section 2) a capability set
// reaches: L0 runnable, L1 reproducible, L2 regression-grade. Every manifest
// item is at least L0: an item that declares no interface block still runs.
func Level(caps map[string]bool) string {
	seeded := caps["seeded-sweep"] || caps["property"]
	l1 := seeded && caps["replay-line"] && caps["artifacts-dir"]
	l2 := l1 && caps["pinned-seeds"] && caps["determinism-check"] && caps["assertions"]
	switch {
	case l2:
		return "L2"
	case l1:
		return "L1"
	}
	return "L0"
}

func checkV2(r *Report, item string, e config.ExperimentInput, caps map[string]bool) {
	seeded := caps["seeded-sweep"] || caps["property"]
	if (e.SeedMode == "range" || e.SeedMode == "loop") && !seeded {
		r.add(Warning, "V2", item, "seedMode %s but the interface declares neither seeded-sweep nor property", e.SeedMode)
	}
	if seeded && !caps["replay-line"] {
		r.add(Warning, "V2", item, "seeded item without replay-line: a failure will not name the command that reproduces it")
	}
}

func checkV4(r *Report, item string, e config.ExperimentInput) {
	if e.Command == nil {
		return
	}
	argv := e.Command.Argv
	i := 0
	for ; i+1 < len(argv); i++ {
		if argv[i] == "go" && argv[i+1] == "test" {
			break
		}
	}
	if i+1 >= len(argv) {
		return
	}
	var to string
	found := false
	for j := i + 2; j < len(argv); j++ {
		a := strings.TrimLeft(argv[j], "-")
		if a == "timeout" && strings.HasPrefix(argv[j], "-") && j+1 < len(argv) {
			to, found = argv[j+1], true
		} else if v, ok := strings.CutPrefix(a, "timeout="); ok && strings.HasPrefix(argv[j], "-") {
			to, found = v, true
		}
	}
	limit := time.Duration(e.Resources.TimeoutSec) * time.Second
	if !found {
		r.add(Warning, "V4", item, "go test without -timeout (the default is 10m): set one below resources.timeoutSec (%ds) so a hang dumps stacks", e.Resources.TimeoutSec)
		return
	}
	d, err := time.ParseDuration(to)
	switch {
	case err != nil:
		r.add(Warning, "V4", item, "go test -timeout %q is not a duration", to)
	case d == 0 || d >= limit:
		r.add(Warning, "V4", item, "go test -timeout %s is not below resources.timeoutSec (%ds): the harness kill would hit first and lose the stack dump", to, e.Resources.TimeoutSec)
	}
}

var tmplRe = regexp.MustCompile(`\{\{\s*\.(\w+)\s*\}\}`)

func tmplVars(s string) []string {
	var out []string
	for _, m := range tmplRe.FindAllStringSubmatch(s, -1) {
		out = append(out, m[1])
	}
	return out
}

func trimDash(s string) string { return strings.TrimLeft(s, "-") }

// binding is how an entrypoint takes one labexp-supplied value.
func bindingFor(ep *labext.Entrypoint, tmpl string) (*labext.Binding, string) {
	switch tmpl {
	case "Seed":
		return ep.Seed.Single, "seed.single"
	case "SeedBase":
		return ep.Seed.Base, "seed.base"
	case "SeedCount":
		return ep.Seed.Count, "seed.count"
	case "ArtifactDir":
		return ep.Outputs.Diagnostics, "outputs.diagnostics"
	}
	return nil, ""
}

func describe(b *labext.Binding) string {
	switch {
	case b == nil:
		return "nothing"
	case b.Env != "":
		return "env " + b.Env
	case b.Flag != "":
		return "flag " + b.Flag
	}
	return "a bare argument"
}

// wrapperBinding records one place the wrapper hands a labexp value to the artifact.
type wrapperBinding struct {
	tmpl string
	env  string
	flag string
}

func wrapperBindings(e config.ExperimentInput) []wrapperBinding {
	var out []wrapperBinding
	if e.Command == nil {
		return out
	}
	keys := make([]string, 0, len(e.Command.Env))
	for k := range e.Command.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		for _, t := range tmplVars(e.Command.Env[k]) {
			out = append(out, wrapperBinding{tmpl: t, env: k})
		}
	}
	argv := e.Command.Argv
	for i, a := range argv {
		if !strings.HasPrefix(a, "-") {
			continue
		}
		name, val, hasVal := strings.Cut(a, "=")
		if hasVal {
			for _, t := range tmplVars(val) {
				out = append(out, wrapperBinding{tmpl: t, flag: trimDash(name)})
			}
		} else if i+1 < len(argv) {
			for _, t := range tmplVars(argv[i+1]) {
				out = append(out, wrapperBinding{tmpl: t, flag: trimDash(name)})
			}
		}
	}
	return out
}

var seedModePair = map[string]string{"range": "range", "loop": "single", "none": "none", "duration": "duration"}

var parserFor = map[string][]string{
	"go-test-json":    {"go-test-json"},
	"go-fuzz":         {"go-fuzz"},
	"summary-json":    {"custom-json"},
	"pass-fail-lines": {"exit-code", "csv-assert"},
	"exit-code":       {"exit-code"},
}

func checkV10(r *Report, item string, e config.ExperimentInput, ep *labext.Entrypoint) {
	// Seed mode.
	if want, ok := seedModePair[e.SeedMode]; !ok || want != ep.Seed.Mode {
		r.add(Error, "V10", item, "seedMode %s does not match the entrypoint's seed mode %s (range=range, loop=single, none=none, duration=duration)", e.SeedMode, ep.Seed.Mode)
	}
	// Results format and parser.
	if e.Command != nil {
		if allowed := parserFor[ep.Outputs.Results]; !slices.Contains(allowed, e.Command.Parser) {
			r.add(Error, "V10", item, "parser %s does not read the entrypoint's results format %s (expected %s)", e.Command.Parser, ep.Outputs.Results, strings.Join(allowed, " or "))
		}
		if wd := e.Command.WorkDir; wd != "" && wd != "." && wd != ep.Workdir {
			r.add(Warning, "V10", item, "workDir %q differs from the entrypoint workdir %q", wd, ep.Workdir)
		}
	}
	checkArgv(r, item, e, ep)
	checkBindings(r, item, e, ep)
	checkAssertions(r, item, e, ep)
}

// seedFlags are the flag names the wrapper may add or drop around the
// artifact's own argv because labexp templates them.
func seedFlags(ep *labext.Entrypoint) map[string]bool {
	out := map[string]bool{}
	for _, b := range []*labext.Binding{ep.Seed.Base, ep.Seed.Count, ep.Seed.Single, ep.Outputs.Diagnostics} {
		if b != nil && b.Flag != "" {
			out[trimDash(b.Flag)] = true
		}
	}
	return out
}

func stripFlags(argv []string, drop map[string]bool) []string {
	out := []string{}
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		if strings.HasPrefix(a, "-") {
			name, _, hasVal := strings.Cut(a, "=")
			if drop[trimDash(name)] {
				if !hasVal && i+1 < len(argv) && !strings.HasPrefix(argv[i+1], "-") {
					i++
				}
				continue
			}
		}
		out = append(out, a)
	}
	return out
}

func checkArgv(r *Report, item string, e config.ExperimentInput, ep *labext.Entrypoint) {
	if e.Command == nil {
		return
	}
	drop := seedFlags(ep)
	got, want := stripFlags(e.Command.Argv, drop), stripFlags(ep.Argv, drop)
	if !slices.Equal(got, want) {
		r.add(Error, "V10", item, "argv differs from the entrypoint's (ignoring seed and diagnostics flags): wrapper %q, artifact %q", got, want)
	}
}

func checkBindings(r *Report, item string, e config.ExperimentInput, ep *labext.Entrypoint) {
	bound := map[string]bool{}
	for _, wb := range wrapperBindings(e) {
		b, field := bindingFor(ep, wb.tmpl)
		if field == "" {
			continue
		}
		bound[wb.tmpl] = true
		ok := b != nil && ((wb.env != "" && b.Env == wb.env) || (wb.flag != "" && trimDash(b.Flag) == wb.flag))
		if !ok {
			via := "env " + wb.env
			if wb.flag != "" {
				via = "flag -" + wb.flag
			}
			r.add(Error, "V10", item, "wrapper binds {{.%s}} through %s but the entrypoint's %s is %s", wb.tmpl, via, field, describe(b))
		}
	}
	need := func(tmpl, field string, severity Severity) {
		if !bound[tmpl] {
			r.add(severity, "V10", item, "the entrypoint takes %s but the wrapper never binds {{.%s}}", field, tmpl)
		}
	}
	switch ep.Seed.Mode {
	case "range":
		if e.SeedMode == "range" {
			need("SeedBase", "seed.base", Error)
			need("SeedCount", "seed.count", Error)
		}
	case "single":
		if e.SeedMode == "loop" {
			need("Seed", "seed.single", Error)
		}
	}
	if ep.Outputs.Diagnostics != nil {
		need("ArtifactDir", "outputs.diagnostics", Warning)
	}
}

func checkAssertions(r *Report, item string, e config.ExperimentInput, ep *labext.Entrypoint) {
	var a *config.AssertionsInput
	if e.Interface != nil {
		a = e.Interface.Assertions
	}
	if a == nil {
		if ep.Assertions.Mode != "none" {
			r.add(Warning, "V10", item, "the entrypoint's assertions mode is %s but the wrapper declares no interface.assertions", ep.Assertions.Mode)
		}
		return
	}
	if a.Mode != ep.Assertions.Mode {
		r.add(Error, "V10", item, "assertions mode %s does not match the entrypoint's %s", a.Mode, ep.Assertions.Mode)
		return
	}
	switch a.Mode {
	case "env":
		if a.Env != nil {
			compareEnv(r, item, "on", a.Env.On, ep.Assertions.On)
			compareEnv(r, item, "off", a.Env.Off, ep.Assertions.Off)
		}
	case "flag":
		if a.Flag != nil {
			compareFlags(r, item, "on", a.Flag.On, ep.Assertions.On)
			compareFlags(r, item, "off", a.Flag.Off, ep.Assertions.Off)
		}
	}
}

func compareEnv(r *Report, item, side string, got map[string]string, want any) {
	w := map[string]string{}
	if m, ok := want.(map[string]any); ok {
		for k, v := range m {
			w[k] = fmt.Sprint(v)
		}
	}
	if len(got) == 0 && len(w) == 0 {
		return
	}
	if len(got) != len(w) {
		r.add(Error, "V10", item, "assertions env %s %v does not match the entrypoint's %v", side, got, w)
		return
	}
	for k, v := range got {
		if wv, ok := w[k]; !ok || wv != v {
			r.add(Error, "V10", item, "assertions env %s %v does not match the entrypoint's %v", side, got, w)
			return
		}
	}
}

func compareFlags(r *Report, item, side string, got []string, want any) {
	var w []string
	if l, ok := want.([]any); ok {
		for _, v := range l {
			w = append(w, fmt.Sprint(v))
		}
	}
	if !slices.Equal(got, w) && (len(got) != 0 || len(w) != 0) {
		r.add(Error, "V10", item, "assertions flag %s %q does not match the entrypoint's %q", side, got, w)
	}
}

// Text renders a report for people.
func Text(r Report) string {
	var b strings.Builder
	fmt.Fprintf(&b, "labexp lint: %s\n", r.Source)
	for _, f := range r.Findings {
		fmt.Fprintf(&b, "%-7s %-3s %s: %s\n", strings.ToUpper(string(f.Severity)), f.Code, f.Where, f.Message)
	}
	if len(r.Items) > 0 {
		fmt.Fprintln(&b, "\nconformance (informational):")
		for _, it := range r.Items {
			note := ""
			if !it.Listed {
				note = "  (not listed in queue.yaml)"
			}
			fmt.Fprintf(&b, "  %-4s %s  [%s]%s\n", it.Level, it.Item, strings.Join(it.Capabilities, " "), note)
		}
	}
	fmt.Fprintf(&b, "\n%d error(s), %d warning(s)\n", r.Errors, r.Warnings)
	return b.String()
}

// checkAssertionsDeclared warns when an item declares no assertions mode
// (B4): its runs then record assertions_on as unknown. The text is B4's
// domain.AssertionLintWarnings, so lint and the domain agree.
func checkAssertionsDeclared(r *Report, item string, e config.ExperimentInput) {
	if e.Interface != nil && e.Interface.Assertions != nil {
		return
	}
	for _, w := range domain.AssertionLintWarnings(domain.ExperimentSpec{}) {
		r.add(Warning, "B4", item, "%s", w)
	}
}
