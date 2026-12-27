// Package config reads existing credentials without refreshing or rewriting them.
package config

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

type Config struct{ OpenRouter, Scope, Claude, Codex, Account, BrowserUse, ElevenLabs, OpenAIAdmin string }

// DefaultOpenAISecretsFile (relative to home) holds the owner's read-only OpenAI
// Admin API key. It is the one file read without AIUSAGE_SECRETS_FILE naming it,
// and only for OPENAI_ADMIN_KEY, because that key lives in a different file than
// the other aiusage credentials. It is read as literals, never sourced.
const DefaultOpenAISecretsFile = "Software/.secrets/social-story-hosting.env"

func read(path string) []byte {
	f, e := os.Open(path)
	if e != nil {
		return nil
	}
	b, e := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	closeErr := f.Close()
	if e != nil || closeErr != nil || len(b) > 1<<20 {
		return nil
	}
	return b
}

// Load uses an explicit secrets file only; it never sources or executes its contents.
func Load(getenv func(string) string, home string) Config {
	c := Config{OpenRouter: strings.TrimSpace(getenv("OPENROUTER_API_KEY")), Scope: getenv("OPENROUTER_KEY_NAME")}
	if c.Scope == "" || len(c.Scope) > 100 || strings.TrimSpace(c.Scope) != c.Scope || strings.ContainsFunc(c.Scope, unicode.IsControl) {
		c.Scope = "configured key"
	}
	if c.OpenRouter == "" && getenv("AIUSAGE_SECRETS_FILE") != "" {
		c.OpenRouter = envKey(read(getenv("AIUSAGE_SECRETS_FILE")), "OPENROUTER_API_KEY")
	}
	// Resolve only explicitly selected files. The inventory is never scanned at runtime.
	c.BrowserUse = credential(getenv, "BROWSER_USE_API_KEY")
	c.ElevenLabs = credential(getenv, "ELEVENLABS_API_KEY")
	if c.OpenAIAdmin = credential(getenv, "OPENAI_ADMIN_KEY"); c.OpenAIAdmin == "" && home != "" {
		c.OpenAIAdmin = envKey(read(filepath.Join(home, DefaultOpenAISecretsFile)), "OPENAI_ADMIN_KEY")
	}
	codexHome := getenv("CODEX_HOME")
	if codexHome == "" {
		codexHome = filepath.Join(home, ".codex")
	}
	claudeHome := getenv("CLAUDE_CONFIG_DIR")
	if claudeHome == "" {
		claudeHome = filepath.Join(home, ".claude")
	}
	var ca struct {
		OAuth struct {
			Token string `json:"accessToken"`
		} `json:"claudeAiOauth"`
	}
	if json.Unmarshal(read(filepath.Join(claudeHome, ".credentials.json")), &ca) == nil {
		c.Claude = ca.OAuth.Token
	}
	var co struct {
		Tokens struct {
			Token   string `json:"access_token"`
			Account string `json:"account_id"`
		} `json:"tokens"`
	}
	if json.Unmarshal(read(filepath.Join(codexHome, "auth.json")), &co) == nil {
		c.Codex = co.Tokens.Token
		c.Account = co.Tokens.Account
	}
	return c
}

func credential(getenv func(string) string, name string) string {
	if v := strings.TrimSpace(getenv(name)); v != "" {
		return v
	}
	return envKey(read(getenv("AIUSAGE_SECRETS_FILE")), name)
}
func envKey(b []byte, key string) string {
	scanner := bufio.NewScanner(strings.NewReader(string(b)))
	value := ""
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(k) != key {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '\'' && v[len(v)-1] == '\'' || v[0] == '"' && v[len(v)-1] == '"') {
			v = v[1 : len(v)-1]
		}
		// Expansion is intentionally unsupported: only literal values are credentials.
		if strings.ContainsAny(v, "$`\r\n") {
			return ""
		}
		value = v
	}
	if scanner.Err() != nil {
		return ""
	}
	return value
}
