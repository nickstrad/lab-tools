package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nickstrad/lab-tools/sstate/internal/cli"
	"github.com/nickstrad/lab-tools/sstate/internal/coordtest"
	"github.com/nickstrad/lab-tools/sstate/internal/sqlite"
)

type env struct {
	t     *testing.T
	dir   string
	clock *coordtest.Clock
	vars  map[string]string
}

func newEnv(t *testing.T) *env {
	return &env{t: t, dir: filepath.Join(t.TempDir(), "coord"), clock: coordtest.NewClock(time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)),
		vars: map[string]string{}}
}

func sqliteOpen(ctx context.Context, dir string, create bool) (cli.Backend, error) {
	if create {
		return sqlite.Init(ctx, dir)
	}
	return sqlite.Open(ctx, dir)
}

func (e *env) deps(stdin io.Reader, out, errOut io.Writer) cli.Deps {
	return cli.Deps{Open: sqliteOpen, Query: sqlite.Query, Clock: e.clock,
		Getenv: func(k string) string {
			if k == "SSTATE_DIR" {
				if v, ok := e.vars[k]; ok {
					return v
				}
				return e.dir
			}
			return e.vars[k]
		},
		Stdin: stdin, Stdout: out, Stderr: errOut, DirFS: os.DirFS, ReadFile: os.ReadFile, WriteFile: cli.AtomicWriteFile,
		PollInterval: 10 * time.Millisecond}
}

func (e *env) runIn(stdin string, args ...string) (int, string, string) {
	e.t.Helper()
	var out, errOut bytes.Buffer
	var in io.Reader
	if stdin != "" {
		in = strings.NewReader(stdin)
	}
	code := cli.Run(context.Background(), args, e.deps(in, &out, &errOut))
	return code, out.String(), errOut.String()
}

func (e *env) run(args ...string) (int, string, string) { e.t.Helper(); return e.runIn("", args...) }

func (e *env) ok(args ...string) string {
	e.t.Helper()
	code, out, errOut := e.run(args...)
	if code != 0 {
		e.t.Fatalf("%v: exit %d\nstdout: %s\nstderr: %s", args, code, out, errOut)
	}
	return out
}

func (e *env) jsonOK(v any, args ...string) {
	e.t.Helper()
	n := 1
	if args[0] == "plan" || args[0] == "chunk" {
		n = 2
	}
	withJSON := append(append(append([]string{}, args[:n]...), "--json"), args[n:]...)
	out := e.ok(withJSON...)
	if err := json.Unmarshal([]byte(out), v); err != nil {
		e.t.Fatalf("%v: %v in %q", args, err, out)
	}
}

func (e *env) setup() {
	e.t.Helper()
	e.vars["SSTATE_PLAN"] = "demo"
	e.ok("init")
	e.ok("plan", "create", "--actor", "opus", "--title", "Demo", "demo")
	e.ok("chunk", "add", "--actor", "opus", "--owner-side", "opus", "--title", "First", "c1")
	e.ok("chunk", "add", "--actor", "opus", "--dep", "c1", "c2")
}

func TestUsageAndExitCodes(t *testing.T) {
	e := newEnv(t)
	for _, tc := range []struct {
		args []string
		code int
		want string
	}{
		{nil, 2, "a command is required"},
		{[]string{"--help"}, 0, "Usage: sstate"},
		{[]string{"bogus"}, 2, "unknown command"},
		{[]string{"plan"}, 2, "needs a subcommand"},
		{[]string{"plan", "nope"}, 2, "unknown command"},
		{[]string{"claim", "--help"}, 0, "--ttl"},
		{[]string{"claim", "--bogus", "c1"}, 2, "flag provided but not defined"},
		{[]string{"claim"}, 2, "missing argument"},
		{[]string{"claim", "c1", "--actor", "opus"}, 2, "put flags before positional arguments"},
		{[]string{"claim", "--ttl", "0s", "c1"}, 2, "ttl"},
		{[]string{"status"}, 1, "plan is required"},
		{[]string{"claim", "--plan", "p", "c1"}, 1, "actor is required"},
		{[]string{"claim", "--plan", "p", "--actor", "Opus", "c1"}, 1, "lowercase"},
		{[]string{"status", "--plan", "p"}, 1, "sstate init"},
		{[]string{"query", "--sql", "select 1", "--file", "x"}, 2, "exactly one"},
		{[]string{"export", "--plan", "p", "--json"}, 1, "sstate init"},
		{[]string{"events", "--limit", "-1"}, 2, "negative"},
	} {
		code, out, errOut := e.run(tc.args...)
		if code != tc.code || !strings.Contains(out+errOut, tc.want) {
			t.Errorf("%v: exit %d (want %d)\nstdout: %s\nstderr: %s", tc.args, code, tc.code, out, errOut)
		}
		if code != 0 && !strings.Contains(errOut, "sstate") {
			t.Errorf("%v: stderr lacks prefix: %q", tc.args, errOut)
		}
	}
	e.vars["SSTATE_DIR"] = ""
	if code, _, errOut := e.run("init"); code != 1 || !strings.Contains(errOut, "--dir or SSTATE_DIR") {
		t.Fatal(code, errOut)
	}
}

