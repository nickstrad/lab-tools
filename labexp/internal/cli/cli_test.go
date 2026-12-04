package cli

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestJSONCommandContract(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LABEXP_DB", filepath.Join(dir, "state.db"))
	t.Setenv("LABEXP_ARTIFACTS", filepath.Join(dir, "artifacts"))
	for _, tc := range []struct {
		args      []string
		code      int
		emptyList bool
	}{
		{[]string{"--json", "init"}, 0, false},
		{[]string{"repo", "list", "--json"}, 0, true},
		{[]string{"repo", "--json=1", "list"}, 0, true},
		{[]string{"repo", "list", "--bogus", "--json"}, 2, false},
		{[]string{"repo", "list", "--help", "--json"}, 0, false},
		{[]string{"exp", "list", "--json"}, 0, true},
		{[]string{"campaign", "list", "--json"}, 0, true},
		{[]string{"queue", "list", "--json"}, 0, true},
		{[]string{"runs", "list", "--json"}, 0, true},
		{[]string{"fingerprint", "list", "--json"}, 0, true},
		{[]string{"fingerprint", "list", "--experiment", "a/b", "--json"}, 1, false},
		{[]string{"fingerprint", "list", "--since", "yesterday", "--json"}, 2, false},
		{[]string{"fingerprint", "note", "a/b", "fp", "--json"}, 2, false},
		{[]string{"fingerprint", "note", "a/b", "fp", "--state", "bogus", "--json"}, 2, false},
		{[]string{"fingerprint", "note", "a/b", "fp", "--state", "fixed-in", "--json"}, 2, false},
		{[]string{"fingerprint", "note", "a/b", "fp", "--state", "wontfix", "--json"}, 1, false},
		{[]string{"version", "--json"}, 0, false},
		{[]string{"--json", "version"}, 0, false},
		{[]string{"--json", "unknown-command"}, 2, false},
		{[]string{"runs", "show", "--json", "999"}, 1, false},
	} {
		var out, diag bytes.Buffer
		got := Run(t.Context(), tc.args, &out, &diag)
		if got != tc.code || !json.Valid(out.Bytes()) {
			t.Errorf("%v: code %d, stdout %q, stderr %q", tc.args, got, out.String(), diag.String())
		}
		if tc.emptyList && out.String() != "[]\n" {
			t.Errorf("%v: empty collection encoded as %q", tc.args, out.String())
		}
	}
}

func TestVersionText(t *testing.T) {
	var out, diag bytes.Buffer
	if code := Run(t.Context(), []string{"version"}, &out, &diag); code != 0 || !strings.HasPrefix(out.String(), "labexp ") {
		t.Fatalf("code %d, stdout %q, stderr %q", code, out.String(), diag.String())
	}
	out.Reset()
	if code := Run(t.Context(), []string{"version", "--json"}, &out, &diag); code != 0 {
		t.Fatal(code)
	}
	var v struct{ Version string }
	if err := json.Unmarshal(out.Bytes(), &v); err != nil || v.Version == "" {
		t.Fatalf("version json %q: %v", out.String(), err)
	}
}
