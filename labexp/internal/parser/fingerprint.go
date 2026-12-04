// Package parser implements pluggable, bounded output parsers and stable
// failure fingerprinting for labexp experiment runners.
package parser

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
)

// Parsing bounds protect against runaway stdout/stderr or oversized summaries.
const (
	MaxSummaryBytes      = 1 << 20  // 1 MiB for custom-json summaries
	MaxScanBytes         = 16 << 20 // 16 MiB cap on stdout/stderr scanned
	MaxScanLineBytes     = 256 * 1024
	MaxFingerprintLines  = 24
	MaxTailLines         = 20
	fingerprintHexPrefix = 16 // 16 bytes = 32 hex chars (128-bit SHA-256 prefix)
)

var (
	reRFC3339       = regexp.MustCompile(`\b\d{4}[-/]\d{2}[-/]\d{2}[T ]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})?(?:\s+UTC)?\b`)
	reClockTime     = regexp.MustCompile(`\b\d{2}:\d{2}:\d{2}(?:\.\d+)?\b`)
	reTempPath      = regexp.MustCompile(`(?:/private)?(?:/var)?/tmp/[^\s:'",)\]]+|/var/folders/[^\s:'",)\]]+`)
	reFuzzCorpus    = regexp.MustCompile(`(testdata/fuzz/[^/\s]+)/[0-9a-fA-F]{16,}`)
	reRapidFailFile = regexp.MustCompile(`(testdata/rapid/[^/\s]+/[^/\s]+)-\d{8,}-\d+\.fail`)
	reHexAddr       = regexp.MustCompile(`\b0x[0-9a-fA-F]+\b`)
	reParenDur      = regexp.MustCompile(`\(\d+(?:\.\d+)?(?:ns|us|µs|μs|ms|s|m|h)\)`)
	reDur           = regexp.MustCompile(`\b\d+(?:\.\d+)?(?:ns|us|µs|μs|ms|s)\b`)
	reGoroutine     = regexp.MustCompile(`\bgoroutine \d+\b`)
	rePID           = regexp.MustCompile(`\bpid[= ]\d+\b`)
	reSpaces        = regexp.MustCompile(`\s+`)
	// Seed values vary per failing seed and must not split one bug into many
	// fingerprints: "seed=N", "seed N", "seed: N", "/seed=N" subtest elements,
	// "-seed=N", "-rapid.seed=N".
	reSeedValue = regexp.MustCompile(`(?i)\bseed(?:\s*[=:]\s*|\s+)-?\d+\b`)
	// DST_SEED, DST_SEED_BASE, DST_SEEDS and any other DST_SEED* variable.
	reDSTSeed = regexp.MustCompile(`\b(DST_SEED\w*)=-?\d+\b`)
	// Harness lines carry the seed and a command, never the failure itself.
	reHarnessLine = regexp.MustCompile(`(?:^|\s)(?:REPLAY|PIN):`)
)

// IsHarnessLine reports whether line is a REPLAY: or PIN: harness line. Those
// lines are excluded from fingerprints.
func IsHarnessLine(line string) bool { return reHarnessLine.MatchString(line) }

// normalizeSeeds replaces seed values with a placeholder.
func normalizeSeeds(s string) string {
	s = reDSTSeed.ReplaceAllString(s, "${1}=<SEED>")
	return reSeedValue.ReplaceAllString(s, "seed=<SEED>")
}

// NormalizeFailureLine strips run-volatile tokens (timestamps, memory
// addresses, temporary paths, elapsed durations, goroutine IDs, and PIDs) so
// identical failures deduplicate cleanly across runs.
func NormalizeFailureLine(line string) string {
	s := sanitizeSingleLine(line, domain.MaxLineLen)
	if s == "" {
		return ""
	}
	s = normalizeSeeds(s)
	s = reRFC3339.ReplaceAllString(s, "<TS>")
	s = reClockTime.ReplaceAllString(s, "<TIME>")
	s = reTempPath.ReplaceAllString(s, "<TMP>")
	s = reFuzzCorpus.ReplaceAllString(s, "${1}/<HASH>")
	s = reRapidFailFile.ReplaceAllString(s, "${1}-<FAILFILE>.fail")
	s = reHexAddr.ReplaceAllString(s, "0x<HEX>")
	s = reParenDur.ReplaceAllString(s, "(<DUR>)")
	s = reDur.ReplaceAllString(s, "<DUR>")
	s = reGoroutine.ReplaceAllString(s, "goroutine <N>")
	s = rePID.ReplaceAllString(s, "pid=<N>")
	s = reSpaces.ReplaceAllString(strings.TrimSpace(s), " ")
	return s
}

// Fingerprint computes a stable 32-character hexadecimal SHA-256 prefix over
// kind and normalized failure lines. If all lines normalize to empty, it
// returns "".
func Fingerprint(kind domain.ParserKind, lines ...string) string {
	return FingerprintClass(kind, domain.ClassNone, lines...)
}

