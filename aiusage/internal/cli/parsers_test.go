package cli_test

import (
	"github.com/nickstrad/lab-tools/aiusage/internal/antigravity"
	"github.com/nickstrad/lab-tools/aiusage/internal/claude"
	"github.com/nickstrad/lab-tools/aiusage/internal/codex"
	"github.com/nickstrad/lab-tools/aiusage/internal/domain"
	"github.com/nickstrad/lab-tools/aiusage/internal/muse"
	"github.com/nickstrad/lab-tools/aiusage/internal/openrouter"
	"testing"
)

const agyValid = `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"window":"weekly","remaining_fraction":0.9924,"reset_time":"2026-12-13T22:45:23Z"},{"window":"5h","remaining_fraction":1,"reset_time":"1970-01-01T00:00:00Z"}]}]}}}`

func FuzzParsers(f *testing.F) {
	f.Add([]byte(agyValid))
	f.Add([]byte(`null`))
	f.Add([]byte(`{"five_hour":null,"seven_day":{"utilization":0}}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		parsers := []func([]byte) ([]domain.Row, error){claude.Parse, codex.Parse, antigravity.Parse, muse.Parse, func(b []byte) ([]domain.Row, error) { return openrouter.Parse(b, "key") }}
		for _, parse := range parsers {
			rows, e := parse(b)
			if e != nil {
				continue
			}
			for _, r := range rows {
				r.AssertValid()
			}
		}
	})
}
