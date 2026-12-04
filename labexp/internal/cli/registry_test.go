package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func manifestFor(repo string, items ...string) string {
	var b strings.Builder
	b.WriteString("apiVersion: labexp/v1\nrepo:\n  slug: " + repo + "\n  localPath: /tmp/" + repo + "\nexperiments:\n")
	for _, it := range items {
		b.WriteString(`  - slug: ` + it + `
    kind: script
    backend: local
    seedMode: loop
    command:
      argv: ["/usr/bin/true"]
      parser: exit-code
    resources: {estCpuMillis: 100, estMemoryMb: 64, maxMemoryMb: 128, timeoutSec: 15}
`)
	}
	return b.String()
}

func queueFor(listed map[string][]string, order ...string) string {
	var b strings.Builder
	b.WriteString("apiVersion: labext/v1\nkind: Queue\nqueue:\n")
	for _, w := range order {
		if len(listed[w]) == 0 {
			continue
		}
		b.WriteString("  - wrapper: " + w + "\n    artifact: " + w + "/artifact.yaml\n    manifest: " + w + "/labexp.yaml\n    items:\n")
		for _, it := range listed[w] {
			b.WriteString("      - {name: " + it + "}\n")
		}
	}
	return b.String()
}

func TestRegistrySyncCommand(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LABEXP_DB", filepath.Join(dir, "state.db"))
	t.Setenv("LABEXP_ARTIFACTS", filepath.Join(dir, "artifacts"))
	lx := filepath.Join(dir, "labext")
	write := func(rel, body string) {
		t.Helper()
		p := filepath.Join(lx, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("w1/labexp.yaml", manifestFor("w1", "a", "b", "unlisted"))
	write("w2/labexp.yaml", manifestFor("w2", "c"))
	write("queue.yaml", queueFor(map[string][]string{"w1": {"a", "b"}, "w2": {"c"}}, "w1", "w2"))

	run := func(args ...string) (int, string) {
		t.Helper()
		var out, diag bytes.Buffer
		code := Run(t.Context(), args, &out, &diag)
		return code, out.String()
	}
	query := func() map[string]string {
		t.Helper()
		code, out := run("query", "--json", `SELECT r.slug || '/' || e.slug AS item, e.enabled || ':' || e.disabled_by || ':' || COALESCE(e.queue_position, 'NULL') AS st
			FROM experiments e JOIN repos r ON r.id = e.repo_id`)
		var res struct{ Rows [][]any }
		if code != 0 || json.Unmarshal([]byte(out), &res) != nil {
			t.Fatalf("query: %d %q", code, out)
		}
		m := map[string]string{}
		for _, r := range res.Rows {
			m[r[0].(string)] = r[1].(string)
		}
		return m
	}
	if code, _ := run("init"); code != 0 {
		t.Fatal(code)
	}
	// Pre-existing item outside the queue is disabled, not deleted.
	if code, _ := run("exp", "apply", filepath.Join(lx, "w1", "labexp.yaml")); code != 0 {
		t.Fatal("apply")
	}

	if code, out := run("registry", "sync", "--labext-dir", lx, "--dry-run", "--json"); code != 0 || !strings.Contains(out, `"dry_run":true`) {
		t.Fatalf("dry run: %d %s", code, out)
	}
	if got := query(); got["w1/unlisted"] != "1::NULL" {
		t.Fatalf("dry run wrote: %v", got)
	}
	code, out := run("registry", "sync", "--labext-dir", lx, "--json")
	var rep struct {
		Added, Updated, Disabled, Unchanged int
		Actions                             []map[string]any
	}
	if code != 0 || json.Unmarshal([]byte(strings.ToLower(out)), &rep) != nil || rep.Disabled != 1 {
		t.Fatalf("sync: %d %s", code, out)
	}
	got := query()
	if got["w1/a"] != "1::1" || got["w1/b"] != "1::2" || got["w2/c"] != "1::3" || got["w1/unlisted"] != "0:registry-sync:NULL" {
		t.Fatalf("state: %v", got)
	}
	if code, out := run("registry", "sync", "--labext-dir", lx, "--json"); code != 0 || !strings.Contains(out, `"unchanged":4`) || !strings.Contains(out, `"disabled":0`) {
		t.Fatalf("second sync not a no-op: %d %s", code, out)
	}

	// Operator disable survives a sync; quarantine is untouched; unlisting disables.
	if code, _ := run("exp", "disable", "w1/a"); code != 0 {
		t.Fatal("disable")
	}
	if code, _ := run("exp", "quarantine", "w2/c", "--reason", "x"); code != 0 {
		t.Fatal("quarantine")
	}
	write("queue.yaml", queueFor(map[string][]string{"w1": {"a", "b"}}, "w1", "w2"))
	if code, out := run("registry", "sync", "--labext-dir", lx); code != 0 || !strings.Contains(out, "disable") {
		t.Fatalf("sync 3: %d %s", code, out)
	}
	got = query()
	if got["w1/a"] != "0:operator:1" || got["w2/c"] != "0:registry-sync:NULL" {
		t.Fatalf("state after unlisting: %v", got)
	}
	if _, out := run("exp", "quarantine", "list", "--json"); !strings.Contains(out, "w2/c") {
		t.Fatalf("quarantine lost: %s", out)
	}

	// Invalid inputs abort the whole sync (exit 1), writing nothing.
	write("w2/labexp.yaml", manifestFor("w2", "c")+"# aliased below\n")
	bad := strings.Replace(manifestFor("w1", "a", "b", "unlisted"), "slug: w1", "slug: &s w1", 1)
	write("w1/labexp.yaml", bad)
	if code, _ := run("registry", "sync", "--labext-dir", lx); code != 1 {
		t.Fatalf("aliased manifest must fail the sync, got %d", code)
	}
	write("w1/labexp.yaml", strings.Replace(manifestFor("w1", "a", "b", "unlisted"), "parser: exit-code", "parser: exit-code\n      env: {LABEXP_X: \"1\"}", 1))
	if code, _ := run("registry", "sync", "--labext-dir", lx); code != 1 {
		t.Fatalf("LABEXP_ env must fail the sync, got %d", code)
	}
	write("w1/labexp.yaml", manifestFor("w1", "a"))
	if code, _ := run("registry", "sync", "--labext-dir", lx); code != 1 {
		t.Fatalf("queue item missing from manifest must fail, got %d", code)
	}
	if got := query(); len(got) != 4 {
		t.Fatalf("a failed sync changed the registry: %v", got)
	}
	if code, _ := run("registry", "sync", "--labext-dir", filepath.Join(dir, "nope")); code != 1 {
		t.Fatal("missing dir must fail")
	}
}

func TestLintCommandWritesNoStore(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "state.db")
	t.Setenv("LABEXP_DB", db)
	t.Setenv("LABEXP_ARTIFACTS", filepath.Join(dir, "artifacts"))
	m := filepath.Join(dir, "m.yaml")
	if err := os.WriteFile(m, []byte(manifestFor("toy", "a")), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, diag bytes.Buffer
	if code := Run(t.Context(), []string{"lint", "--json", m}, &out, &diag); code != 0 {
		t.Fatalf("lint: %d %s %s", code, out.String(), diag.String())
	}
	var rep struct {
		Errors   int
		Findings []any
		Items    []map[string]any
	}
	if err := json.Unmarshal(bytes.ToLower(out.Bytes()), &rep); err != nil || len(rep.Items) != 1 || rep.Findings == nil {
		t.Fatalf("json: %v %s", err, out.String())
	}
	if _, err := os.Stat(db); err == nil {
		t.Fatal("lint created the database")
	}
	bad := filepath.Join(dir, "bad.yaml")
	if err := os.WriteFile(bad, []byte("apiVersion: labexp/v1\nrepo: &r {slug: x}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if code := Run(t.Context(), []string{"lint", bad}, &out, &diag); code != 1 || !strings.Contains(out.String(), "V8") {
		t.Fatalf("anchor lint: %d %s", code, out.String())
	}
}
