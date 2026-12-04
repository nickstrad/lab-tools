package parser

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
)

const (
	maxGoTestKeys      = 100_000
	maxPerTestLines    = 64
	maxNonJSONRawLines = 64
	maxPackageLines    = 64
)

var reRapidSeed = regexp.MustCompile(`-rapid\.seed=(\d+)`)

type goTestEvent struct {
	Action  string  `json:"Action"`
	Package string  `json:"Package"`
	Test    string  `json:"Test"`
	Elapsed float64 `json:"Elapsed"`
	Output  string  `json:"Output"`
}

type testKey struct {
	pkg  string
	test string
}

type testRecord struct {
	terminal    string
	outputs     []string
	replay      string
	rapidReplay string
	replays     []string // every REPLAY: command printed under this test
	pins        []string // every PIN: command printed under this test
}

const maxHarnessLines = 64

func parseGoTestJSON(stdout, stderr []byte, exitCode int) domain.ParseResult {
	tests := make(map[testKey]*testRecord)
	var order []testKey
	var pkgOutputs []string
	var rawLines []string
	var buildOutputs []string
	var looseReplays, loosePins []string
	var crash crashCapture
	buildFailed, setupFailed, sawPackageEvent := false, false, false
	pkgReplay := ""
	rawReplay := ""

	getOrCreate := func(k testKey) *testRecord {
		rec, ok := tests[k]
		if ok {
			return rec
		}
		if len(tests) >= maxGoTestKeys {
			return nil
		}
		rec = &testRecord{}
		tests[k] = rec
		order = append(order, k)
		return rec
	}

	noteLooseHarness := func(s string) {
		if cmd, ok := extractReplayLine(s); ok && len(looseReplays) < maxHarnessLines {
			looseReplays = append(looseReplays, cmd)
		}
		if cmd, ok := extractPinLine(s); ok && len(loosePins) < maxHarnessLines {
			loosePins = append(loosePins, cmd)
		}
	}
	noteRawLine := func(s string) {
		if len(rawLines) < maxNonJSONRawLines {
			rawLines = append(rawLines, s)
		}
		if rawReplay == "" {
			if cmd, ok := extractReplayLine(s); ok {
				rawReplay = cmd
			}
		}
		noteLooseHarness(s)
		crash.add(s)
		noteBuildMarker(s, &buildFailed, &setupFailed)
	}

	forEachLine(stdout, func(line []byte) {
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			return
		}
		if trimmed[0] != '{' {
			noteRawLine(string(trimmed))
			return
		}

		var ev goTestEvent
		if err := json.Unmarshal(trimmed, &ev); err != nil {
			noteRawLine(string(trimmed))
			return
		}

		if ev.Action == "build-output" {
			if t := strings.TrimRight(ev.Output, "\r\n"); strings.TrimSpace(t) != "" && len(buildOutputs) < maxPackageLines {
				buildOutputs = append(buildOutputs, t)
			}
			return
		}
		if ev.Action == "build-fail" {
			buildFailed = true
			return
		}
		if ev.Package != "" {
			sawPackageEvent = true
		}

		if ev.Test == "" {
			if ev.Action == "output" && ev.Output != "" {
				outLine := strings.TrimRight(ev.Output, "\r\n")
				crash.add(outLine)
				noteBuildMarker(outLine, &buildFailed, &setupFailed)
				noteLooseHarness(outLine)
				if strings.TrimSpace(outLine) != "" && len(pkgOutputs) < maxPackageLines {
					pkgOutputs = append(pkgOutputs, outLine)
				}
				if pkgReplay == "" {
					if cmd, ok := extractReplayLine(outLine); ok {
						pkgReplay = cmd
					}
				}
			}
			return
		}

		k := testKey{pkg: ev.Package, test: ev.Test}
		rec := getOrCreate(k)
		if rec == nil {
			return
		}
		switch ev.Action {
		case "pass", "fail", "skip":
			rec.terminal = ev.Action
		case "output":
			if ev.Output != "" {
				outLine := strings.TrimRight(ev.Output, "\r\n")
				crash.add(outLine)
				if cmd, ok := extractReplayLine(outLine); ok && len(rec.replays) < maxHarnessLines {
					rec.replays = append(rec.replays, cmd)
				}
				if cmd, ok := extractPinLine(outLine); ok && len(rec.pins) < maxHarnessLines {
					rec.pins = append(rec.pins, cmd)
				}
				if rec.replay == "" {
					if cmd, ok := extractReplayLine(outLine); ok {
						rec.replay = cmd
					}
				}
				if rec.rapidReplay == "" {
					if cmd, ok := extractRapidReplay(ev.Package, ev.Test, outLine); ok {
						rec.rapidReplay = cmd
					}
				}
				if isInformativeGoTestLine(outLine) && len(rec.outputs) < maxPerTestLines {
					rec.outputs = append(rec.outputs, outLine)
				}
			}
		}
	})

	// Mark parent tests: any test (pkg, name) that has a descendant (pkg, name/...).
	parents := make(map[testKey]bool)
	for _, k := range order {
		name := k.test
		for {
			slash := strings.LastIndexByte(name, '/')
			if slash <= 0 {
				break
			}
			name = name[:slash]
			pk := testKey{pkg: k.pkg, test: name}
			if _, exists := tests[pk]; exists {
				parents[pk] = true
			}
		}
	}

	var res domain.ParseResult
	var failedLeaves []testKey
	var failedParents []testKey
	anyTestReplay := ""

	for _, k := range order {
		rec := tests[k]
		if anyTestReplay == "" && rec.replay != "" {
			anyTestReplay = rec.replay
		}
		if parents[k] {
			if rec.terminal == "fail" {
				failedParents = append(failedParents, k)
			}
			continue
		}
		switch rec.terminal {
		case "pass":
			res.SeedsPassed++
		case "fail":
			res.SeedsFailed++
			failedLeaves = append(failedLeaves, k)
		case "skip":
			res.SeedsSkipped++
		}
	}

	// Handle build/compile failures, test timeouts, or parent-only aggregate
	// failures where exitCode != 0 but no leaf test recorded Action="fail".
	if exitCode != 0 && res.SeedsFailed == 0 {
		res.SeedsFailed = 1
	}

	// Select ReplayCmd: prioritize explicit REPLAY: from failing leaf tests,
	// then failing parents, then any test/package/raw/stderr REPLAY:, then Rapid
	// seed replay from failing tests.
	res.ReplayCmd = selectGoTestReplay(tests, failedLeaves, failedParents, anyTestReplay, pkgReplay, rawReplay, stderr, res.SeedsFailed > 0 || exitCode != 0)

	// Failing seeds: every REPLAY:/PIN: line and "seed=N" subtest of a test that
	// did not pass, plus loose package and raw lines.
	var seeds seedCollector
	collect := func(keys []testKey) {
		for _, k := range keys {
			if rec := tests[k]; rec != nil {
				seeds.addTest(k.test, rec.replays, rec.pins)
			}
		}
	}
	collect(failedLeaves)
	collect(failedParents)
	var rest []testKey
	for _, k := range order {
		if rec := tests[k]; rec != nil && rec.terminal != "pass" && rec.terminal != "skip" && !slices.Contains(failedLeaves, k) && !slices.Contains(failedParents, k) {
			rest = append(rest, k)
		}
	}
	collect(rest)
	seeds.addTest("", looseReplays, loosePins)
	res.FailedSeeds = seeds.result()

	lastRunning := lastRunningTest(tests, order, parents)
	res.LastRunningTest = lastRunning

	if res.SeedsFailed > 0 || exitCode != 0 {
		if !crash.started {
			forEachLine(stderr, func(line []byte) { crash.add(string(line)) })
		}
		res.FailureClass, res.FailureFingerprint = computeGoTestFingerprint(goFailure{
			tests: tests, failedLeaves: failedLeaves, failedParents: failedParents,
			pkgOutputs: pkgOutputs, rawLines: rawLines, buildOutputs: buildOutputs, stderr: stderr,
			exitCode: exitCode, crash: &crash, lastRunning: lastRunning,
			buildFailed: buildFailed, setupFailed: setupFailed, noEvents: !sawPackageEvent && len(tests) == 0,
		})
	}

	return res
}

