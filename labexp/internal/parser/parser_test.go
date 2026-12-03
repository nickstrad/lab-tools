package parser_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/parser"
)

func TestFingerprintStabilityAndDistinction(t *testing.T) {
	run1 := []string{
		"2026-12-03T15:17:19.123456Z ERROR ptr=0xc0001a2000 path=/tmp/TestSim847291/001/state.db elapsed=0.42s",
		"--- FAIL: TestE1/seed=42 (0.14s)",
		"goroutine 19 [running]:",
		"pid=12345 invariant broken: checksum mismatch",
	}
	run2 := []string{
		"2026-12-04T09:01:02.999999Z ERROR ptr=0x7f8a99ff0080 path=/var/tmp/TestSim111111/002/state.db elapsed=3.91s",
		"--- FAIL: TestE1/seed=42 (1.89s)",
		"goroutine 402 [running]:",
		"pid 99999 invariant broken: checksum mismatch",
	}

	fp1 := parser.Fingerprint(domain.ParserGoTestJSON, run1...)
	fp2 := parser.Fingerprint(domain.ParserGoTestJSON, run2...)
	if fp1 == "" || len(fp1) != 32 {
		t.Fatalf("unexpected fingerprint %q (len %d)", fp1, len(fp1))
	}
	if fp1 != fp2 {
		t.Fatalf("fingerprints differed across volatile tokens:\nfp1=%s\nfp2=%s", fp1, fp2)
	}

	// Different failure message must produce a different fingerprint.
	other := []string{"invariant broken: different root cause"}
	fpOther := parser.Fingerprint(domain.ParserGoTestJSON, other...)
	if fpOther == fp1 {
		t.Fatalf("different failures collided on fingerprint %s", fp1)
	}

	// Different parser kind must produce a different fingerprint.
	fpDiffKind := parser.Fingerprint(domain.ParserExitCode, run1...)
	if fpDiffKind == fp1 {
		t.Fatalf("different parser kinds collided on fingerprint %s", fp1)
	}

	// Empty lines return empty string.
	if got := parser.Fingerprint(domain.ParserExitCode, "", "   \t  "); got != "" {
		t.Fatalf("empty input fingerprint = %q, want empty", got)
	}
}

func TestParseExitCode(t *testing.T) {
	res, err := parser.Parse(domain.ParserExitCode, []byte("ok\n"), nil, 0, "")
	if err != nil {
		t.Fatalf("Parse exit 0 failed: %v", err)
	}
	if res.SeedsPassed != 1 || res.SeedsFailed != 0 || res.SeedsSkipped != 0 || res.FailureFingerprint != "" {
		t.Fatalf("unexpected pass result: %+v", res)
	}

	stderr := []byte("2026-12-03T10:00:00Z boom at 0xc0001234\nREPLAY: objsim -scenario toy-chaos-100 -seed 42\n")
	resFail, err := parser.Parse(domain.ParserExitCode, nil, stderr, 1, "")
	if err != nil {
		t.Fatalf("Parse exit 1 failed: %v", err)
	}
	if resFail.SeedsPassed != 0 || resFail.SeedsFailed != 1 {
		t.Fatalf("unexpected fail counts: %+v", resFail)
	}
	if resFail.ReplayCmd != "objsim -scenario toy-chaos-100 -seed 42" {
		t.Fatalf("ReplayCmd = %q, want exact verbatim command", resFail.ReplayCmd)
	}
	if resFail.FailureFingerprint == "" {
		t.Fatal("expected non-empty FailureFingerprint")
	}

	// Nonzero exit with empty output still gets a deterministic fingerprint.
	resEmpty, err := parser.Parse(domain.ParserExitCode, nil, nil, 137, "")
	if err != nil {
		t.Fatalf("Parse exit 137 failed: %v", err)
	}
	if resEmpty.SeedsFailed != 1 || resEmpty.FailureFingerprint == "" {
		t.Fatalf("unexpected empty-output fail result: %+v", resEmpty)
	}
}

