package main

import (
	"context"
	"github.com/nickstrad/lab-tools/aiusage/internal/antigravity"
	"github.com/nickstrad/lab-tools/aiusage/internal/claude"
	"github.com/nickstrad/lab-tools/aiusage/internal/cli"
	"github.com/nickstrad/lab-tools/aiusage/internal/codex"
	"github.com/nickstrad/lab-tools/aiusage/internal/command"
	"github.com/nickstrad/lab-tools/aiusage/internal/config"
	"github.com/nickstrad/lab-tools/aiusage/internal/httpfetch"
	"github.com/nickstrad/lab-tools/aiusage/internal/muse"
	"github.com/nickstrad/lab-tools/aiusage/internal/openai"
	"github.com/nickstrad/lab-tools/aiusage/internal/openrouter"
	"github.com/nickstrad/lab-tools/aiusage/internal/report"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := cli.Run(ctx, os.Args[1:], os.Stdout, os.Stderr, func() cli.Collector {
		home, _ := os.UserHomeDir()
		c := config.Load(os.Getenv, home)
		providers := []report.Provider{
			{Name: "OpenRouter", Scope: "configured key", Client: openrouter.Client{HTTP: httpfetch.Client{URL: openrouter.Endpoint, Token: c.OpenRouter}, Scope: c.Scope}},
			{Name: "Claude", Scope: "subscription", Client: claude.Client{HTTP: httpfetch.Client{URL: claude.Endpoint, Token: c.Claude, Claude: true}}},
			{Name: "Codex", Scope: "subscription", Client: codex.Client{HTTP: httpfetch.Client{URL: codex.Endpoint, Token: c.Codex, Account: c.Account}}},
			{Name: "OpenAI", Scope: "API org month-to-date", Client: openai.Client{HTTP: httpfetch.Client{URL: openai.Endpoint, Token: c.OpenAIAdmin}}},
			{Name: "Antigravity", Scope: "subscription", Client: antigravity.Client{Run: command.Run}},
			{Name: "Muse", Scope: "subscription", Client: muse.Client{Run: command.Run}},
		}
		return report.New(append(providers, cloudProviders(c)...))
	})
	stop()
	os.Exit(code)
}
