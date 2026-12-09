package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestConfig(t *testing.T) {
	dir := t.TempDir()
	secrets := filepath.Join(dir, "secrets.env")
	if e := os.WriteFile(secrets, []byte("export OPENROUTER_API_KEY='file-key'\n"), 0600); e != nil {
		t.Fatal(e)
	}
	env := map[string]string{"AIUSAGE_SECRETS_FILE": secrets, "CODEX_HOME": dir, "CLAUDE_CONFIG_DIR": dir}
	for name, body := range map[string]string{"auth.json": `{"tokens":{"access_token":"codex-secret","account_id":"acct"}}`, ".credentials.json": `{"claudeAiOauth":{"accessToken":"claude-secret"}}`} {
		if e := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); e != nil {
			t.Fatal(e)
		}
	}
	get := func(k string) string { return env[k] }
	c := Load(get, dir)
	if c.OpenRouter != "file-key" || c.Codex != "codex-secret" || c.Claude != "claude-secret" || c.Account != "acct" {
		t.Fatal("credential resolution failed")
	}
	env["OPENROUTER_API_KEY"] = "env-key"
	if Load(get, dir).OpenRouter != "env-key" {
		t.Fatal("env did not win")
	}
	if envKey([]byte("OPENROUTER_API_KEY=$(touch /tmp/never)"), "OPENROUTER_API_KEY") != "" {
		t.Fatal("expansion accepted")
	}
}
