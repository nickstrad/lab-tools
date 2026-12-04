package local

import (
	"fmt"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/parser"
)

// classifyParsed settles the failure class and fingerprint of an invocation
// that did not pass, combining what the parser read from the output with
// evidence only the runner has: the cgroup OOM counter and the exit signal.
//
// Precedence: oom (cgroup counter only), then the parser's infra, panic, crash
// and timeout classes, then a foreign signal (including a SIGKILL labexp did
// not send), then whatever the parser said (test, exit).
func classifyParsed(kind domain.ParserKind, p domain.ParseResult, inv singleInvocation, code int) domain.ParseResult {
	switch {
	case inv.oomKilled:
		p.FailureClass = domain.ClassOOM
		p.FailureFingerprint = parser.FingerprintClass(kind, domain.ClassOOM, lastTestLines("oom", p.LastRunningTest)...)
	case p.FailureClass.IsInfra(), p.FailureClass == domain.ClassPanic, p.FailureClass == domain.ClassCrash, p.FailureClass == domain.ClassTimeout:
		// Already decided from the output.
	case inv.signal != "":
		p.FailureClass = domain.ClassCrash
		p.FailureFingerprint = parser.FingerprintClass(kind, domain.ClassCrash, lastTestLines("signal="+inv.signal, p.LastRunningTest)...)
	}
	if p.FailureClass == domain.ClassNone {
		p.FailureClass = domain.ClassTest
	}
	if p.FailureFingerprint == "" {
		p.FailureFingerprint = parser.FingerprintClass(kind, p.FailureClass, fmt.Sprintf("exit_code=%d", code))
	}
	return p
}

// hardTimeoutResult is the outcome of labexp's own timeoutSec kill: status
// stays incomplete, the class is timeout-hard and the fingerprint is the last
// running test. parsed is whatever the parser made of the (possibly partial)
// output; only its failing seeds and last running test are used.
func hardTimeoutResult(kind domain.ParserKind, parsed domain.ParseResult) domain.ParseResult {
	out := domain.ParseResult{
		FailureClass:    domain.ClassTimeoutHard,
		FailedSeeds:     parsed.FailedSeeds,
		ReplayCmd:       parsed.ReplayCmd,
		LastRunningTest: parsed.LastRunningTest,
	}
	out.FailureFingerprint = parser.FingerprintClass(kind, domain.ClassTimeoutHard, lastTestLines("timeout", parsed.LastRunningTest)...)
	return out
}

// infraResult is the outcome of a failure outside the experiment itself.
func infraResult(reason, fingerprint string) domain.ParseResult {
	return domain.ParseResult{FailureClass: domain.InfraClass(reason), FailureFingerprint: fingerprint}
}

func lastTestLines(head, last string) []string {
	if last == "" {
		return []string{head}
	}
	return []string{head, "last_test=" + last}
}
