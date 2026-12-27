package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestHelper(t *testing.T) {
	if os.Getenv("AIUSAGE_TEST_HELPER") != "1" {
		return
	}
	os.Args = []string{"aiusage", "--json"}
	main()
}
func TestExecutableWithoutCredentials(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"agy":  `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"window":"weekly","remaining_fraction":0.5}]}]}}}`,
		"muse": `{"schemaVersion":1,"allowance":null,"reason":"server_sent_no_usage"}`,
	} {
		if e := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\nprintf '%s' '"+body+"'\n"), 0700); e != nil {
			t.Fatal(e)
		}
	}
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	cmd := exec.Command(exe, "-test.run=^TestHelper$")
	cmd.Env = []string{"AIUSAGE_TEST_HELPER=1", "HOME=" + dir, "PATH=" + dir, "CODEX_HOME=" + dir, "CLAUDE_CONFIG_DIR=" + dir}
	b, e := cmd.Output()
	if e != nil {
		t.Fatal(e)
	}
	var rows []struct {
		Provider, Status string
		Remaining        *float64
	}
	if e := json.Unmarshal(b, &rows); e != nil {
		t.Fatal(e)
	}
	if len(rows) != 19 || rows[0].Status != "unavailable" || rows[3].Provider != "OpenAI" || rows[3].Status != "unavailable" || rows[4].Provider != "Antigravity" || *rows[4].Remaining != 50 || rows[5].Remaining != nil {
		t.Fatalf("unexpected report: %s", b)
	}
	for _, r := range rows[6:] {
		if r.Status != "unavailable" || r.Remaining != nil {
			t.Fatal("missing cloud credentials fabricated billing data")
		}
	}
}
