package main

import (
	"context"
	"testing"

	"github.com/nickstrad/lab-tools/aiusage/internal/config"
)

func TestCloudInventoryCoverage(t *testing.T) {
	want := map[string]bool{
		"Browser Use": false, "ElevenLabs": false, "Vercel": false,
		"Cloudflare": false, "turbopuffer": false, "Neon": false,
		"Render": false, "Convex": false, "Infisical": false,
		"GitHub": false, "Perplexity": false, "Google Cloud": false,
		"DigitalOcean": false,
	}
	for _, p := range cloudProviders(config.Config{}) {
		if seen, ok := want[p.Name]; !ok || seen {
			t.Fatal("unexpected/duplicate cloud platform", p.Name)
		}
		want[p.Name] = true
		if g, ok := p.Client.(gapClient); ok {
			rows, err := g.Fetch(context.Background())
			if err != nil || len(rows) != 1 || rows[0].Data().Status != "unavailable" || rows[0].Data().Reason == "" {
				t.Fatal("survey gap missing reason", p.Name)
			}
		}
	}
	for name, seen := range want {
		if !seen {
			t.Error("missing cloud platform", name)
		}
	}
}