func TestWorkflowJSONShapes(t *testing.T) {
	e := newEnv(t)
	var initRes map[string]any
	e.jsonOK(&initRes, "init")
	if initRes["schema_version"] != float64(1) || !strings.HasSuffix(initRes["db"].(string), "state.db") {
		t.Fatal(initRes)
	}
	e.vars["SSTATE_PLAN"] = "demo"
	var plans []map[string]any
	e.jsonOK(&plans, "plan", "list")
	if plans == nil || len(plans) != 0 {
		t.Fatal("empty plan list must be []")
	}
	e.ok("plan", "create", "--actor", "opus", "--title", "Demo", "demo")
	if code, out, _ := e.run("plan", "create", "--json", "--actor", "opus", "demo"); code != 1 || !strings.Contains(out, `"code":"exists"`) {
		t.Fatal(code, out)
	}
	var chunks []map[string]any
	e.jsonOK(&chunks, "chunk", "list")
	if chunks == nil || len(chunks) != 0 {
		t.Fatal("empty chunk list must be []")
	}
	var chunk map[string]any
	e.jsonOK(&chunk, "chunk", "add", "--actor", "opus", "--owner-side", "opus", "--detail", "line1\nline2", "c1")
	for _, k := range []string{"id", "plan", "slug", "title", "detail", "owner_side", "status", "blocked_on", "depends_on", "created_at", "updated_at", "lease"} {
		if _, ok := chunk[k]; !ok {
			t.Errorf("chunk JSON lacks %q: %v", k, chunk)
		}
	}
	if chunk["lease"] != nil || chunk["owner_side"] != "opus" || chunk["status"] != "todo" {
		t.Fatal(chunk)
	}
	e.ok("chunk", "add", "--actor", "opus", "--dep", "c1", "c2")
	var claim map[string]any
	e.jsonOK(&claim, "claim", "--actor", "opus", "--ttl", "10m", "--scope", "/work/c1", "c1")
	lease := claim["lease"].(map[string]any)
	if claim["outcome"] != "acquired" || claim["previous"] != nil || lease["holder"] != "opus" || lease["live"] != true || lease["scope"] != "/work/c1" ||
		lease["expires_at"] != "2026-12-01T12:10:00Z" || lease["released_at"] != nil {
		t.Fatal(claim)
	}
	// Contention: exit 3, stderr message, JSON error object on stdout.
	code, out, errOut := e.run("claim", "--json", "--actor", "astra", "c1")
	var ej struct {
		Error map[string]any `json:"error"`
	}
	if code != 3 || json.Unmarshal([]byte(out), &ej) != nil || ej.Error["code"] != "lease_held" || ej.Error["holder"] != "opus" ||
		ej.Error["exit"] != float64(3) || !strings.HasPrefix(errOut, "sstate: chunk c1 is leased by opus") {
		t.Fatal(code, out, errOut)
	}
	if code, _, _ := e.run("start", "--actor", "astra", "c1"); code != 3 {
		t.Fatal("not-holder must exit 3")
	}
	e.ok("start", "--actor", "opus", "c1")
	if code, _, errOut := e.run("block", "--actor", "opus", "c1"); code != 1 || !strings.Contains(errOut, "requires --reason") {
		t.Fatal(code, errOut)
	}
	e.ok("block", "--actor", "opus", "--reason", "sudo: Nick", "c1")
	if code, out, _ := e.run("complete", "--json", "--actor", "opus", "c1"); code != 1 || !strings.Contains(out, "invalid_transition") {
		t.Fatal(code, out)
	}
	var board map[string]any
	e.jsonOK(&board, "status")
	cs := board["chunks"].([]any)
	if len(cs) != 2 || cs[0].(map[string]any)["blocked_on"] != "sudo: Nick" || board["plan"].(map[string]any)["slug"] != "demo" {
		t.Fatal(board)
	}
	human := e.ok("status")
	for _, want := range []string{"CHUNK", "blocked: sudo: Nick", "opus", "c1"} {
		if !strings.Contains(human, want) {
			t.Errorf("status lacks %q:\n%s", want, human)
		}
	}
	e.ok("unblock", "--actor", "opus", "c1")
	e.jsonOK(&chunk, "complete", "--actor", "opus", "--message", "landed abc123", "c1")
	if chunk["status"] != "done" || chunk["lease"] != nil {
		t.Fatal(chunk)
	}
	// Expiry with the injected clock: own lease expired -> exit 3 lease_expired; takeover recorded.
	e.ok("claim", "--actor", "astra", "--ttl", "1m", "c2")
	e.clock.Advance(2 * time.Minute)
	if code, out, _ := e.run("heartbeat", "--json", "--actor", "astra", "c2"); code != 3 || !strings.Contains(out, "lease_expired") {
		t.Fatal(code, out)
	}
	e.jsonOK(&claim, "claim", "--actor", "sonnet-3", "c2")
	if claim["outcome"] != "taken-over" || claim["previous"].(map[string]any)["release_reason"] != "expired" {
		t.Fatal(claim)
	}
	var lj map[string]any
	e.jsonOK(&lj, "heartbeat", "--actor", "sonnet-3", "--ttl", "1h", "c2")
	if lj["expires_at"] != "2026-12-01T13:02:00Z" {
		t.Fatal(lj)
	}
	e.jsonOK(&chunk, "release", "--actor", "sonnet-3", "c2")
	if chunk["status"] != "todo" {
		t.Fatal(chunk)
	}
	// Notes from args and stdin.
	var ev map[string]any
	e.jsonOK(&ev, "note", "--actor", "astra", "--chunk", "c2", "hello", "world")
	if ev["type"] != "note" || ev["chunk"] != "c2" || ev["payload"].(map[string]any)["text"] != "hello world" {
		t.Fatal(ev)
	}
	if code, out, _ := e.runIn("from stdin\n", "note", "--actor", "astra"); code != 0 || !strings.Contains(out, "noted") {
		t.Fatal(code, out)
	}
	if code, _, _ := e.run("note", "--actor", "astra"); code != 2 {
		t.Fatal("empty note must be a usage error")
	}
	// Events filters.
	var evs []map[string]any
	e.jsonOK(&evs, "events", "--type", "lease-taken-over")
	if len(evs) != 1 || evs[0]["actor"] != "sonnet-3" {
		t.Fatal(evs)
	}
	e.jsonOK(&evs, "events", "--actor", "nobody")
	if evs == nil || len(evs) != 0 {
		t.Fatal("empty events must be []")
	}
	e.jsonOK(&evs, "events", "--chunk", "c1", "--limit", "2")
	if len(evs) != 2 || evs[1]["type"] != "lease-released" {
		t.Fatal(evs)
	}
	e.jsonOK(&evs, "events", "--since", "1m")
	if len(evs) == 0 {
		t.Fatal("since")
	}
	if code, _, _ := e.run("events", "--type", "bogus"); code != 1 {
		t.Fatal("bad type")
	}
	// chunk show
	var show map[string]any
	e.jsonOK(&show, "chunk", "show", "c2")
	if len(show["leases"].([]any)) != 2 || len(show["events"].([]any)) == 0 || show["slug"] != "c2" {
		t.Fatal(show)
	}
	if !strings.Contains(e.ok("chunk", "show", "c1"), "status: done") {
		t.Fatal("human show")
	}
	if !strings.Contains(e.ok("events"), "lease-taken-over") {
		t.Fatal("human events")
	}
}

