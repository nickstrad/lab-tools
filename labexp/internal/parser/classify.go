package parser

import (
	"bufio"
	"encoding/json"
	"io"
	"path"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
)

// Output-based failure classification (plan section 5.2). The scanner reads
// the text a Go test binary prints when it dies and says which class it was,
// with a headline and the top in-repo frames. Fingerprints built from these are
// stable across runs: hex addresses, goroutine ids, line numbers and argument
// lists are never part of them.

const (
	maxCrashLines     = 4000 // lines kept after the first crash marker
	maxTopFrames      = 3    // in-repo frames per goroutine for panic and crash
	maxTimeoutFrames  = 8    // distinct in-repo frames for a go test timeout
	maxTimeoutPerGoro = 2
)

var (
	rePanicMarker   = regexp.MustCompile(`^panic: (.*)$`)
	reFatalMarker   = regexp.MustCompile(`^fatal error: (.*)$`)
	reSignalMarker  = regexp.MustCompile(`^(SIG[A-Z0-9]+): (.*)$`)
	reChildSignal   = regexp.MustCompile(`^signal: ([a-z][a-z ]*)$`)
	reUnexpectedSig = regexp.MustCompile(`^unexpected signal during runtime execution`)
	reSignalBracket = regexp.MustCompile(`^\[signal (SIG[A-Z0-9]+)`)
	reRecovered     = regexp.MustCompile(`\s*\[(?:recovered|signal)[^\]]*\]\s*$`)
	reGoroutineHdr  = regexp.MustCompile(`^goroutine \d+ (?:gp=\S+ )?(?:m=\S+ )?(?:mp=\S+ )?\[`)
	reRunningTest   = regexp.MustCompile(`^\t\t(\S+) \([^)]*\)\s*$`)
	reGoRootSrc     = regexp.MustCompile(`/(?:go|go[0-9][0-9.]*|go-[0-9][0-9.]*|golang)/src/`)
	reSeedElem      = regexp.MustCompile(`(?:^|/)seed=(-?\d+)(?:/|$)`)
	reSeedInReplay  = regexp.MustCompile(`-rapid\.seed=(-?\d+)|-seed[= ](-?\d+)|\bseed[=: ](-?\d+)|\bDST_SEED(?:_BASE)?=(-?\d+)`)
	rePinSeed       = regexp.MustCompile(`^\s*echo\s+'?(-?\d+)\b`)
	reBuildFailed   = regexp.MustCompile(`\[(build|setup) failed\]`)
	reSourceLine    = regexp.MustCompile(`(\.go):\d+(?::\d+)?`)

	// Packages whose frames are never "in-repo".
	stdFramePrefixes = []string{"runtime.", "testing.", "syscall.", "os.", "sync.", "reflect.", "time.", "fmt.", "internal/", "net/", "io.", "bufio.", "context.", "sort.", "strings.", "bytes.", "errors.", "slices.", "maps.", "iter.", "unsafe."}
)

// crashInfo is what the scanner learned from a crash dump.
type crashInfo struct {
	class    domain.FailureClass // panic, crash or timeout
	headline string
	frames   []string // stable in-repo function names, already ordered
	tests    []string // "running tests:" names for a go test timeout
}

// lines returns the fingerprint lines for the crash.
func (c crashInfo) lines() []string {
	out := make([]string, 0, 1+len(c.tests)+len(c.frames))
	if c.headline != "" {
		out = append(out, c.headline)
	}
	for _, t := range c.tests {
		out = append(out, "running_test="+t)
	}
	for _, f := range c.frames {
		out = append(out, "frame="+f)
	}
	return out
}

// crashCapture collects the lines from the first crash marker on, bounded.
type crashCapture struct {
	started bool
	lines   []string
}

func isCrashMarker(line string) bool {
	return rePanicMarker.MatchString(line) || reFatalMarker.MatchString(line) ||
		reSignalMarker.MatchString(line) || reChildSignal.MatchString(line) ||
		reUnexpectedSig.MatchString(line)
}

func (c *crashCapture) add(line string) {
	if !c.started {
		if !isCrashMarker(line) {
			return
		}
		c.started = true
	}
	if len(c.lines) < maxCrashLines {
		c.lines = append(c.lines, line)
	}
}