// FingerprintClass is Fingerprint with the failure class hashed in, so the
// same lines under two classes never collide. REPLAY: and PIN: lines are
// excluded. An empty class hashes exactly as Fingerprint always has.
func FingerprintClass(kind domain.ParserKind, class domain.FailureClass, lines ...string) string {
	h := sha256.New()
	_, _ = h.Write([]byte(kind))
	_, _ = h.Write([]byte{'\n'})
	if class != domain.ClassNone {
		_, _ = h.Write([]byte("class=" + string(class)))
		_, _ = h.Write([]byte{'\n'})
	}

	count := 0
	for _, raw := range lines {
		if count >= MaxFingerprintLines {
			break
		}
		if IsHarnessLine(raw) {
			continue
		}
		norm := NormalizeFailureLine(raw)
		if norm == "" {
			continue
		}
		_, _ = h.Write([]byte(norm))
		_, _ = h.Write([]byte{'\n'})
		count++
	}
	if count == 0 {
		return ""
	}
	sum := h.Sum(nil)
	return hex.EncodeToString(sum[:fingerprintHexPrefix])
}

// boundBytes caps input length to MaxScanBytes while preserving both the
// leading diagnostics and trailing failure summary when truncated.
func boundBytes(b []byte) []byte {
	if len(b) <= MaxScanBytes {
		return b
	}
	half := MaxScanBytes / 2
	out := make([]byte, 0, MaxScanBytes+1)
	out = append(out, b[:half]...)
	out = append(out, '\n')
	out = append(out, b[len(b)-half:]...)
	return out
}

// forEachLine iterates over lines in b without failing on arbitrarily long
// lines. Individual lines longer than MaxScanLineBytes are truncated to
// MaxScanLineBytes before yielding.
func forEachLine(b []byte, fn func(line []byte)) {
	b = boundBytes(b)
	for len(b) > 0 {
		idx := bytes.IndexByte(b, '\n')
		var line []byte
		if idx < 0 {
			line = b
			b = nil
		} else {
			line = b[:idx]
			b = b[idx+1:]
		}
		if len(line) > 0 && line[len(line)-1] == '\r' {
			line = line[:len(line)-1]
		}
		if len(line) > MaxScanLineBytes {
			line = line[:MaxScanLineBytes]
		}
		fn(line)
	}
}

// tailNonEmptyLines collects up to limit non-empty lines from the tail of b.
func tailNonEmptyLines(b []byte, limit int) []string {
	if limit <= 0 || len(b) == 0 {
		return nil
	}
	ring := make([]string, limit)
	n := 0
	forEachLine(b, func(raw []byte) {
		s := strings.TrimSpace(string(raw))
		if s == "" {
			return
		}
		ring[n%limit] = s
		n++
	})
	if n == 0 {
		return nil
	}
	if n <= limit {
		return ring[:n]
	}
	out := make([]string, limit)
	start := n % limit
	copy(out, ring[start:])
	copy(out[limit-start:], ring[:start])
	return out
}

// extractReplayLine extracts the verbatim command following a "REPLAY:" marker
// (preceded by start-of-line or whitespace).
func extractReplayLine(line string) (string, bool) {
	const marker = "REPLAY:"
	searchFrom := 0
	for searchFrom < len(line) {
		rel := strings.Index(line[searchFrom:], marker)
		if rel < 0 {
			return "", false
		}
		idx := searchFrom + rel
		if idx == 0 || line[idx-1] == ' ' || line[idx-1] == '\t' {
			cmd := strings.TrimSpace(line[idx+len(marker):])
			if cmd != "" {
				return sanitizeSingleLine(cmd, domain.MaxTextLen), true
			}
			return "", false
		}
		searchFrom = idx + len(marker)
	}
	return "", false
}

// findReplayInStreams scans primary then secondary byte streams for the first
// verbatim REPLAY: line.
func findReplayInStreams(primary, secondary []byte) string {
	if cmd := findReplayInBytes(primary); cmd != "" {
		return cmd
	}
	return findReplayInBytes(secondary)
}

func findReplayInBytes(b []byte) string {
	found := ""
	forEachLine(b, func(raw []byte) {
		if found != "" {
			return
		}
		if cmd, ok := extractReplayLine(string(raw)); ok {
			found = cmd
		}
	})
	return found
}

// sanitizeSingleLine preserves valid single-line UTF-8 strings verbatim up to
// maxLen bytes, sanitizing invalid UTF-8, NULs, or newlines if present.
func sanitizeSingleLine(s string, maxLen int) string {
	domain.Assert(maxLen > 0, "sanitizeSingleLine maxLen must be > 0")
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "")
	}
	if strings.ContainsRune(s, 0) {
		s = strings.ReplaceAll(s, "\x00", "")
	}
	if strings.ContainsAny(s, "\r\n") {
		s = strings.ReplaceAll(s, "\r", " ")
		s = strings.ReplaceAll(s, "\n", " ")
	}
	s = strings.TrimSpace(s)
	if len(s) <= maxLen {
		return s
	}
	// Truncate cleanly at a UTF-8 rune boundary.
	cut := maxLen
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return strings.TrimSpace(s[:cut])
}