func TestExportAtomic(t *testing.T) {
	e := newEnv(t)
	e.setup()
	e.ok("claim", "--actor", "opus", "c1")
	md := e.ok("export")
	for _, want := range []string{"# demo — chunk board", "| c1 | First | opus | claimed | opus |", "## Recent events", "| c2 | c2 | - | todo | - | - | c1 | - |"} {
		if !strings.Contains(md, want) {
			t.Errorf("export lacks %q:\n%s", want, md)
		}
	}
	out := filepath.Join(t.TempDir(), "BOARD.md")
	os.WriteFile(out, []byte("old"), 0o644)
	var res map[string]any
	e.jsonOK(&res, "export", "--out", out)
	b, _ := os.ReadFile(out)
	if !strings.HasPrefix(string(b), "# demo") || res["bytes"] != float64(len(b)) {
		t.Fatal(string(b), res)
	}
	entries, _ := os.ReadDir(filepath.Dir(out))
	if len(entries) != 1 {
		t.Fatal("temp file left behind", entries)
	}
	if code, _, _ := e.run("export", "--out", filepath.Join(t.TempDir(), "missing", "x.md")); code != 1 {
		t.Fatal("export to missing dir")
	}
}

func TestImportLegacyCommand(t *testing.T) {
	e := newEnv(t)
	e.ok("init")
	legacyDir := filepath.Join(t.TempDir(), "home-lab-platform")
	os.MkdirAll(filepath.Join(legacyDir, "chunks"), 0o755)
	os.MkdirAll(filepath.Join(legacyDir, "claims"), 0o755)
	os.WriteFile(filepath.Join(legacyDir, "chunks", "c00-x.md"), []byte("---\r\nid: c00-x\r\ntitle: \"X\"\r\nside: astra\r\nowner: astra\r\nstate: in-progress\r\ndepends_on: []\r\nworktree: /w\r\n---\r\nnotes\r\n"), 0o644)
	os.WriteFile(filepath.Join(legacyDir, "chunks", "c01-y.md"), []byte("no front matter"), 0o644)
	os.WriteFile(filepath.Join(legacyDir, "claims", "c00-x"), []byte("astra 2026-12-02T02:21:09Z\n"), 0o644)
	os.WriteFile(filepath.Join(legacyDir, "log.md"), []byte("# log\n\n### 2026-12-02T02:13:58Z opus — init x\nbody\n"), 0o644)
	var res map[string]any
	e.jsonOK(&res, "import-legacy", "--actor", "opus", legacyDir)
	if res["chunks"] != float64(2) || res["leases"] != float64(1) || res["notes"] != float64(1) || res["warnings"] == nil {
		t.Fatal(res)
	}
	if code, _, errOut := e.run("import-legacy", "--actor", "opus", legacyDir); code != 1 || !strings.Contains(errOut, "refusing to import") {
		t.Fatal("second import", code, errOut)
	}
	var board map[string]any
	e.jsonOK(&board, "status", "--plan", "home-lab-platform")
	c0 := board["chunks"].([]any)[0].(map[string]any)
	if c0["status"] != "in-progress" || c0["lease"].(map[string]any)["holder"] != "astra" || c0["lease"].(map[string]any)["expires_at"] != "2026-12-02T12:00:00Z" {
		t.Fatal(c0)
	}
	if code, _, _ := e.run("import-legacy", "--actor", "opus", filepath.Join(t.TempDir(), "nope")); code != 1 {
		t.Fatal("missing folder")
	}
	if code, _, errOut := e.run("import-legacy", "--actor", "opus", filepath.Join(t.TempDir(), "Bad Name")); code != 1 || !strings.Contains(errOut, "--plan") {
		t.Fatal(code, errOut)
	}
}

