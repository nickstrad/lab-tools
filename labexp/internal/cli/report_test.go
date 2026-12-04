package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReportCommands(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LABEXP_DB", filepath.Join(dir, "state.db"))
	t.Setenv("LABEXP_ARTIFACTS", filepath.Join(dir, "artifacts"))
	t.Setenv("LABEXT_STORE", filepath.Join(dir, "no-labext"))
	out := filepath.Join(dir, "ops")
	run := func(args ...string) (int, string, string) {
		var o, e bytes.Buffer
		code := Run(t.Context(), args, &o, &e)
		return code, o.String(), e.String()
	}
	if code, _, e := run("init"); code != 0 {
		t.Fatalf("init: %d %s", code, e)
	}

	// A migrated but idle store has no daemon activity: DOWN, still exit 0 and STATUS.md written.
	code, stdout, e := run("report", "status", "--out", out, "--json", "--now", "2026-12-04T12:00:00Z")
	if code != 0 || !json.Valid([]byte(stdout)) {
		t.Fatalf("report status: %d %q %q", code, stdout, e)
	}
	var st struct {
		Level   string   `json:"level"`
		Reasons []string `json:"reasons"`
		Queue   map[string]int64
	}
	if err := json.Unmarshal([]byte(stdout), &st); err != nil || st.Level != "DOWN" {
		t.Fatalf("status json: %v %+v", err, st)
	}
	body, err := os.ReadFile(filepath.Join(out, "STATUS.md"))
	if err != nil || !strings.HasPrefix(string(body), "DOWN: ") {
		t.Fatalf("STATUS.md: %v %q", err, body)
	}

	code, stdout, e = run("report", "digest", "--out", out, "--day", "2026-12-03", "--json", "--now", "2026-12-04T00:10:00Z")
	if code != 0 || !json.Valid([]byte(stdout)) {
		t.Fatalf("report digest: %d %q %q", code, stdout, e)
	}
	if !strings.Contains(stdout, `"new_fingerprints":[]`) {
		t.Fatalf("empty lists must encode as []: %s", stdout)
	}
	if _, err := os.Stat(filepath.Join(out, "DIGEST-2026-12-03.md")); err != nil {
		t.Fatal(err)
	}

	for _, bad := range [][]string{
		{"report", "digest", "--out", out, "--day", "yesterday", "--json"},
		{"report", "status", "--out", out, "--now", "noon", "--json"},
	} {
		if code, so, e := run(bad...); code == 0 || !json.Valid([]byte(so)) {
			t.Fatalf("%v should fail with JSON error: %d %q %q", bad, code, so, e)
		}
	}
	if code, _, _ := run("report"); code != 0 { // group usage
		t.Fatal("report with no subcommand prints usage")
	}
}
