package parser

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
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
}

func parseGoTestJSON(stdout, stderr []byte, exitCode int) domain.ParseResult {
	tests := make(map[testKey]*testRecord)
	var order []testKey
	var pkgOutputs []string
	var rawLines []string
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

	forEachLine(stdout, func(line []byte) {
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			return
		}
		if trimmed[0] != '{' {
			s := string(trimmed)
			if len(rawLines) < maxNonJSONRawLines {
				rawLines = append(rawLines, s)
			}
			if rawReplay == "" {
				if cmd, ok := extractReplayLine(s); ok {
					rawReplay = cmd
				}
			}
			return
		}

		var ev goTestEvent
		if err := json.Unmarshal(trimmed, &ev); err != nil {
			s := string(trimmed)
			if len(rawLines) < maxNonJSONRawLines {
				rawLines = append(rawLines, s)
			}
			if rawReplay == "" {
				if cmd, ok := extractReplayLine(s); ok {
					rawReplay = cmd
				}
			}
			return
		}

		if ev.Test == "" {
			if ev.Action == "output" && ev.Output != "" {
				outLine := strings.TrimRight(ev.Output, "\r\n")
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

	if res.SeedsFailed > 0 || exitCode != 0 {
		res.FailureFingerprint = computeGoTestFingerprint(tests, failedLeaves, failedParents, pkgOutputs, rawLines, stderr, exitCode)
	}

	return res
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

func computeGoTestFingerprint(
	tests map[testKey]*testRecord,
	failedLeaves []testKey,
	failedParents []testKey,
	pkgOutputs []string,
	rawLines []string,
	stderr []byte,
	exitCode int,
) string {
	var fpLines []string
	appendFromKeys := func(keys []testKey) {
		for _, k := range keys {
			if len(fpLines) >= MaxFingerprintLines {
				return
			}
			label := k.test
			if k.pkg != "" {
				label = k.pkg + "/" + k.test
			}
			fpLines = append(fpLines, "test="+label)
			if rec := tests[k]; rec != nil {
				for _, line := range rec.outputs {
					if len(fpLines) >= MaxFingerprintLines {
						return
					}
					fpLines = append(fpLines, line)
				}
			}
		}
	}

	appendFromKeys(failedLeaves)
	if len(fpLines) == 0 {
		appendFromKeys(failedParents)
	}
	if len(fpLines) == 0 {
		for _, line := range pkgOutputs {
			if len(fpLines) >= MaxFingerprintLines {
				break
			}
			if isInformativeGoTestLine(line) {
				fpLines = append(fpLines, line)
			}
		}
	}
	if len(fpLines) == 0 {
		fpLines = append(fpLines, rawLines...)
	}
	if len(fpLines) == 0 {
		fpLines = append(fpLines, tailNonEmptyLines(stderr, MaxTailLines)...)
	}
	if fp := Fingerprint(domain.ParserGoTestJSON, fpLines...); fp != "" {
		return fp
	}
	return Fingerprint(domain.ParserGoTestJSON, fmt.Sprintf("exit_code=%d", exitCode))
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