// scan classifies the captured dump. ok is false when no marker was seen.
func (c *crashCapture) scan() (crashInfo, bool) {
	if !c.started || len(c.lines) == 0 {
		return crashInfo{}, false
	}
	first := c.lines[0]
	info := crashInfo{}
	switch {
	case strings.HasPrefix(first, "panic: test timed out after"):
		info.class = domain.ClassTimeout
		info.headline = "panic: test timed out"
	case rePanicMarker.MatchString(first):
		info.class = domain.ClassPanic
		msg := rePanicMarker.FindStringSubmatch(first)[1]
		info.headline = "panic: " + strings.TrimSpace(reRecovered.ReplaceAllString(msg, ""))
	case reFatalMarker.MatchString(first):
		info.class = domain.ClassCrash
		info.headline = "fatal error: " + strings.TrimSpace(reFatalMarker.FindStringSubmatch(first)[1])
	case reSignalMarker.MatchString(first):
		info.class = domain.ClassCrash
		info.headline = strings.TrimSpace(first)
	case reChildSignal.MatchString(first):
		info.class = domain.ClassCrash
		info.headline = strings.TrimSpace(first)
	default: // unexpected signal during runtime execution
		info.class = domain.ClassCrash
		info.headline = "unexpected signal during runtime execution"
		if len(c.lines) > 1 {
			if m := reSignalBracket.FindStringSubmatch(c.lines[1]); m != nil {
				info.headline += " " + m[1]
			}
		}
	}

	goroutines, tests := parseDump(c.lines[1:])
	switch info.class {
	case domain.ClassTimeout:
		info.tests = tests
		var frames []string
		for _, g := range goroutines {
			frames = append(frames, firstN(inRepoFrames(g), maxTimeoutPerGoro)...)
		}
		slices.Sort(frames)
		frames = slices.Compact(frames)
		info.frames = firstN(frames, maxTimeoutFrames)
	default:
		for _, g := range goroutines {
			if fr := inRepoFrames(g); len(fr) > 0 {
				info.frames = firstN(fr, maxTopFrames)
				break
			}
		}
	}
	return info, true
}

type frame struct{ fn, file string }

// parseDump splits a Go goroutine dump into goroutines of frames and collects
// the "running tests:" block go test prints on a timeout.
func parseDump(lines []string) (goroutines [][]frame, tests []string) {
	var cur []frame
	inGoroutine := false
	pendingFn := ""
	skipFile := false
	inTests := false
	flush := func() {
		if inGoroutine {
			goroutines = append(goroutines, cur)
		}
		cur = nil
	}
	for _, line := range lines {
		switch {
		case strings.TrimSpace(line) == "running tests:":
			inTests = true
			continue
		case inTests:
			if m := reRunningTest.FindStringSubmatch(line); m != nil {
				tests = append(tests, m[1])
				continue
			}
			inTests = false
		}
		if reGoroutineHdr.MatchString(line) {
			flush()
			inGoroutine, pendingFn, skipFile = true, "", false
			continue
		}
		if !inGoroutine {
			continue
		}
		if strings.TrimSpace(line) == "" {
			pendingFn, skipFile = "", false
			continue
		}
		if line[0] == '\t' {
			switch {
			case skipFile:
				skipFile = false
			case pendingFn != "":
				file := strings.TrimSpace(line)
				if i := strings.IndexByte(file, ':'); i > 0 {
					file = file[:i]
				}
				cur = append(cur, frame{fn: pendingFn, file: file})
				pendingFn = ""
			}
			continue
		}
		switch {
		case strings.HasPrefix(line, "created by "), strings.HasPrefix(line, "..."):
			pendingFn, skipFile = "", strings.HasPrefix(line, "created by ")
		default:
			pendingFn, skipFile = frameFuncName(line), false
		}
	}
	flush()
	slices.Sort(tests)
	return goroutines, slices.Compact(tests)
}

// frameFuncName strips the argument list from a stack function line:
// "toy.(*T).Run(0xc000, {0x1, 0x2})" becomes "toy.(*T).Run".
func frameFuncName(line string) string {
	line = strings.TrimSpace(line)
	if !strings.HasSuffix(line, ")") {
		return line
	}
	depth := 0
	for i := len(line) - 1; i >= 0; i-- {
		switch line[i] {
		case ')':
			depth++
		case '(':
			depth--
			if depth == 0 {
				return line[:i]
			}
		}
	}
	return line
}

func inRepoFrames(g []frame) []string {
	var out []string
	for _, f := range g {
		if inRepoFrame(f) {
			out = append(out, f.fn)
		}
	}
	return out
}

