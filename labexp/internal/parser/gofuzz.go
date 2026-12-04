package parser

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
)

var (
	reFuzzCorpusWritten = regexp.MustCompile(`Failing input written to\s+(testdata/fuzz/[^\s]+)`)
	reFuzzStats         = regexp.MustCompile(`execs:\s+(\d+)\b.*new interesting:\s+(\d+)\s+\(total:\s+(\d+)\)`)
)

func parseGoFuzz(stdout, stderr []byte, exitCode int) domain.ParseResult {
	var (
		sawFail       = exitCode != 0
		corpusPath    string
		replayCmd     string
		explicitReply string
		expectReRun   bool
		failLines     []string
		metrics       map[string]float64
	)

	scanStream := func(b []byte) {
		forEachLine(b, func(raw []byte) {
			line := string(raw)
			trimmed := strings.TrimSpace(line)
			if trimmed == "" {
				return
			}

			if expectReRun {
				expectReRun = false
				if replayCmd == "" && strings.HasPrefix(trimmed, "go test") {
					replayCmd = sanitizeSingleLine(trimmed, domain.MaxTextLen)
				}
			}

			if explicitReply == "" {
				if cmd, ok := extractReplayLine(line); ok {
					explicitReply = cmd
				}
			}

			if strings.HasPrefix(trimmed, "fuzz:") {
				if m := reFuzzStats.FindStringSubmatch(trimmed); len(m) == 4 {
					execs, err1 := strconv.ParseFloat(m[1], 64)
					newInt, err2 := strconv.ParseFloat(m[2], 64)
					total, err3 := strconv.ParseFloat(m[3], 64)
					if err1 == nil && err2 == nil && err3 == nil {
						if metrics == nil {
							metrics = make(map[string]float64, 3)
						}
						metrics["fuzz_execs"] = execs
						metrics["fuzz_new_interesting"] = newInt
						metrics["fuzz_corpus_total"] = total
					}
				}
				return
			}

			if trimmed == "To re-run:" {
				expectReRun = true
				return
			}

			if replayCmd == "" && strings.HasPrefix(trimmed, "go test -run=") {
				replayCmd = sanitizeSingleLine(trimmed, domain.MaxTextLen)
			}

			if corpusPath == "" {
				if m := reFuzzCorpusWritten.FindStringSubmatch(trimmed); len(m) == 2 {
					corpusPath = m[1]
				}
			}

			if trimmed == "FAIL" || strings.HasPrefix(trimmed, "--- FAIL:") || strings.HasPrefix(trimmed, "FAIL\t") || strings.HasPrefix(trimmed, "FAIL ") {
				sawFail = true
			}

			if isFuzzFailureDetail(trimmed) && len(failLines) < MaxFingerprintLines {
				failLines = append(failLines, trimmed)
			}
		})
	}

	scanStream(stdout)
	scanStream(stderr)

	var res domain.ParseResult
	res.Metrics = metrics

	if !sawFail {
		res.SeedsPassed = 1
		if explicitReply != "" {
			res.ReplayCmd = explicitReply
		}
		return res
	}

	res.SeedsFailed = 1

	// Prefer explicit "go test -run=..." from Go's "To re-run:" section,
	// falling back to REPLAY: line, then synthesizing from testdata/fuzz/<Target>/<hash>.
	switch {
	case replayCmd != "":
		res.ReplayCmd = replayCmd
	case explicitReply != "":
		res.ReplayCmd = explicitReply
	case corpusPath != "":
		if synth := fuzzReplayFromCorpusPath(corpusPath); synth != "" {
			res.ReplayCmd = synth
		}
	}

	if corpusPath != "" && len(failLines) < MaxFingerprintLines {
		failLines = append(failLines, "corpus="+corpusPath)
	}
	if len(failLines) == 0 {
		failLines = append(failLines, tailNonEmptyLines(stderr, MaxTailLines)...)
	}
	if len(failLines) == 0 {
		failLines = append(failLines, tailNonEmptyLines(stdout, MaxTailLines)...)
	}
	res.FailureClass = domain.ClassTest
	fp := FingerprintClass(domain.ParserGoFuzz, res.FailureClass, failLines...)
	if fp == "" {
		fp = FingerprintClass(domain.ParserGoFuzz, res.FailureClass, fmt.Sprintf("exit_code=%d", exitCode))
	}
	res.FailureFingerprint = fp
	return res
}

func fuzzReplayFromCorpusPath(corpusPath string) string {
	// Expected shape: testdata/fuzz/<Target>/<hash>
	const prefix = "testdata/fuzz/"
	if !strings.HasPrefix(corpusPath, prefix) {
		return ""
	}
	rest := strings.TrimPrefix(corpusPath, prefix)
	parts := strings.SplitN(rest, "/", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return ""
	}
	return sanitizeSingleLine("go test -run="+parts[0]+"/"+parts[1], domain.MaxTextLen)
}

func isFuzzFailureDetail(trimmed string) bool {
	if trimmed == "" || trimmed == "PASS" || trimmed == "FAIL" || trimmed == "To re-run:" {
		return false
	}
	if strings.HasPrefix(trimmed, "ok\t") || strings.HasPrefix(trimmed, "exit status ") || strings.HasPrefix(trimmed, "go test -run=") {
		return false
	}
	if strings.HasPrefix(trimmed, "Failing input written to ") {
		return false
	}
	return true
}
