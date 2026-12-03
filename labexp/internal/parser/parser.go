package parser

import (
	"fmt"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
)

// Parse invokes the parser selected by kind over bounded stdout/stderr output
// (and summaryPath for custom-json), returning a validated domain.ParseResult.
func Parse(kind domain.ParserKind, stdout, stderr []byte, exitCode int, summaryPath string) (domain.ParseResult, error) {
	if !kind.Valid() {
		return domain.ParseResult{}, fmt.Errorf("%w: unknown parser kind %q", domain.ErrInvalid, kind)
	}

	var (
		res domain.ParseResult
		err error
	)
	switch kind {
	case domain.ParserExitCode:
		res = parseExitCode(stdout, stderr, exitCode)
	case domain.ParserGoTestJSON:
		res = parseGoTestJSON(stdout, stderr, exitCode)
	case domain.ParserGoFuzz:
		res = parseGoFuzz(stdout, stderr, exitCode)
	case domain.ParserCSVAssert:
		res = parseCSVAssert(stdout, stderr, exitCode)
	case domain.ParserCustomJSON:
		res, err = parseCustomJSONFile(summaryPath, stdout, stderr, exitCode)
		if err != nil {
			return domain.ParseResult{}, err
		}
	default:
		domain.Assertf(false, "unhandled parser kind %q", kind)
	}

	domain.Assertf(res.Validate() == nil, "parser %q produced invalid ParseResult: %v", kind, res.Validate())
	return res, nil
}

func parseExitCode(stdout, stderr []byte, exitCode int) domain.ParseResult {
	if exitCode == 0 {
		return domain.ParseResult{
			SeedsPassed: 1,
		}
	}

	res := domain.ParseResult{
		SeedsFailed: 1,
		ReplayCmd:   findReplayInStreams(stderr, stdout),
	}

	tail := tailNonEmptyLines(stderr, MaxTailLines)
	if len(tail) == 0 {
		tail = tailNonEmptyLines(stdout, MaxTailLines)
	}
	fp := Fingerprint(domain.ParserExitCode, tail...)
	if fp == "" {
		fp = Fingerprint(domain.ParserExitCode, fmt.Sprintf("exit_code=%d", exitCode))
	}
	res.FailureFingerprint = fp
	return res
}