func inRepoFrame(f frame) bool {
	for _, p := range stdFramePrefixes {
		if strings.HasPrefix(f.fn, p) {
			return false
		}
	}
	if f.fn == "" || strings.HasPrefix(path.Base(f.file), "_testmain") || strings.HasPrefix(f.file, "<") {
		return false
	}
	if strings.Contains(f.file, "/pkg/mod/") || reGoRootSrc.MatchString(f.file) {
		return false
	}
	if root := runtime.GOROOT(); root != "" && strings.HasPrefix(f.file, root+"/") {
		return false
	}
	return true
}

func firstN(s []string, n int) []string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// ---- failing seeds ----

// seedFromName returns N from a "/seed=N" subtest path element.
func seedFromName(name string) (int64, bool) {
	m := reSeedElem.FindStringSubmatch(name)
	if m == nil {
		return 0, false
	}
	v, err := strconv.ParseInt(m[1], 10, 64)
	return v, err == nil
}

// seedFromReplay returns the seed named in a REPLAY: command.
func seedFromReplay(cmd string) (int64, bool) {
	m := reSeedInReplay.FindStringSubmatch(cmd)
	if m == nil {
		return 0, false
	}
	for _, g := range m[1:] {
		if g != "" {
			v, err := strconv.ParseInt(g, 10, 64)
			return v, err == nil
		}
	}
	return 0, false
}

// seedFromPin returns the seed in "echo 'N Test' >> testdata/seeds.txt".
func seedFromPin(cmd string) (int64, bool) {
	m := rePinSeed.FindStringSubmatch(cmd)
	if m == nil {
		return 0, false
	}
	v, err := strconv.ParseInt(m[1], 10, 64)
	return v, err == nil
}

// extractMarkerLine returns the text after "<marker>" when the marker starts
// the line or follows whitespace.
func extractMarkerLine(line, marker string) (string, bool) {
	searchFrom := 0
	for searchFrom < len(line) {
		rel := strings.Index(line[searchFrom:], marker)
		if rel < 0 {
			return "", false
		}
		idx := searchFrom + rel
		if idx == 0 || line[idx-1] == ' ' || line[idx-1] == '\t' {
			cmd := strings.TrimSpace(line[idx+len(marker):])
			if cmd == "" {
				return "", false
			}
			return sanitizeSingleLine(cmd, domain.MaxTextLen), true
		}
		searchFrom = idx + len(marker)
	}
	return "", false
}

func extractPinLine(line string) (string, bool) { return extractMarkerLine(line, "PIN:") }

// seedCollector merges seed evidence into one FailedSeed per seed.
type seedCollector struct {
	bySeed map[int64]*domain.FailedSeed
}

func (c *seedCollector) entry(seed int64, test string) *domain.FailedSeed {
	if c.bySeed == nil {
		c.bySeed = make(map[int64]*domain.FailedSeed)
	}
	fs := c.bySeed[seed]
	if fs == nil {
		if len(c.bySeed) >= domain.MaxFailedSeeds {
			return nil
		}
		fs = &domain.FailedSeed{Seed: seed}
		c.bySeed[seed] = fs
	}
	if fs.Test == "" {
		fs.Test = test
	}
	return fs
}

// addTest records seed evidence from one non-passing test: its name, and the
// REPLAY:/PIN: lines it printed.
func (c *seedCollector) addTest(test string, replays, pins []string) {
	nameSeed, haveName := seedFromName(test)
	if haveName {
		c.entry(nameSeed, test)
	}
	last, haveLast := nameSeed, haveName
	for _, r := range replays {
		seed, ok := seedFromReplay(r)
		if !ok {
			seed, ok = nameSeed, haveName
		}
		if !ok {
			continue
		}
		if fs := c.entry(seed, test); fs != nil && fs.ReplayCmd == "" {
			fs.ReplayCmd = r
		}
		last, haveLast = seed, true
	}
	for _, p := range pins {
		seed, ok := seedFromPin(p)
		if !ok {
			seed, ok = last, haveLast
		}
		if !ok {
			continue
		}
		if fs := c.entry(seed, test); fs != nil && fs.Pin == "" {
			fs.Pin = p
		}
	}
}

