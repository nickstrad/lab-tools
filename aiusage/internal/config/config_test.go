package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDisplayLabelValidation(t *testing.T) {
	dir := t.TempDir()
	for _, label := range []string{"", " padded ", "bad\nlabel", "bad\tlabel", strings.Repeat("x", 101), "vm-1"} {
		c := Load(func(name string) string {
			if name == "OPENROUTER_KEY_NAME" {
				return label
			}
			return ""
		}, dir)
		want := "configured key"
		if label == "vm-1" {
			want = label
		}
		if c.Scope != want {
			t.Fatalf("label %q: got %q, want %q", label, c.Scope, want)
		}
	}
}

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

func TestCloudCredentials(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "cloud.env")
	if err := os.WriteFile(file, []byte("BROWSER_USE_API_KEY='browser-file'\nexport ELEVENLABS_API_KEY=audio-file\n"), 0600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"AIUSAGE_SECRETS_FILE": file}
	get := func(k string) string { return env[k] }
	c := Load(get, dir)
	if c.BrowserUse != "browser-file" || c.ElevenLabs != "audio-file" {
		t.Fatal("cloud literal file resolution failed")
	}
	env["BROWSER_USE_API_KEY"], env["ELEVENLABS_API_KEY"] = "browser-env", "audio-env"
	c = Load(get, dir)
	if c.BrowserUse != "browser-env" || c.ElevenLabs != "audio-env" {
		t.Fatal("cloud environment did not win")
	}
	delete(env, "AIUSAGE_SECRETS_FILE")
	delete(env, "BROWSER_USE_API_KEY")
	delete(env, "ELEVENLABS_API_KEY")
	c = Load(get, dir)
	if c.BrowserUse != "" || c.ElevenLabs != "" {
		t.Fatal("implicit credentials accepted")
	}
}

func TestOpenAIAdminCredential(t *testing.T) {
	home := t.TempDir()
	env := map[string]string{}
	get := func(k string) string { return env[k] }
	if Load(get, home).OpenAIAdmin != "" {
		t.Fatal("key invented without a source")
	}
	def := filepath.Join(home, DefaultOpenAISecretsFile)
	if err := os.MkdirAll(filepath.Dir(def), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(def, []byte("OTHER=x\nOPENAI_ADMIN_KEY='default-file'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if Load(get, home).OpenAIAdmin != "default-file" {
		t.Fatal("default file not read")
	}
	explicit := filepath.Join(home, "explicit.env")
	if err := os.WriteFile(explicit, []byte("export OPENAI_ADMIN_KEY=explicit-file\n"), 0600); err != nil {
		t.Fatal(err)
	}
	env["AIUSAGE_SECRETS_FILE"] = explicit
	if Load(get, home).OpenAIAdmin != "explicit-file" {
		t.Fatal("explicit file did not win over default")
	}
	env["OPENAI_ADMIN_KEY"] = "env-key"
	if Load(get, home).OpenAIAdmin != "env-key" {
		t.Fatal("environment did not win")
	}
}
