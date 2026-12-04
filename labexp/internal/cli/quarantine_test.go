package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestQuarantineCommands(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LABEXP_DB", filepath.Join(dir, "state.db"))
	t.Setenv("LABEXP_ARTIFACTS", filepath.Join(dir, "artifacts"))
	manifest := filepath.Join(dir, "m.yaml")
	err := os.WriteFile(manifest, []byte(`apiVersion: labexp/v1
repo:
  slug: toy
  localPath: `+dir+`
experiments:
  - slug: item
    kind: script
    backend: local
    seedMode: loop
    command:
      argv: ["/usr/bin/true"]
      parser: exit-code
    resources:
      estCpuMillis: 100
      estMemoryMb: 64
      maxMemoryMb: 128
      timeoutSec: 15
`), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) (int, string) {
		t.Helper()
		var out, diag bytes.Buffer
		code := Run(t.Context(), args, &out, &diag)
		if out.Len() > 0 && !json.Valid(out.Bytes()) && args[len(args)-1] == "--json" {
			t.Fatalf("%v: invalid JSON %q", args, out.String())
		}
		return code, out.String()
	}
	if code, _ := run("init"); code != 0 {
		t.Fatalf("init: %d", code)
	}
	if code, _ := run("exp", "apply", manifest); code != 0 {
		t.Fatalf("apply: %d", code)
	}
	if code, out := run("exp", "quarantine", "list", "--json"); code != 0 || out != "[]\n" {
		t.Fatalf("empty list: code=%d out=%q", code, out)
	}
	if code, _ := run("exp", "release", "toy/item"); code != 3 {
		t.Fatalf("release of a free item must exit 3, got %d", code)
	}
	if code, _ := run("exp", "quarantine", "toy/item"); code != 2 {
		t.Fatalf("quarantine without --reason must be a usage error, got %d", code)
	}
	if code, _ := run("exp", "quarantine", "toy/item", "--reason", "looking at it", "--json"); code != 0 {
		t.Fatalf("manual quarantine: %d", code)
	}
	if code, _ := run("exp", "quarantine", "toy/item", "--reason", "again"); code != 3 {
		t.Fatalf("double quarantine must exit 3, got %d", code)
	}
	code, out := run("exp", "quarantine", "list", "--json")
	var rows []map[string]any
	if code != 0 || json.Unmarshal([]byte(out), &rows) != nil || len(rows) != 1 ||
		rows[0]["item"] != "toy/item" || rows[0]["reason"] != "manual" || rows[0]["state"] != "quarantined" || rows[0]["enabled"] != true {
		t.Fatalf("list: code=%d out=%q", code, out)
	}
	// Re-applying the manifest does not clear it.
	if code, _ := run("exp", "apply", manifest); code != 0 {
		t.Fatal("re-apply failed")
	}
	if _, out := run("exp", "quarantine", "list", "--json"); out == "[]\n" {
		t.Fatal("re-apply cleared the quarantine")
	}
	if code, _ := run("exp", "release", "toy/item", "--actor", "tester"); code != 0 {
		t.Fatalf("release: %d", code)
	}
	if code, out := run("exp", "quarantine", "list", "--json"); code != 0 || out != "[]\n" {
		t.Fatalf("list after release: code=%d out=%q", code, out)
	}
	_, out = run("query", "--json", "SELECT actor, event_type, json_extract(payload_json, '$.actor') FROM events WHERE event_type LIKE 'item.%' ORDER BY id")
	var q struct{ Rows [][]any }
	if err := json.Unmarshal([]byte(out), &q); err != nil || len(q.Rows) != 2 ||
		q.Rows[1][0] != "tester" || q.Rows[1][1] != "item.released" || q.Rows[1][2] != "tester" {
		t.Fatalf("events: err=%v out=%q", err, out)
	}
}