// result returns the failing seeds ordered by seed.
func (c *seedCollector) result() []domain.FailedSeed {
	if len(c.bySeed) == 0 {
		return nil
	}
	out := make([]domain.FailedSeed, 0, len(c.bySeed))
	for _, fs := range c.bySeed {
		out = append(out, *fs)
	}
	slices.SortFunc(out, func(a, b domain.FailedSeed) int {
		switch {
		case a.Seed < b.Seed:
			return -1
		case a.Seed > b.Seed:
			return 1
		}
		return 0
	})
	return out
}

// ---- failure excerpt for REPRO.md ----

// MaxExcerptLines is the number of failure lines REPRO.md carries.
const MaxExcerptLines = 40

// FailureExcerpt returns up to max failure lines from a run's stdout and
// stderr logs, read as streams. For go-test-json it decodes the JSON events
// and starts at the first failure marker (or the first build error); for the
// other parsers it returns the first non-empty lines of stderr, else stdout.
func FailureExcerpt(kind domain.ParserKind, stdout, stderr io.Reader, max int) []string {
	if max <= 0 {
		return nil
	}
	if kind == domain.ParserGoTestJSON && stdout != nil {
		if ex := goTestExcerpt(stdout, max); len(ex) > 0 {
			return ex
		}
		stdout = nil
	}
	for _, r := range []io.Reader{stderr, stdout} {
		if r == nil {
			continue
		}
		if ex := firstNonEmptyLines(r, max); len(ex) > 0 {
			return ex
		}
	}
	return nil
}

func newLineScanner(r io.Reader) *bufio.Scanner {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), MaxScanLineBytes)
	return sc
}

func firstNonEmptyLines(r io.Reader, max int) []string {
	var out []string
	sc := newLineScanner(r)
	for sc.Scan() && len(out) < max {
		if s := strings.TrimRight(sc.Text(), " \t\r"); strings.TrimSpace(s) != "" {
			out = append(out, sanitizeSingleLine(s, domain.MaxLineLen))
		}
	}
	return out
}

// goTestExcerpt reads go test -json events as a stream and returns the first
// max output lines of the tests that did not pass (in the order they started),
// then package-level output; build errors come first when the build failed.
// Output of passing tests is dropped as soon as they pass.
func goTestExcerpt(r io.Reader, max int) []string {
	var (
		build, pkg []string
		order      []string
		tests      = make(map[string]*excerptTest)
	)
	add := func(dst *[]string, text string) {
		if isInformativeGoTestLine(text) && len(*dst) < max {
			*dst = append(*dst, sanitizeSingleLine(text, domain.MaxLineLen))
		}
	}
	sc := newLineScanner(r)
	for sc.Scan() {
		raw := strings.TrimSpace(sc.Text())
		if raw == "" {
			continue
		}
		if raw[0] != '{' {
			add(&pkg, raw)
			continue
		}
		var ev goTestEvent
		if json.Unmarshal([]byte(raw), &ev) != nil {
			add(&pkg, raw)
			continue
		}
		text := strings.TrimRight(ev.Output, "\r\n")
		switch {
		case ev.Action == "build-output":
			if strings.TrimSpace(text) != "" && len(build) < max {
				build = append(build, sanitizeSingleLine(text, domain.MaxLineLen))
			}
		case ev.Test == "" && ev.Action == "output":
			add(&pkg, text)
		case ev.Test != "":
			tl := tests[ev.Test]
			if tl == nil {
				tl = &excerptTest{}
				tests[ev.Test] = tl
				order = append(order, ev.Test)
			}
			switch ev.Action {
			case "output":
				add(&tl.lines, text)
			case "pass", "skip":
				delete(tests, ev.Test)
			case "fail":
				tl.terminal = "fail"
			}
		}
	}
	if len(build) > 0 {
		return build
	}
	var out []string
	for _, name := range order {
		tl := tests[name]
		if tl == nil {
			continue
		}
		// Parent tests repeat their children's failure; only leaves (and tests
		// that never finished) carry the detail.
		if tl.terminal == "fail" && hasChild(tests, name) {
			continue
		}
		out = append(out, tl.lines...)
		if len(out) >= max {
			break
		}
	}
	out = append(out, pkg...)
	return firstN(out, max)
}

type excerptTest struct {
	lines    []string
	terminal string
}

func hasChild(tests map[string]*excerptTest, name string) bool {
	for other := range tests {
		if strings.HasPrefix(other, name+"/") {
			return true
		}
	}
	return false
}

// normalizeSourceLines strips line and column numbers from compiler output so
// edits above an error do not change its fingerprint.
func normalizeSourceLines(s string) string { return reSourceLine.ReplaceAllString(s, "${1}:N") }
