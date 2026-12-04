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

	// Exit status 2 is a usage or setup error (INTERFACE.md section 4.7).
	if exitCode == 2 {
		res.FailureClass = domain.InfraClass("setup")
		res.FailureFingerprint = exitFingerprint(domain.ParserExitCode, res.FailureClass, exitCode, stdout, stderr)
		return res
	}

	// A Go program that panics or crashes leaves the runtime's dump behind.
	var crash crashCapture
	forEachLine(stderr, func(line []byte) { crash.add(string(line)) })
	if !crash.started {
		forEachLine(stdout, func(line []byte) { crash.add(string(line)) })
	}
	if info, ok := crash.scan(); ok {
		res.FailureClass = info.class
		res.FailureFingerprint = FingerprintClass(domain.ParserExitCode, info.class, info.lines()...)
		if res.FailureFingerprint != "" {
			return res
		}
	}

	res.FailureClass = domain.ClassTest
	res.FailureFingerprint = exitFingerprint(domain.ParserExitCode, res.FailureClass, exitCode, stdout, stderr)
	return res
}

// exitFingerprint hashes the tail of stderr (else stdout) under class, falling
// back to the exit code when both are empty.
func exitFingerprint(kind domain.ParserKind, class domain.FailureClass, exitCode int, stdout, stderr []byte) string {
	tail := tailNonEmptyLines(stderr, MaxTailLines)
	if len(tail) == 0 {
		tail = tailNonEmptyLines(stdout, MaxTailLines)
	}
	fp := FingerprintClass(kind, class, tail...)
	if fp == "" {
		fp = FingerprintClass(kind, class, fmt.Sprintf("exit_code=%d", exitCode))
	}
	return fp
}