func TestQueryCommand(t *testing.T) {
	e := newEnv(t)
	e.setup()
	var rows []map[string]any
	e.jsonOK(&rows, "query", "--sql", "SELECT slug, owner_side FROM chunks ORDER BY id")
	if len(rows) != 2 || rows[0]["slug"] != "c1" || rows[1]["owner_side"] != nil {
		t.Fatal(rows)
	}
	e.jsonOK(&rows, "query", "--sql", "SELECT 1 WHERE 0")
	if rows == nil || len(rows) != 0 {
		t.Fatal("empty query must be []")
	}
	// Column order is preserved in JSON objects.
	if out := e.ok("query", "--json", "--sql", "SELECT 2 AS b, 1 AS a"); strings.TrimSpace(out) != `[{"b":2,"a":1}]` {
		t.Fatal(out)
	}
	f := filepath.Join(t.TempDir(), "q.sql")
	os.WriteFile(f, []byte("-- answers: how many events\n-- db: test\n-- date: 2026-12-01\n-- author: test\nSELECT count(*) AS n FROM events;\n"), 0o644)
	if out := e.ok("query", "--file", f); !strings.Contains(out, "n") || !strings.Contains(out, "(1 rows)") {
		t.Fatal(out)
	}
	if code, out, _ := e.runIn("SELECT 42 AS answer", "query", "--json", "-"); code != 0 || strings.TrimSpace(out) != `[{"answer":42}]` {
		t.Fatal(code, out)
	}
	code, out, errOut := e.run("query", "--json", "--sql", "DELETE FROM events")
	if code != 1 || !strings.Contains(out, `"code":"write_refused"`) || !strings.Contains(errOut, "query refused") {
		t.Fatal(code, out, errOut)
	}
	if code, _, errOut := e.run("query", "--limit", "1", "--sql", "SELECT id FROM events"); code != 0 || !strings.Contains(errOut, "truncated") {
		t.Fatal(code, errOut)
	}
}

