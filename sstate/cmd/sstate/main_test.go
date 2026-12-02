package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

var (
	buildOnce sync.Once
	binPath   string
	buildErr  error
)

// binary builds the real executable once per test run into a temp dir.
func binary(t *testing.T) string {
	t.Helper()
	buildOnce.Do(func() {
		dir, err := os.MkdirTemp("", "sstate-bin")
		if err != nil {
			buildErr = err
			return
		}
		binPath = filepath.Join(dir, "sstate")
		out, err := exec.Command("go", "build", "-o", binPath, ".").CombinedOutput()
		if err != nil {
			buildErr = fmt.Errorf("build: %v\n%s", err, out)
		}
	})
	if buildErr != nil {
		t.Fatal(buildErr)
	}
	return binPath
}

func TestMain(m *testing.M) {
	code := m.Run()
	if binPath != "" {
		os.RemoveAll(filepath.Dir(binPath))
	}
	os.Exit(code)
}

type result struct {
	code        int
	out, errOut string
}

func run(t *testing.T, env []string, stdin string, args ...string) result {
	t.Helper()
	cmd := exec.Command(binary(t), args...)
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "SSTATE_") {
			cmd.Env = append(cmd.Env, e)
		}
	}
	cmd.Env = append(cmd.Env, env...)
	cmd.Stdin = strings.NewReader(stdin)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	code := 0
	if err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatal(err)
		}
		code = ee.ExitCode()
	}
	return result{code, out.String(), errOut.String()}
}

func TestExecutable(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "coord")
	env := []string{"SSTATE_DIR=" + dir, "SSTATE_PLAN=p", "SSTATE_ACTOR=opus"}
	for _, tc := range []struct {
		args  []string
		stdin string
		code  int
		want  string
	}{
		{[]string{"--help"}, "", 0, "Usage: sstate"},
		{nil, "", 2, "a command is required"},
		{[]string{"status"}, "", 1, "sstate init"},
		{[]string{"init"}, "", 0, "initialized"},
		{[]string{"init"}, "", 0, "schema v1"},
		{[]string{"plan", "create", "p"}, "", 0, "created plan p"},
		{[]string{"chunk", "add", "c1"}, "", 0, "added chunk c1"},
		{[]string{"claim", "c1"}, "", 0, "claimed p/c1 as opus"},
		{[]string{"claim", "c1"}, "", 0, "renewed"},
		{[]string{"claim", "--actor", "astra", "c1"}, "", 3, "leased by opus"},
		{[]string{"note"}, "piped note text\n", 0, "noted"},
		{[]string{"status", "--json"}, "", 0, `"holder":"opus"`},
		{[]string{"query", "-"}, "SELECT count(*) AS n FROM events", 0, "(1 rows)"},
		{[]string{"query", "--sql", "DELETE FROM events"}, "", 1, "query refused"},
		{[]string{"bogus"}, "", 2, "unknown command"},
	} {
		r := run(t, env, tc.stdin, tc.args...)
		if r.code != tc.code || !strings.Contains(r.out+r.errOut, tc.want) {
			t.Fatalf("%v: exit %d (want %d)\nstdout: %s\nstderr: %s", tc.args, r.code, tc.code, r.out, r.errOut)
		}
	}
}

