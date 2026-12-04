package parser

import (
	"fmt"
	"strings"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
)

func parseCSVAssert(stdout, stderr []byte, exitCode int) domain.ParseResult {
	var (
		res       domain.ParseResult
		explicit  bool
		failLines []string
		replayCmd string
	)

	scanStream := func(b []byte) {
		forEachLine(b, func(raw []byte) {
			line := string(raw)
			trimmed := strings.TrimSpace(line)
			if trimmed == "" {
				return
			}
			if replayCmd == "" {
				if cmd, ok := extractReplayLine(line); ok {
					replayCmd = cmd
				}
			}

			switch {
			case hasStatusPrefix(trimmed, "PASS"):
				explicit = true
				res.SeedsPassed++
			case hasStatusPrefix(trimmed, "SKIP"):
				explicit = true
				res.SeedsSkipped++
			case hasStatusPrefix(trimmed, "FAIL"):
				explicit = true
				res.SeedsFailed++
				if len(failLines) < MaxFingerprintLines {
					failLines = append(failLines, trimmed)
				}
			default:
				if isDuckDBErrorLine(trimmed) && len(failLines) < MaxFingerprintLines {
					failLines = append(failLines, trimmed)
				}
			}
		})
	}

	scanStream(stdout)
	scanStream(stderr)

	if !explicit {
		if exitCode == 0 {
			res.SeedsPassed = 1
		} else {
			res.SeedsFailed = 1
		}
	} else if exitCode != 0 && res.SeedsFailed == 0 {
		res.SeedsFailed = 1
	}

	if replayCmd != "" {
		res.ReplayCmd = replayCmd
	}

	if res.SeedsFailed > 0 || exitCode != 0 {
		if len(failLines) == 0 {
			failLines = append(failLines, tailNonEmptyLines(stderr, MaxTailLines)...)
		}
		if len(failLines) == 0 {
			failLines = append(failLines, tailNonEmptyLines(stdout, MaxTailLines)...)
		}
		res.FailureClass = domain.ClassTest
		fp := FingerprintClass(domain.ParserCSVAssert, res.FailureClass, failLines...)
		if fp == "" {
			fp = FingerprintClass(domain.ParserCSVAssert, res.FailureClass, fmt.Sprintf("exit_code=%d", exitCode))
		}
		res.FailureFingerprint = fp
	}

	return res
}

func hasStatusPrefix(line, status string) bool {
	if !strings.HasPrefix(line, status) {
		return false
	}
	if len(line) == len(status) {
		return false
	}
	next := line[len(status)]
	return next == ':' || next == ' ' || next == '\t'
}

func isDuckDBErrorLine(line string) bool {
	lower := strings.ToLower(line)
	if strings.Contains(lower, "error:") || strings.Contains(lower, "assertion failed") || strings.Contains(lower, "assert_failed") {
		return true
	}
	if strings.Contains(lower, ".sql") && (strings.Contains(lower, "fail") || strings.Contains(lower, "error") || strings.Contains(lower, "mismatch")) {
		return true
	}
	return false
}
