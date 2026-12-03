package parser_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/parser"
)

type synthEvent struct {
	Action  string  `json:"Action"`
	Package string  `json:"Package"`
	Test    string  `json:"Test,omitempty"`
	Elapsed float64 `json:"Elapsed,omitempty"`
	Output  string  `json:"Output,omitempty"`
}

func emitEvent(t *testing.T, buf *bytes.Buffer, ev synthEvent) {
	t.Helper()
	b, err := json.Marshal(ev)
	if err != nil {
		t.Fatalf("marshal event: %v", err)
	}
	buf.Write(b)
	buf.WriteByte('\n')
}

func TestPropertyGoTestJSONAccounting(t *testing.T) {
	rng := rand.New(rand.NewPCG(0x607E5701, 0x00FA1102))

	outcomes := []string{"pass", "fail", "skip"}

	for iter := range 200 {
		var buf bytes.Buffer
		pkg := fmt.Sprintf("github.com/nickstrad/sim/pkg%d", iter%5)
		emitEvent(t, &buf, synthEvent{Action: "start", Package: pkg})

		var (
			totalLeaves     int64
			wantPassed      int64
			wantFailed      int64
			wantSkipped     int64
			wantFirstReplay string
		)

		numGroups := 1 + rng.IntN(6)
		for g := range numGroups {
			shape := rng.IntN(3) // 0=standalone, 1=parent+leaves, 2=parent+sub+leaves
			switch shape {
			case 0:
				name := fmt.Sprintf("TestStandalone_%d", g)
				outcome := outcomes[rng.IntN(len(outcomes))]
				emitEvent(t, &buf, synthEvent{Action: "run", Package: pkg, Test: name})
				if outcome == "fail" {
					replay := fmt.Sprintf("DST_SEED_BASE=%d DST_SEEDS=1 go test %s -run '^%s$' -count=1", iter*100+g+1, pkg, name)
					if wantFirstReplay == "" {
						wantFirstReplay = replay
					}
					emitEvent(t, &buf, synthEvent{
						Action:  "output",
						Package: pkg,
						Test:    name,
						Output:  fmt.Sprintf("    sim_test.go:%d: invariant failed on seed %d\n", 10+g, iter*100+g+1),
					})
					emitEvent(t, &buf, synthEvent{
						Action:  "output",
						Package: pkg,
						Test:    name,
						Output:  "    sim_test.go:99: REPLAY: " + replay + "\n",
					})
				}
				emitEvent(t, &buf, synthEvent{Action: outcome, Package: pkg, Test: name, Elapsed: rng.Float64()})
				totalLeaves++
				countOutcome(outcome, &wantPassed, &wantFailed, &wantSkipped)

			case 1:
				parent := fmt.Sprintf("TestSweep_%d", g)
				emitEvent(t, &buf, synthEvent{Action: "run", Package: pkg, Test: parent})
				nSub := 1 + rng.IntN(10)
				parentFailed := false
				allSkipped := true
				for s := range nSub {
					leaf := fmt.Sprintf("%s/seed=%d", parent, s+1)
					outcome := outcomes[rng.IntN(len(outcomes))]
					emitEvent(t, &buf, synthEvent{Action: "run", Package: pkg, Test: leaf})
					if outcome == "fail" {
						parentFailed = true
						replay := fmt.Sprintf("DST_SEED_BASE=%d DST_SEEDS=1 go test %s -run '^%s$' -v", s+1, pkg, leaf)
						if wantFirstReplay == "" {
							wantFirstReplay = replay
						}
						emitEvent(t, &buf, synthEvent{
							Action:  "output",
							Package: pkg,
							Test:    leaf,
							Output:  fmt.Sprintf("    dst_test.go:42: REPLAY: %s\n", replay),
						})
					}
					if outcome != "skip" {
						allSkipped = false
					}
					emitEvent(t, &buf, synthEvent{Action: outcome, Package: pkg, Test: leaf, Elapsed: rng.Float64()})
					totalLeaves++
					countOutcome(outcome, &wantPassed, &wantFailed, &wantSkipped)
				}
				parentOutcome := "pass"
				if parentFailed {
					parentOutcome = "fail"
				} else if allSkipped {
					parentOutcome = "skip"
				}
				emitEvent(t, &buf, synthEvent{Action: parentOutcome, Package: pkg, Test: parent, Elapsed: rng.Float64()})

			case 2:
				root := fmt.Sprintf("TestNested_%d", g)
				mid := root + "/phase1"
				emitEvent(t, &buf, synthEvent{Action: "run", Package: pkg, Test: root})
				emitEvent(t, &buf, synthEvent{Action: "run", Package: pkg, Test: mid})
				nSub := 1 + rng.IntN(6)
				midFailed := false
				for s := range nSub {
					leaf := fmt.Sprintf("%s/case_%d", mid, s)
					outcome := outcomes[rng.IntN(len(outcomes))]
					emitEvent(t, &buf, synthEvent{Action: "run", Package: pkg, Test: leaf})
					if outcome == "fail" {
						midFailed = true
						replay := fmt.Sprintf("go test %s -run '^%s$' -count=1", pkg, leaf)
						if wantFirstReplay == "" {
							wantFirstReplay = replay
						}
						emitEvent(t, &buf, synthEvent{
							Action:  "output",
							Package: pkg,
							Test:    leaf,
							Output:  "REPLAY: " + replay + "\n",
						})
					}
					emitEvent(t, &buf, synthEvent{Action: outcome, Package: pkg, Test: leaf, Elapsed: rng.Float64()})
					totalLeaves++
					countOutcome(outcome, &wantPassed, &wantFailed, &wantSkipped)
				}
				midOut := "pass"
				if midFailed {
					midOut = "fail"
				}
				emitEvent(t, &buf, synthEvent{Action: midOut, Package: pkg, Test: mid, Elapsed: rng.Float64()})
				emitEvent(t, &buf, synthEvent{Action: midOut, Package: pkg, Test: root, Elapsed: rng.Float64()})
			}
		}

		exitCode := 0
		pkgOutcome := "pass"
		if wantFailed > 0 {
			exitCode = 1
			pkgOutcome = "fail"
		}
		emitEvent(t, &buf, synthEvent{Action: pkgOutcome, Package: pkg, Elapsed: 1.25})

		res, err := parser.Parse(domain.ParserGoTestJSON, buf.Bytes(), nil, exitCode, "")
		if err != nil {
			t.Fatalf("iter %d: Parse failed: %v", iter, err)
		}
		if err := res.Validate(); err != nil {
			t.Fatalf("iter %d: res.Validate() failed: %v", iter, err)
		}
		if res.SeedsPassed != wantPassed || res.SeedsFailed != wantFailed || res.SeedsSkipped != wantSkipped {
			t.Fatalf("iter %d: counts=(%d,%d,%d), want (%d,%d,%d)",
				iter, res.SeedsPassed, res.SeedsFailed, res.SeedsSkipped, wantPassed, wantFailed, wantSkipped)
		}
		if res.SeedsPassed+res.SeedsFailed+res.SeedsSkipped != totalLeaves {
			t.Fatalf("iter %d: sum %d != totalLeaves %d", iter, res.SeedsPassed+res.SeedsFailed+res.SeedsSkipped, totalLeaves)
		}
		if res.ReplayCmd != wantFirstReplay {
			t.Fatalf("iter %d: ReplayCmd = %q, want verbatim %q", iter, res.ReplayCmd, wantFirstReplay)
		}
		if (res.FailureFingerprint != "") != (wantFailed > 0) {
			t.Fatalf("iter %d: FailureFingerprint=%q with wantFailed=%d", iter, res.FailureFingerprint, wantFailed)
		}
	}
}

func countOutcome(outcome string, passed, failed, skipped *int64) {
	switch outcome {
	case "pass":
		*passed++
	case "fail":
		*failed++
	case "skip":
		*skipped++
	}
}
