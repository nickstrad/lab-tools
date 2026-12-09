package elevenlabs

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nickstrad/lab-tools/aiusage/internal/httpfetch"
)

const subscription = `{"character_count":25,"character_limit":100,"next_character_count_reset_unix":1800000000,"currency":"usd","current_overage":{"amount":"1.25","currency":"usd"},"next_invoice":null}`

func TestParseSubscription(t *testing.T) {
	rows, err := Parse([]byte(subscription))
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	q, o := rows[0].Data(), rows[1].Data()
	if q.Unit != "credits" || *q.Used != 25 || *q.Limit != 100 || *q.Remaining != 75 || q.ResetAt != "2027-01-15T08:00:00Z" || o.Unit != "USD" || *o.Used != 1.25 || o.Limit != nil || o.Remaining != nil || o.ResetAt != "" {
		t.Fatal(q, o)
	}
	// A null upcoming invoice isn't a zero bill. An actual amount is cents, not USD.
	rows, err = Parse([]byte(strings.Replace(subscription, `"next_invoice":null`, `"next_invoice":{"amount_due_cents":1234}`, 1)))
	if err != nil || len(rows) != 3 || *rows[2].Data().Used != 12.34 || rows[2].Data().ResetAt != "" {
		t.Fatal(rows, err)
	}
	rows, err = Parse([]byte(`{"character_count":120,"character_limit":100}`))
	if err != nil || *rows[0].Data().Remaining != 0 || *rows[0].Data().Used != 120 || rows[0].Data().ResetAt != "" || rows[1].Data().Status != "unavailable" {
		t.Fatal("over-limit quota or missing billing mishandled", rows, err)
	}
	rows, err = Parse([]byte(strings.ReplaceAll(subscription, `"usd"`, `"eur"`)))
	if err != nil || rows[0].Data().Status != "available" || rows[1].Data().Status != "unavailable" {
		t.Fatal("non-USD billing mislabeled", rows, err)
	}
	rows, err = Parse([]byte(`{"character_count":0,"character_limit":0,"next_character_count_reset_unix":null}`))
	if err != nil || *rows[0].Data().Used != 0 || *rows[0].Data().Limit != 0 {
		t.Fatal("zero quota rejected", rows, err)
	}
}

func TestRejectInvalidSubscription(t *testing.T) {
	for _, b := range []string{`{`, `{}`, `null`, `{"character_count":null,"character_limit":10}`, `{"character_count":-1,"character_limit":10}`, `{"character_count":1.5,"character_limit":10}`, `{"character_count":0,"character_limit":9007199254740993}`, strings.Replace(subscription, "1800000000", "-1", 1), strings.Replace(subscription, "1800000000", "253402300800", 1), strings.Replace(subscription, `"1.25"`, `"secret"`, 1), strings.Replace(subscription, `"1.25"`, `"NaN"`, 1), strings.Replace(subscription, `"1.25"`, `"-1"`, 1), strings.Replace(subscription, `"next_invoice":null`, `"next_invoice":{}`, 1)} {
		if _, err := Parse([]byte(b)); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatal("missing or unredacted parse failure", err)
		}
	}
}

func TestFetchAuthentication(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("xi-api-key") != "synthetic" || r.Header.Get("Authorization") != "" {
			t.Error("incorrect subscription auth or method")
		}
		io.WriteString(w, subscription)
	}))
	defer s.Close()
	c := Client{HTTP: httpfetch.Client{URL: s.URL, Token: "synthetic", TokenHeader: "xi-api-key"}}
	if rows, err := c.Fetch(context.Background()); err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
}
