package browseruse

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nickstrad/lab-tools/aiusage/internal/httpfetch"
)

const balances = `{"totalCreditsBalanceUsd":12.5,"monthlyCreditsBalanceUsd":2.5,"additionalCreditsBalanceUsd":10,"planInfo":{"subscriptionCurrentPeriodEnd":null},"name":"must-not-be-output","apiKeyId":"also-not-output"}`

func TestParseBalances(t *testing.T) {
	for _, fixture := range []string{balances, strings.ReplaceAll(balances, ":null", `:"2027-01-01T00:00:00Z"`), `{"totalCreditsBalanceUsd":0,"monthlyCreditsBalanceUsd":0,"additionalCreditsBalanceUsd":0}`} {
		rows, err := Parse([]byte(fixture))
		if err != nil || len(rows) != 3 {
			t.Fatal(rows, err)
		}
		for i, r := range rows {
			d := r.Data()
			if d.Used != nil || d.Limit != nil || d.Remaining == nil || d.Unit != "USD" || d.Status != "available" || (i != 1 && d.ResetAt != "") {
				t.Fatal("balance fabricated spend, cap or reset", d)
			}
		}
		if strings.Contains(fixture, "2027") && rows[1].Data().ResetAt != "2027-01-01T00:00:00Z" {
			t.Fatal("monthly cycle end lost")
		}
	}
	rows, _ := Parse([]byte(balances))
	if *rows[0].Data().Remaining != 12.5 || *rows[1].Data().Remaining != 2.5 || *rows[2].Data().Remaining != 10 {
		t.Fatal("wrong balance fields")
	}
}

func TestRejectInvalidBalances(t *testing.T) {
	for _, b := range []string{`{`, `null`, `{}`, `{"totalCreditsBalanceUsd":0}`, strings.Replace(balances, "12.5", "null", 1), strings.Replace(balances, "12.5", "-1", 1), strings.Replace(balances, "12.5", "1e999", 1), strings.Replace(balances, "12.5", `"secret"`, 1), strings.Replace(balances, ":null", `:"not-a-date"`, 1)} {
		if _, err := Parse([]byte(b)); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatal("missing or unredacted parse failure", err)
		}
	}
}

func TestFetchAuthentication(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("X-Browser-Use-API-Key") != "synthetic" || r.Header.Get("Authorization") != "" {
			t.Error("incorrect billing auth or method")
		}
		io.WriteString(w, balances)
	}))
	defer s.Close()
	c := Client{HTTP: httpfetch.Client{URL: s.URL, Token: "synthetic", TokenHeader: "X-Browser-Use-API-Key"}}
	if rows, err := c.Fetch(context.Background()); err != nil || len(rows) != 3 {
		t.Fatal(rows, err)
	}
}