// noteBuildMarker records "FAIL pkg [build failed]" and "[setup failed]".
func noteBuildMarker(line string, buildFailed, setupFailed *bool) {
	if m := reBuildFailed.FindStringSubmatch(line); m != nil {
		if m[1] == "build" {
			*buildFailed = true
		} else {
			*setupFailed = true
		}
	}
}

// lastRunningTest returns the deepest test that started and never reported a
// terminal event, preferring the most recently started.
func lastRunningTest(tests map[testKey]*testRecord, order []testKey, parents map[testKey]bool) string {
	for i := len(order) - 1; i >= 0; i-- {
		k := order[i]
		if rec := tests[k]; rec != nil && rec.terminal == "" && !parents[k] {
			if k.pkg != "" {
				return k.pkg + "/" + k.test
			}
			return k.test
		}
	}
	return ""
}

func selectGoTestReplay(
	tests map[testKey]*testRecord,
	failedLeaves []testKey,
	failedParents []testKey,
	anyTestReplay string,
	pkgReplay string,
	rawReplay string,
	stderr []byte,
	failed bool,
) string {
	for _, k := range failedLeaves {
		if rec := tests[k]; rec != nil && rec.replay != "" {
			return rec.replay
		}
	}
	for _, k := range failedParents {
		if rec := tests[k]; rec != nil && rec.replay != "" {
			return rec.replay
		}
	}
	if anyTestReplay != "" {
		return anyTestReplay
	}
	if pkgReplay != "" {
		return pkgReplay
	}
	if rawReplay != "" {
		return rawReplay
	}
	if cmd := findReplayInBytes(stderr); cmd != "" {
		return cmd
	}
	if failed {
		for _, k := range failedLeaves {
			if rec := tests[k]; rec != nil && rec.rapidReplay != "" {
				return rec.rapidReplay
			}
		}
		for _, k := range failedParents {
			if rec := tests[k]; rec != nil && rec.rapidReplay != "" {
				return rec.rapidReplay
			}
		}
	}
	return ""
}

