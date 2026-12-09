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