func TestParseGoTestJSONSubtestsReplayAndRapid(t *testing.T) {
	stream := strings.Join([]string{
		`{"Action":"run","Package":"example.com/obj","Test":"TestE1"}`,
		`{"Action":"run","Package":"example.com/obj","Test":"TestE1/seed=1"}`,
		`{"Action":"pass","Package":"example.com/obj","Test":"TestE1/seed=1","Elapsed":0.11}`,
		`{"Action":"run","Package":"example.com/obj","Test":"TestE1/seed=2"}`,
		`{"Action":"output","Package":"example.com/obj","Test":"TestE1/seed=2","Output":"    sim_test.go:142: invariant E1 violated: missing key\n"}`,
		`{"Action":"output","Package":"example.com/obj","Test":"TestE1/seed=2","Output":"    sim_test.go:143: REPLAY: DST_SEED_BASE=2 DST_SEEDS=1 go test ./test/e2e -run '^TestE1$' -count=1\n"}`,
		`{"Action":"fail","Package":"example.com/obj","Test":"TestE1/seed=2","Elapsed":0.23}`,
		`{"Action":"run","Package":"example.com/obj","Test":"TestE1/seed=3"}`,
		`{"Action":"skip","Package":"example.com/obj","Test":"TestE1/seed=3","Elapsed":0.01}`,
		`{"Action":"fail","Package":"example.com/obj","Test":"TestE1","Elapsed":0.35}`,
		`{"Action":"run","Package":"example.com/obj","Test":"TestStandalone"}`,
		`{"Action":"pass","Package":"example.com/obj","Test":"TestStandalone","Elapsed":0.02}`,
		`{"Action":"fail","Package":"example.com/obj","Elapsed":0.40}`,
	}, "\n") + "\n"

	res, err := parser.Parse(domain.ParserGoTestJSON, []byte(stream), nil, 1, "")
	if err != nil {
		t.Fatalf("Parse go-test-json failed: %v", err)
	}
	// Leaf tests: seed=1 (pass), seed=2 (fail), seed=3 (skip), TestStandalone (pass).
	// Parent TestE1 must NOT be double-counted.
	if res.SeedsPassed != 2 || res.SeedsFailed != 1 || res.SeedsSkipped != 1 {
		t.Fatalf("counts = (pass=%d fail=%d skip=%d), want (2, 1, 1)", res.SeedsPassed, res.SeedsFailed, res.SeedsSkipped)
	}
	wantReplay := `DST_SEED_BASE=2 DST_SEEDS=1 go test ./test/e2e -run '^TestE1$' -count=1`
	if res.ReplayCmd != wantReplay {
		t.Fatalf("ReplayCmd = %q, want %q", res.ReplayCmd, wantReplay)
	}
	if res.FailureFingerprint == "" {
		t.Fatal("expected non-empty FailureFingerprint")
	}

	// Rapid failure extraction when no REPLAY: line is present.
	rapidStream := strings.Join([]string{
		`{"Action":"run","Package":"example.com/obj/internal/erasure","Test":"TestPropRoundTrip"}`,
		`{"Action":"output","Package":"example.com/obj/internal/erasure","Test":"TestPropRoundTrip","Output":"    [rapid] failed after 17 tests: mismatch\n"}`,
		`{"Action":"output","Package":"example.com/obj/internal/erasure","Test":"TestPropRoundTrip","Output":"    [rapid] To reproduce, specify -run=\"TestPropRoundTrip\" -rapid.failfile=\"testdata/rapid/TestPropRoundTrip/TestPropRoundTrip-20261203151719-1234.fail\" (or -rapid.seed=9876543210123)\n"}`,
		`{"Action":"fail","Package":"example.com/obj/internal/erasure","Test":"TestPropRoundTrip","Elapsed":0.42}`,
	}, "\n") + "\n"

	rapidRes, err := parser.Parse(domain.ParserGoTestJSON, []byte(rapidStream), nil, 1, "")
	if err != nil {
		t.Fatalf("Parse rapid go-test-json failed: %v", err)
	}
	if rapidRes.SeedsFailed != 1 || rapidRes.SeedsPassed != 0 {
		t.Fatalf("unexpected rapid counts: %+v", rapidRes)
	}
	wantRapidReplay := "go test example.com/obj/internal/erasure -run=^TestPropRoundTrip$ -rapid.seed=9876543210123"
	if rapidRes.ReplayCmd != wantRapidReplay {
		t.Fatalf("rapid ReplayCmd = %q, want %q", rapidRes.ReplayCmd, wantRapidReplay)
	}

	// Build failure (non-JSON output, nonzero exit).
	buildRes, err := parser.Parse(domain.ParserGoTestJSON, []byte("# example.com/obj\n./foo.go:10:2: undefined: bar\n"), nil, 2, "")
	if err != nil {
		t.Fatalf("Parse build error failed: %v", err)
	}
	if buildRes.SeedsFailed != 1 || buildRes.FailureFingerprint == "" {
		t.Fatalf("unexpected build error result: %+v", buildRes)
	}
}