func TestEventsFollow(t *testing.T) {
	e := newEnv(t)
	e.setup()
	ctx, cancel := context.WithCancel(context.Background())
	pr, pw := io.Pipe()
	done := make(chan int)
	go func() {
		done <- cli.Run(ctx, []string{"events", "--follow", "--json", "--interval", "10ms"}, e.deps(nil, pw, io.Discard))
		pw.Close()
	}()
	dec := json.NewDecoder(pr)
	var seen []string
	for len(seen) < 3 {
		var ev map[string]any
		if err := dec.Decode(&ev); err != nil {
			t.Fatal(err)
		}
		seen = append(seen, ev["type"].(string))
	}
	e.ok("note", "--actor", "astra", "live")
	var ev map[string]any
	if err := dec.Decode(&ev); err != nil || ev["type"] != "note" {
		t.Fatal(ev, err)
	}
	cancel()
	go io.Copy(io.Discard, pr)
	if code := <-done; code != 0 {
		t.Fatal("follow exit", code)
	}
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, errors.New("broken") }

func TestOutputFailure(t *testing.T) {
	e := newEnv(t)
	e.setup()
	for _, args := range [][]string{{"status"}, {"status", "--json"}, {"events"}, {"plan", "list"}} {
		var errOut bytes.Buffer
		if code := cli.Run(context.Background(), args, e.deps(nil, brokenWriter{}, &errOut)); code != 1 {
			t.Errorf("%v: exit %d", args, code)
		}
	}
}

// memBackend adapts the in-memory store for fast CLI fuzzing.
type memBackend struct{ *coordtest.MemStore }

func (memBackend) Close() error                               { return nil }
func (memBackend) Path() string                               { return "mem" }
func (memBackend) SchemaVersion(context.Context) (int, error) { return 1, nil }

// FuzzCLIArgs: arbitrary argument vectors never panic, exit with a
// documented code, and leave lease invariants intact.
func FuzzCLIArgs(f *testing.F) {
	for _, s := range []string{
		"claim\x00--actor\x00opus\x00c1", "claim\x00c1\x00--actor\x00x", "status\x00--json", "plan\x00create\x00--actor\x00a\x00p2",
		"chunk\x00add\x00--actor\x00a\x00--dep\x00c1\x00--dep\x00c1\x00c9", "events\x00--since\x00-5h", "query\x00--sql\x00select 1",
		"import-legacy\x00--actor\x00a\x00legacy", "export\x00--out\x00/x/y", "block\x00--actor\x00opus\x00--reason\x00\xff\x00c1",
		"heartbeat\x00--ttl\x00999999h\x00--actor\x00opus\x00c1", "note\x00--actor\x00z\x00--chunk\x00NOPE\x00x", "--json", "chunk\x00show\x00--events\x00-3\x00c1",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if len(s) > 2048 {
			return
		}
		store := coordtest.NewMemStore()
		clock := coordtest.NewClock(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
		written := map[string][]byte{}
		d := cli.Deps{
			Open: func(context.Context, string, bool) (cli.Backend, error) { return memBackend{store}, nil },
			Query: func(context.Context, string, string, int, time.Duration) (sqlite.QueryResult, error) {
				return sqlite.QueryResult{Columns: []string{"a"}, Rows: [][]any{{int64(1)}}}, nil
			},
			Clock:  clock,
			Getenv: func(k string) string { return map[string]string{"SSTATE_DIR": "mem", "SSTATE_PLAN": "p"}[k] },
			Stdout: io.Discard, Stderr: io.Discard,
			DirFS: func(string) fs.FS {
				return fstest.MapFS{"chunks/c1.md": {Data: []byte("---\nid: c1\nowner: opus\nstate: claimed\n---\n")}, "log.md": {Data: []byte("### 2026-12-01T00:00:00Z opus — x\nhi")}}
			},
			ReadFile:     func(string) ([]byte, error) { return []byte("select 1"), nil },
			WriteFile:    func(p string, b []byte) error { written[p] = b; return nil },
			PollInterval: time.Millisecond,
		}
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		pre := []string{"init", "plan\x00create\x00--actor\x00opus\x00p", "chunk\x00add\x00--actor\x00opus\x00c1", "claim\x00--actor\x00opus\x00c1"}
		for _, p := range pre {
			if code := cli.Run(ctx, strings.Split(p, "\x00"), d); code != 0 {
				t.Fatalf("setup %q: %d", p, code)
			}
		}
		code := cli.Run(ctx, strings.Split(s, "\x00"), d)
		if code < 0 || code > 3 {
			t.Fatalf("undocumented exit code %d", code)
		}
		if err := coordtest.CheckLeaseInvariants(ctx, store); err != nil {
			t.Fatal(err)
		}
	})
}
