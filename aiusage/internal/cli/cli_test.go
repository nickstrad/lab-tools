package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/nickstrad/lab-tools/aiusage/internal/domain"
	"strings"
	"testing"
)

type fixed struct{}

func (fixed) Collect(context.Context) []domain.Row {
	r, _ := domain.Percent("working", "weekly", 10, "")
	return []domain.Row{domain.Unavailable("missing", "subscription", "no credential"), r}
}

func TestCloudTable(t *testing.T) {
	balance, err := domain.New(domain.Data{Provider: "Browser Use", Scope: "total credit balance", Unit: "USD", Remaining: domain.Number(12.5), Status: "available"})
	if err != nil {
		t.Fatal(err)
	}
	quota, err := domain.New(domain.Data{Provider: "ElevenLabs", Scope: "subscription credits", Unit: "credits", Used: domain.Number(25), Limit: domain.Number(100), Remaining: domain.Number(75), Status: "available"})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Table(&out, []domain.Row{balance, quota}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "$12.5000") || !strings.Contains(out.String(), "75 credits") || strings.Contains(out.String(), "$75") {
		t.Fatal("cloud units mislabeled", out.String())
	}
	fields := strings.Fields(strings.Split(out.String(), "\n")[1])
	// Browser Use + total credit balance precede unknown used/limit columns.
	if len(fields) < 8 || fields[5] != "—" || fields[6] != "—" {
		t.Fatal("balance rendered fabricated usage/cap", out.String())
	}
}
func TestCLI(t *testing.T) {
	for _, args := range [][]string{{}, {"--json"}, {"--help"}, {"--bad"}, {"unexpected"}} {
		var out, errOut bytes.Buffer
		calls := 0
		code := Run(context.Background(), args, &out, &errOut, func() Collector { calls++; return fixed{} })
		if len(args) > 0 && (args[0] == "--bad" || args[0] == "unexpected") {
			if code != 2 || calls != 0 {
				t.Fatal(code, calls)
			}
			continue
		}
		if code != 0 {
			t.Fatal(code, errOut.String())
		}
		if len(args) > 0 && args[0] == "--help" {
			if calls != 0 {
				t.Fatal("help read credentials")
			}
			continue
		}
		if len(args) > 0 {
			var d []domain.Data
			if json.Unmarshal(out.Bytes(), &d) != nil || len(d) != 2 || d[0].Used != nil || *d[1].Remaining != 90 {
				t.Fatal(out.String())
			}
		} else if !strings.Contains(out.String(), "90.00%") || !strings.Contains(out.String(), "no credential") {
			t.Fatal(out.String())
		}
	}
}