func TestParseGoFuzz(t *testing.T) {
	passOut := `fuzz: elapsed: 0s, gathering baseline coverage: 0/12 completed
fuzz: elapsed: 0s, gathering baseline coverage: 12/12 completed, now fuzzing with 1 workers
fuzz: elapsed: 3s, execs: 145230 (48410/sec), new interesting: 4 (total: 16)
PASS
ok  	github.com/nickstrad/object-store/internal/erasure	3.012s
`
	passRes, err := parser.Parse(domain.ParserGoFuzz, []byte(passOut), nil, 0, "")
	if err != nil {
		t.Fatalf("Parse go-fuzz pass failed: %v", err)
	}
	if passRes.SeedsPassed != 1 || passRes.SeedsFailed != 0 || passRes.FailureFingerprint != "" {
		t.Fatalf("unexpected passRes: %+v", passRes)
	}
	if passRes.Metrics["fuzz_execs"] != 145230 || passRes.Metrics["fuzz_new_interesting"] != 4 || passRes.Metrics["fuzz_corpus_total"] != 16 {
		t.Fatalf("unexpected fuzz metrics: %+v", passRes.Metrics)
	}

	failOut1 := `fuzz: elapsed: 0s, gathering baseline coverage: 5/5 completed, now fuzzing with 1 workers
fuzz: minimizing 42-byte failing input file
--- FAIL: FuzzGF256 (1.23s)
    --- FAIL: FuzzGF256 (0.00s)
        gf256_test.go:42: decode mismatch: got 0x01 want 0x02

    Failing input written to testdata/fuzz/FuzzGF256/a1b2c3d4e5f60708
    To re-run:
    go test -run=FuzzGF256/a1b2c3d4e5f60708
FAIL
exit status 1
`
	failOut2 := `fuzz: elapsed: 0s, gathering baseline coverage: 5/5 completed, now fuzzing with 1 workers
--- FAIL: FuzzGF256 (4.87s)
    --- FAIL: FuzzGF256 (0.01s)
        gf256_test.go:42: decode mismatch: got 0xff want 0xaa

    Failing input written to testdata/fuzz/FuzzGF256/deadbeefcafebabe
    To re-run:
    go test -run=FuzzGF256/deadbeefcafebabe
FAIL
exit status 1
`
	failRes1, err := parser.Parse(domain.ParserGoFuzz, []byte(failOut1), nil, 1, "")
	if err != nil {
		t.Fatalf("Parse go-fuzz fail1 failed: %v", err)
	}
	failRes2, err := parser.Parse(domain.ParserGoFuzz, []byte(failOut2), nil, 1, "")
	if err != nil {
		t.Fatalf("Parse go-fuzz fail2 failed: %v", err)
	}
	if failRes1.SeedsFailed != 1 || failRes1.SeedsPassed != 0 {
		t.Fatalf("unexpected failRes1 counts: %+v", failRes1)
	}
	if failRes1.ReplayCmd != "go test -run=FuzzGF256/a1b2c3d4e5f60708" {
		t.Fatalf("ReplayCmd = %q", failRes1.ReplayCmd)
	}
	if failRes1.FailureFingerprint == "" || failRes1.FailureFingerprint != failRes2.FailureFingerprint {
		t.Fatalf("expected deduplicated fuzz fingerprints: fp1=%q fp2=%q", failRes1.FailureFingerprint, failRes2.FailureFingerprint)
	}

	// Corpus-only fallback when "To re-run:" was truncated.
	truncated := "--- FAIL: FuzzGF256 (0.1s)\nFailing input written to testdata/fuzz/FuzzGF256/0123456789abcdef\nFAIL\n"
	truncRes, err := parser.Parse(domain.ParserGoFuzz, []byte(truncated), nil, 1, "")
	if err != nil {
		t.Fatalf("Parse truncated fuzz failed: %v", err)
	}
	if truncRes.ReplayCmd != "go test -run=FuzzGF256/0123456789abcdef" {
		t.Fatalf("synthesized ReplayCmd = %q", truncRes.ReplayCmd)
	}
}

