package main

import (
	"context"

	"github.com/nickstrad/lab-tools/aiusage/internal/browseruse"
	"github.com/nickstrad/lab-tools/aiusage/internal/config"
	"github.com/nickstrad/lab-tools/aiusage/internal/domain"
	"github.com/nickstrad/lab-tools/aiusage/internal/elevenlabs"
	"github.com/nickstrad/lab-tools/aiusage/internal/httpfetch"
	"github.com/nickstrad/lab-tools/aiusage/internal/report"
)

// Gaps are explicit, offline rows, not speculative calls with unrelated tokens.
type gapClient struct{ name, reason string }

func (g gapClient) Fetch(context.Context) ([]domain.Row, error) {
	return []domain.Row{domain.Unavailable(g.name, "cloud billing", g.reason)}, nil
}

func cloudProviders(c config.Config) []report.Provider {
	providers := []report.Provider{
		{Name: "Browser Use", Scope: "project credits", Client: browseruse.Client{HTTP: httpfetch.Client{URL: browseruse.Endpoint, Token: c.BrowserUse, TokenHeader: "X-Browser-Use-API-Key"}}},
		{Name: "ElevenLabs", Scope: "subscription billing", Client: elevenlabs.Client{HTTP: httpfetch.Client{URL: elevenlabs.Endpoint, Token: c.ElevenLabs, TokenHeader: "xi-api-key"}}},
	}
	for _, g := range []gapClient{
		{"Vercel", "survey gap: needs Vercel token and team scope for billing charges; see README"},
		{"Cloudflare", "survey gap: needs account ID and Billing Read token; documented R2 token is not local"},
		{"turbopuffer", "survey gap: no local key; no account billing route found in public API"},
		{"Neon", "survey gap: needs Neon API key/org and consumption-enabled plan; Gemini Neon key is unrelated"},
		{"Render", "survey gap: no local API key; public API has metrics but no invoice/spend route found"},
		{"Convex", "survey gap: no local management token; team billing is in dashboard, no public spend route found"},
		{"Infisical", "survey gap: no local CLI/identity; public API has no billing/plan route found"},
		{"GitHub", "survey gap: billing returned HTTP 404; needs eligible account and billing-authorized token; see README"},
		{"Perplexity", "survey gap: no documented API balance route found; Computer analytics rejected existing key (HTTP 401)"},
		{"Google Cloud", "survey gap: Gemini/YouTube/Drive credentials do not provide billing IAM or cost export access"},
		{"DigitalOcean", "survey gap: VM host only; no local API token for balance or billing insights"},
	} {
		providers = append(providers, report.Provider{Name: g.name, Scope: "cloud billing", Client: g})
	}
	return providers
}
