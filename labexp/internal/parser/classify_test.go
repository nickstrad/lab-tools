package parser

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/quick"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
)

func loadJSON(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func parseGo(t *testing.T, name string, exit int) domain.ParseResult {
	t.Helper()
	res, err := Parse(domain.ParserGoTestJSON, loadJSON(t, name), nil, exit, "")
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// Real go test -json output (go1.26) for each crash class of the toy module.
func TestGoTestClasses(t *testing.T) {
	cases := []struct {
		file  string
		exit  int
		class domain.FailureClass
	}{
		{"panic.json", 1, domain.ClassPanic},
		{"segv.json", 1, domain.ClassCrash},
		{"exit.json", 1, domain.ClassExit},
		{"timeout.json", 1, domain.ClassTimeout},
		{"seeded-10.json", 1, domain.ClassTest},
		{"build.json", 1, domain.InfraClass("build")},
		{"setup.json", 1, domain.InfraClass("setup")},
	}
	seen := map[string]string{}
	for _, tc := range cases {
		res := parseGo(t, tc.file, tc.exit)
		if res.FailureClass != tc.class {
			t.Errorf("%s: class = %q, want %q", tc.file, res.FailureClass, tc.class)
		}
		if res.FailureFingerprint == "" {
			t.Errorf("%s: empty fingerprint", tc.file)
		}
		if prev, dup := seen[res.FailureFingerprint]; dup {
			t.Errorf("%s and %s share fingerprint %s", tc.file, prev, res.FailureFingerprint)
		}
		seen[res.FailureFingerprint] = tc.file
	}
}

func TestPanicFingerprintUsesMessageAndInRepoFrames(t *testing.T) {
	var c crashCapture
	for _, l := range []string{
		"panic: assignment to entry in nil map [recovered, repanicked]",
		"",
		"goroutine 7 [running]:",
		"testing.tRunner.func1.2({0x55b880, 0x6ccc60})",
		"\t/usr/lib/go-1.26/src/testing/testing.go:1974 +0x232",
		"toy.WriteNil(...)",
		"\t/work/toy/toy.go:11",
		"toy.TestPanic(0x5c41a56c248?)",
		"\t/work/toy/toy_test.go:16 +0x28",
	} {
		c.add(l)
	}
	info, ok := c.scan()
	if !ok || info.class != domain.ClassPanic {
		t.Fatalf("scan = %+v ok=%v", info, ok)
	}
	if info.headline != "panic: assignment to entry in nil map" {
		t.Errorf("headline = %q", info.headline)
	}
	if got := strings.Join(info.frames, ","); got != "toy.WriteNil,toy.TestPanic" {
		t.Errorf("frames = %q", got)
	}
}

func TestSeededFailureOneFingerprintAcrossSeeds(t *testing.T) {
	a := parseGo(t, "seeded-10.json", 1)
	b := parseGo(t, "seeded-17.json", 1)
	multi := parseGo(t, "seeded-8-20.json", 1)
	if a.FailureFingerprint != b.FailureFingerprint {
		t.Errorf("seed 10 (%s) and seed 17 (%s) differ", a.FailureFingerprint, b.FailureFingerprint)
	}
	if multi.FailureFingerprint != a.FailureFingerprint {
		t.Errorf("chunk 8..20 (%s) differs from single seed (%s)", multi.FailureFingerprint, a.FailureFingerprint)
	}
}

func TestFailedSeedsListsEveryFailingSeed(t *testing.T) {
	res := parseGo(t, "seeded-8-20.json", 1)
	if len(res.FailedSeeds) != 2 {
		t.Fatalf("failed seeds = %+v, want seeds 10 and 17", res.FailedSeeds)
	}
	for i, want := range []int64{10, 17} {
		fs := res.FailedSeeds[i]
		if fs.Seed != want {
			t.Errorf("failed seed %d = %d, want %d", i, fs.Seed, want)
		}
		wantReplay := fmt.Sprintf("go test . -run '^TestSeeded$/^seed=%d$' -seed=%d -count=1", want, want)
		if fs.ReplayCmd != wantReplay {
			t.Errorf("seed %d replay = %q, want %q", want, fs.ReplayCmd, wantReplay)
		}
		if wantPin := fmt.Sprintf("echo '%d TestSeeded' >> testdata/seeds.txt", want); fs.Pin != wantPin {
			t.Errorf("seed %d pin = %q, want %q", want, fs.Pin, wantPin)
		}
		if !strings.Contains(fs.Test, fmt.Sprintf("seed=%d", want)) {
			t.Errorf("seed %d test = %q", want, fs.Test)
		}
	}
	if !strings.Contains(res.ReplayCmd, "seed=10") {
		t.Errorf("run replay_cmd should keep the first failing seed, got %q", res.ReplayCmd)
	}
}

func TestFailedSeedsFromSubtestNameOnly(t *testing.T) {
	var c seedCollector
	c.addTest("TestX/seed=5", nil, nil)
	c.addTest("TestX", []string{"go test -run X -rapid.seed=9"}, []string{"echo '9 TestX' >> testdata/seeds.txt"})
	got := c.result()
	if len(got) != 2 || got[0].Seed != 5 || got[1].Seed != 9 || got[1].Pin == "" || got[1].ReplayCmd == "" {
		t.Fatalf("got %+v", got)
	}
}

func TestSeedFromReplayForms(t *testing.T) {
	for cmd, want := range map[string]int64{
		"go test ./x -run 'A/^seed=12$' -seed=12 -count=1": 12,
		"go test ./x -rapid.seed=4000000000001":            4000000000001,
		"DST_SEED_BASE=77 DST_SEEDS=1 go test ./test/e2e":  77,
		"SWEEP_SEED=3 ./sweep.sh":                          0, // not recognised
		"go test -run 'TestA/seed=5$'":                     5,
	} {
		got, ok := seedFromReplay(cmd)
		if want == 0 && ok {
			t.Errorf("%q: unexpectedly recognised %d", cmd, got)
		} else if want != 0 && (!ok || got != want) {
			t.Errorf("%q: got %d ok=%v, want %d", cmd, got, ok, want)
		}
	}
}

func TestNormalizeSeedForms(t *testing.T) {
	for _, in := range []string{
		"seed=10", "seed 10", "seed: 10", "Seed: 10", "TestSeeded/seed=10 (0.00s)", "-seed=10", "-rapid.seed=10",
		"DST_SEED_BASE=10", "DST_SEEDS=10", "DST_SEED=10",
	} {
		out := NormalizeFailureLine(in)
		if strings.Contains(out, "10") {
			t.Errorf("%q normalized to %q still contains the seed", in, out)
		}
	}
}

func TestFingerprintExcludesReplayAndPinLines(t *testing.T) {
	base := Fingerprint(domain.ParserGoTestJSON, "boom")
	with := Fingerprint(domain.ParserGoTestJSON, "boom",
		"    x_test.go:3: REPLAY: go test . -seed=5", "PIN: echo '5 T' >> testdata/seeds.txt")
	if base != with {
		t.Fatalf("REPLAY/PIN lines changed the fingerprint")
	}
}

func TestFingerprintClassSeparatesClasses(t *testing.T) {
	seen := map[string]domain.FailureClass{}
	for _, c := range []domain.FailureClass{domain.ClassTest, domain.ClassPanic, domain.ClassCrash, domain.ClassExit,
		domain.ClassTimeout, domain.ClassTimeoutHard, domain.ClassOOM, domain.InfraClass("build")} {
		fp := FingerprintClass(domain.ParserGoTestJSON, c, "last_test=toy/TestX")
		if prev, dup := seen[fp]; dup {
			t.Errorf("%s and %s collide", prev, c)
		}
		seen[fp] = c
	}
}

// Property: the same failure text at any two seeds has one fingerprint.
func TestPropertySeedNormalizedFingerprint(t *testing.T) {
	templates := []string{
		"--- FAIL: TestSim/seed=%d (0.00s)",
		"sim_test.go:42: seed=%d: invariant violated: balance mismatch",
		"seed %d diverged from replica",
		"seed: %d failed",
		"go test . -seed=%d -count=1",
		"go test . -rapid.seed=%d",
		"DST_SEED_BASE=%d go test ./e2e",
		"REPLAY: go test . -run '^TestSim$/^seed=%d$' -seed=%d",
	}
	prop := func(a, b uint32, ti uint8) bool {
		tmpl := templates[int(ti)%len(templates)]
		render := func(s uint32) string {
			if strings.Count(tmpl, "%d") == 2 {
				return fmt.Sprintf(tmpl, s, s)
			}
			return fmt.Sprintf(tmpl, s)
		}
		return Fingerprint(domain.ParserGoTestJSON, "fixed line", render(a)) ==
			Fingerprint(domain.ParserGoTestJSON, "fixed line", render(b))
	}
	if err := quick.Check(prop, &quick.Config{MaxCount: 500}); err != nil {
		t.Fatal(err)
	}
}

// Property: different assertion messages give different fingerprints.
func TestPropertyDistinctMessagesDistinctFingerprints(t *testing.T) {
	prop := func(a, b uint16, seed uint32) bool {
		if a == b {
			return true
		}
		line := func(msg uint16) string {
			return fmt.Sprintf("sim_test.go:42: seed=%d: invariant %d violated", seed, msg)
		}
		return Fingerprint(domain.ParserGoTestJSON, line(a)) != Fingerprint(domain.ParserGoTestJSON, line(b))
	}
	if err := quick.Check(prop, &quick.Config{MaxCount: 500}); err != nil {
		t.Fatal(err)
	}
}

func TestExitCodeParserClasses(t *testing.T) {
	res, _ := Parse(domain.ParserExitCode, nil, []byte("usage: tool --flag\n"), 2, "")
	if res.FailureClass != domain.InfraClass("setup") {
		t.Errorf("exit 2 class = %q", res.FailureClass)
	}
	res, _ = Parse(domain.ParserExitCode, nil, []byte("assertion failed\n"), 1, "")
	if res.FailureClass != domain.ClassTest {
		t.Errorf("exit 1 class = %q", res.FailureClass)
	}
	res, _ = Parse(domain.ParserExitCode, nil, []byte("fatal error: concurrent map writes\n\ngoroutine 1 [running]:\nmain.work()\n\t/src/x.go:5 +0x1\n"), 2, "")
	if res.FailureClass != domain.InfraClass("setup") {
		t.Errorf("exit 2 wins over output: %q", res.FailureClass)
	}
	res, _ = Parse(domain.ParserExitCode, nil, []byte("fatal error: concurrent map writes\n\ngoroutine 1 [running]:\nmain.work()\n\t/src/x.go:5 +0x1\n"), 1, "")
	if res.FailureClass != domain.ClassCrash {
		t.Errorf("fatal error class = %q", res.FailureClass)
	}
}

func TestFailureExcerptStartsAtFirstFailure(t *testing.T) {
	ex := FailureExcerpt(domain.ParserGoTestJSON, strings.NewReader(string(loadJSON(t, "panic.json"))), nil, MaxExcerptLines)
	if len(ex) == 0 || !strings.HasPrefix(ex[0], "--- FAIL") {
		t.Fatalf("excerpt = %q", ex)
	}
	if len(ex) > MaxExcerptLines {
		t.Fatalf("excerpt has %d lines", len(ex))
	}
	ex = FailureExcerpt(domain.ParserGoTestJSON, strings.NewReader(string(loadJSON(t, "build.json"))), nil, MaxExcerptLines)
	if len(ex) == 0 || !strings.Contains(strings.Join(ex, "\n"), "declared and not used") {
		t.Fatalf("build excerpt = %q", ex)
	}
}

func TestFailureExcerptKeepsFailingTestAssertionLines(t *testing.T) {
	open := func() *strings.Reader { return strings.NewReader(string(loadJSON(t, "seeded-8-20.json"))) }
	ex := FailureExcerpt(domain.ParserGoTestJSON, open(), nil, MaxExcerptLines)
	joined := strings.Join(ex, "\n")
	for _, want := range []string{"seed=10: invariant violated", "seed=17: invariant violated", "REPLAY: go test . -run '^TestSeeded$/^seed=10$'"} {
		if !strings.Contains(joined, want) {
			t.Errorf("excerpt missing %q:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "seed=9") || strings.Contains(joined, "=== RUN") || strings.Contains(joined, "--- PASS") {
		t.Errorf("excerpt must not carry passing seeds:\n%s", joined)
	}
	if got := FailureExcerpt(domain.ParserGoTestJSON, open(), nil, 3); len(got) != 3 {
		t.Errorf("max not honoured: %d lines", len(got))
	}
	if got := FailureExcerpt(domain.ParserExitCode, nil, strings.NewReader("\n  \nfirst\nsecond\n"), 5); len(got) != 2 || got[0] != "first" {
		t.Errorf("stderr excerpt = %q", got)
	}
}