func TestParseCSVAssert(t *testing.T) {
	passRes, err := parser.Parse(domain.ParserCSVAssert, []byte("PASS: 01_latency.sql\nPASS: 02_errors.sql\n"), nil, 0, "")
	if err != nil {
		t.Fatalf("Parse csv-assert pass failed: %v", err)
	}
	if passRes.SeedsPassed != 2 || passRes.SeedsFailed != 0 || passRes.FailureFingerprint != "" {
		t.Fatalf("unexpected csv-assert passRes: %+v", passRes)
	}

	stdout := []byte("PASS: 01_latency.sql\nFAIL: 02_budget.sql\nSKIP: 03_optional.sql\nREPLAY: duckdb -bail :memory: < 02_budget.sql\n")
	stderr := []byte("Invalid Error: Assertion failed in 02_budget.sql: expected 0 violations, got 3\n")
	failRes, err := parser.Parse(domain.ParserCSVAssert, stdout, stderr, 1, "")
	if err != nil {
		t.Fatalf("Parse csv-assert fail failed: %v", err)
	}
	if failRes.SeedsPassed != 1 || failRes.SeedsFailed != 1 || failRes.SeedsSkipped != 1 {
		t.Fatalf("unexpected csv-assert fail counts: %+v", failRes)
	}
	if failRes.ReplayCmd != "duckdb -bail :memory: < 02_budget.sql" {
		t.Fatalf("ReplayCmd = %q", failRes.ReplayCmd)
	}
	if failRes.FailureFingerprint == "" {
		t.Fatal("expected non-empty FailureFingerprint")
	}
}

func TestParseCustomJSON(t *testing.T) {
	dir := t.TempDir()

	validPath := filepath.Join(dir, "summary.json")
	validBody := `{
  "passed": 10,
  "failed": 2,
  "skipped": 1,
  "failure_fingerprint": "custom-fp-1",
  "replay_cmd": "my-harness --seed 7",
  "metrics": {"p99_ms": 14.5, "ops": 5000}
}`
	if err := os.WriteFile(validPath, []byte(validBody), 0o600); err != nil {
		t.Fatal(err)
	}

	res, err := parser.Parse(domain.ParserCustomJSON, nil, nil, 1, validPath)
	if err != nil {
		t.Fatalf("Parse custom-json failed: %v", err)
	}
	if res.SeedsPassed != 10 || res.SeedsFailed != 2 || res.SeedsSkipped != 1 {
		t.Fatalf("unexpected counts: %+v", res)
	}
	if res.FailureFingerprint != "custom-fp-1" || res.ReplayCmd != "my-harness --seed 7" {
		t.Fatalf("unexpected fingerprint/replay: %+v", res)
	}
	if res.Metrics["p99_ms"] != 14.5 || res.Metrics["ops"] != 5000 {
		t.Fatalf("unexpected metrics: %+v", res.Metrics)
	}

	// Missing summaryPath.
	if _, err := parser.Parse(domain.ParserCustomJSON, nil, nil, 0, ""); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("empty summaryPath err = %v, want ErrInvalid", err)
	}

	// Oversized file > 1 MiB.
	bigPath := filepath.Join(dir, "big.json")
	if err := os.WriteFile(bigPath, bytes.Repeat([]byte(" "), parser.MaxSummaryBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := parser.Parse(domain.ParserCustomJSON, nil, nil, 0, bigPath); !errors.Is(err, parser.ErrSummaryTooLarge) {
		t.Fatalf("oversized summary err = %v, want ErrSummaryTooLarge", err)
	}

	// Invalid JSON payloads.
	badPayloads := []string{
		`{"passed": -1}`,
		`{"unknown": 1}`,
		`[]`,
		`null`,
		`{"passed": 1} {"passed": 2}`,
		`{"passed": 1, "replay_cmd": "line1\nline2"}`,
	}
	for _, body := range badPayloads {
		if _, err := parser.ParseCustomJSON([]byte(body), nil, nil, 0); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("ParseCustomJSON(%s) err = %v, want ErrInvalid", body, err)
		}
	}

	// Unknown parser kind.
	if _, err := parser.Parse(domain.ParserKind("bogus"), nil, nil, 0, ""); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("unknown kind err = %v, want ErrInvalid", err)
	}
}