type goFailure struct {
	tests         map[testKey]*testRecord
	failedLeaves  []testKey
	failedParents []testKey
	pkgOutputs    []string
	rawLines      []string
	buildOutputs  []string
	stderr        []byte
	exitCode      int
	crash         *crashCapture
	lastRunning   string
	buildFailed   bool
	setupFailed   bool
	noEvents      bool
}

// computeGoTestFingerprint classifies a failing go test run from its output
// and fingerprints it within that class.
func computeGoTestFingerprint(f goFailure) (domain.FailureClass, string) {
	const kind = domain.ParserGoTestJSON
	withExit := func(class domain.FailureClass, lines ...string) (domain.FailureClass, string) {
		if fp := FingerprintClass(kind, class, lines...); fp != "" {
			return class, fp
		}
		return class, FingerprintClass(kind, class, fmt.Sprintf("exit_code=%d", f.exitCode))
	}

	switch {
	case f.buildFailed || f.setupFailed:
		class := domain.InfraClass("build")
		if f.setupFailed {
			class = domain.InfraClass("setup")
		}
		var lines []string
		for _, l := range f.buildOutputs {
			if !strings.HasPrefix(l, "#") {
				lines = append(lines, normalizeSourceLines(l))
			}
		}
		if len(lines) == 0 {
			for _, l := range f.pkgOutputs {
				lines = append(lines, normalizeSourceLines(l))
			}
		}
		return withExit(class, lines...)
	case f.crash != nil && f.crash.started:
		if info, ok := f.crash.scan(); ok {
			return withExit(info.class, info.lines()...)
		}
	}

	if f.exitCode != 0 && f.lastRunning != "" {
		// The binary ended while a test was still running: os.Exit, or a kill.
		return withExit(domain.ClassExit, fmt.Sprintf("exit_code=%d", f.exitCode), "last_test="+f.lastRunning)
	}
	if f.noEvents && f.exitCode != 0 {
		return withExit(domain.InfraClass("setup"), f.rawLines...)
	}

	// Assertion or test failure. One block per failing test, deduplicated and
	// sorted after seed normalization, so the same bug at several seeds, or
	// in a chunk with one failing seed or many, is one fingerprint.
	blockFor := func(keys []testKey) []string {
		seen := make(map[string]bool)
		var blocks []string
		for _, k := range keys {
			label := k.test
			if k.pkg != "" {
				label = k.pkg + "/" + k.test
			}
			lines := []string{"test=" + label}
			if rec := f.tests[k]; rec != nil {
				lines = append(lines, rec.outputs...)
			}
			var norm []string
			for _, l := range lines {
				if IsHarnessLine(l) {
					continue
				}
				if n := NormalizeFailureLine(l); n != "" {
					norm = append(norm, n)
				}
			}
			block := strings.Join(norm, "\n")
			if !seen[block] {
				seen[block] = true
				blocks = append(blocks, block)
			}
		}
		slices.Sort(blocks)
		var out []string
		for _, b := range blocks {
			out = append(out, strings.Split(b, "\n")...)
		}
		return out
	}

	fpLines := blockFor(f.failedLeaves)
	if len(fpLines) == 0 {
		fpLines = blockFor(f.failedParents)
	}
	if len(fpLines) == 0 {
		for _, line := range f.pkgOutputs {
			if isInformativeGoTestLine(line) {
				fpLines = append(fpLines, line)
			}
		}
	}
	if len(fpLines) == 0 {
		fpLines = append(fpLines, f.rawLines...)
	}
	if len(fpLines) == 0 {
		fpLines = append(fpLines, tailNonEmptyLines(f.stderr, MaxTailLines)...)
	}
	return withExit(domain.ClassTest, fpLines...)
}

func extractRapidReplay(pkg, test, line string) (string, bool) {
	if !strings.Contains(line, "-rapid.seed=") {
		return "", false
	}
	m := reRapidSeed.FindStringSubmatch(line)
	if len(m) < 2 {
		return "", false
	}
	seed := m[1]
	var b strings.Builder
	b.WriteString("go test")
	if pkg != "" {
		b.WriteByte(' ')
		b.WriteString(pkg)
	}
	if test != "" {
		b.WriteString(" -run=^")
		b.WriteString(test)
		b.WriteByte('$')
	}
	b.WriteString(" -rapid.seed=")
	b.WriteString(seed)
	return sanitizeSingleLine(b.String(), domain.MaxTextLen), true
}

func isInformativeGoTestLine(line string) bool {
	t := strings.TrimSpace(line)
	if t == "" {
		return false
	}
	for _, prefix := range []string{"=== RUN", "=== PAUSE", "=== CONT", "=== NAME", "--- PASS:", "--- SKIP:"} {
		if strings.HasPrefix(t, prefix) {
			return false
		}
	}
	if t == "PASS" || t == "FAIL" {
		return false
	}
	return true
}