// Concurrency (b): N separate OS processes race to claim the same chunk.
func TestProcessesRaceToClaim(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "coord")
	env := []string{"SSTATE_DIR=" + dir, "SSTATE_PLAN=race"}
	for _, args := range [][]string{{"init"}, {"plan", "create", "--actor", "setup", "race"}, {"chunk", "add", "--actor", "setup", "hot"}} {
		if r := run(t, env, "", args...); r.code != 0 {
			t.Fatal(args, r)
		}
	}
	const n = 12
	results := make([]result, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			results[i] = run(t, env, "", "claim", "--json", "--actor", fmt.Sprintf("agent-%d", i), "hot")
		}(i)
	}
	close(start)
	wg.Wait()
	wins := 0
	for i, r := range results {
		switch r.code {
		case 0:
			wins++
		case 3:
			var e struct {
				Error struct{ Code string } `json:"error"`
			}
			if json.Unmarshal([]byte(r.out), &e) != nil || e.Error.Code != "lease_held" {
				t.Fatalf("process %d: %+v", i, r)
			}
		default:
			t.Fatalf("process %d: unexpected exit %d: %s", i, r.code, r.errOut)
		}
	}
	r := run(t, env, "", "events", "--json", "--type", "lease-acquired", "--limit", "0")
	var evs []map[string]any
	if err := json.Unmarshal([]byte(r.out), &evs); err != nil {
		t.Fatal(err, r)
	}
	q := run(t, env, "", "query", "--json", "--sql", "SELECT count(*) AS n FROM leases WHERE released_at IS NULL")
	if wins != 1 || len(evs) != 1 || strings.TrimSpace(q.out) != `[{"n":1}]` {
		t.Fatalf("wins=%d acquired=%d unreleased=%s", wins, len(evs), q.out)
	}
}

// The examples are canonical documentation: run quickstart.sh with the
// built binary and every saved query against its database, so they cannot
// drift from the CLI.
func TestExamples(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		if _, err2 := os.Stat("/bin/sh"); err2 != nil {
			t.Skip("no POSIX sh available; skipping examples/quickstart.sh")
		}
		sh = "/bin/sh"
	}
	dir := filepath.Join(t.TempDir(), "quickstart")
	cmd := exec.Command(sh, filepath.Join("..", "..", "examples", "quickstart.sh"), dir)
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "SSTATE") {
			cmd.Env = append(cmd.Env, e)
		}
	}
	cmd.Env = append(cmd.Env, "SSTATE="+binary(t))
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "quickstart: OK") {
		t.Fatalf("quickstart.sh: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "BOARD.md")); err != nil {
		t.Fatal("export missing:", err)
	}
	queries, err := filepath.Glob(filepath.Join("..", "..", "examples", "queries", "*.sql"))
	if err != nil || len(queries) < 2 {
		t.Fatal("expected saved queries", queries, err)
	}
	env := []string{"SSTATE_DIR=" + dir}
	for _, q := range queries {
		text, _ := os.ReadFile(q)
		for _, h := range []string{"-- answers:", "-- db:", "-- date:", "-- author:"} {
			if !strings.Contains(string(text), h) {
				t.Errorf("%s lacks header %q", q, h)
			}
		}
		for _, mode := range [][]string{{"query", "--file", q}, {"query", "--json", "--file", q}} {
			r := run(t, env, "", mode...)
			if r.code != 0 {
				t.Fatalf("%v: exit %d: %s", mode, r.code, r.errOut)
			}
			if mode[1] == "--json" {
				var rows []map[string]any
				if err := json.Unmarshal([]byte(r.out), &rows); err != nil {
					t.Fatalf("%s: %v", q, err)
				}
				if strings.HasSuffix(q, "blocked-or-waiting.sql") && (len(rows) != 1 || rows[0]["chunk"] != "docs" || rows[0]["waiting_on"] != "api") {
					t.Fatalf("%s: %v", q, rows)
				}
				if strings.HasSuffix(q, "events-per-actor.sql") && len(rows) == 0 {
					t.Fatalf("%s: no rows", q)
				}
			}
		}
	}
	// The walkthrough's expected status shape matches the real output.
	r := run(t, append(env, "SSTATE_PLAN=example-plan"), "", "status")
	md, _ := os.ReadFile(filepath.Join("..", "..", "examples", "example-plan.md"))
	for _, line := range []string{"todo 3, done 1", "CHUNK   STATUS  SIDE    HOLDER  LEASE EXPIRES  OPEN DEPS  TITLE",
		"schema  done    team-a  -       -              -          Write the schema",
		"api     todo    team-b  -       -              done       Build the API",
		"docs    todo    -       -       -              api        Write the docs",
		"ci      todo    -       -       -              -          Set up CI"} {
		if !strings.Contains(r.out, line) || !strings.Contains(string(md), line) {
			t.Errorf("status line %q: in output %v, in example-plan.md %v\n%s", line, strings.Contains(r.out, line), strings.Contains(string(md), line), r.out)
		}
	}
}
