package openai

import (
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nickstrad/lab-tools/aiusage/internal/httpfetch"
)

func TestMonthStartChicago(t *testing.T) {
	// 2027-01-01 03:00 UTC is still 2026-12-31 in Chicago.
	start, next := MonthStart(time.Date(2027, 1, 1, 3, 0, 0, 0, time.UTC))
	if start.UTC() != time.Date(2026, 12, 1, 6, 0, 0, 0, time.UTC) || next.UTC() != time.Date(2027, 1, 1, 6, 0, 0, 0, time.UTC) {
		t.Fatal(start, next)
	}
}

func TestParsePage(t *testing.T) {
	sum, more, _, err := ParsePage([]byte(`{"object":"page","data":[{"results":[{"amount":{"value":1.25,"currency":"usd"}}]},{"results":[]},{"results":[{"amount":{"value":4.14,"currency":"usd"}}]}],"has_more":false,"next_page":null}`))
	if err != nil || more || math.Abs(sum-5.39) > 1e-9 {
		t.Fatal(sum, more, err)
	}
	for _, body := range []string{`null`, `{}`, `{"data":[{"results":[{}]}]}`, `{"data":[{"results":[{"amount":{"value":1,"currency":"eur"}}]}]}`, `{"data":[],"has_more":true}`, `{"data":[{"results":[{"amount":{"value":"1","currency":"usd"}}]}]}`} {
		if _, _, _, err := ParsePage([]byte(body)); err == nil {
			t.Errorf("accepted %s", body)
		}
	}
}

func TestFetchPaginatesAndBuildsRow(t *testing.T) {
	now := time.Date(2026, 12, 26, 18, 0, 0, 0, time.UTC)
	start, _ := MonthStart(now)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Header.Get("Authorization") != "Bearer admin" || q.Get("start_time") != fmt.Sprint(start.Unix()) || q.Get("bucket_width") != "1d" {
			t.Error("bad request", r.URL.RawQuery)
		}
		if q.Get("page") == "" {
			io.WriteString(w, `{"data":[{"results":[{"amount":{"value":2,"currency":"usd"}}]}],"has_more":true,"next_page":"p2"}`)
			return
		}
		io.WriteString(w, `{"data":[{"results":[{"amount":{"value":3.39,"currency":"usd"}}]}],"has_more":false,"next_page":null}`)
	}))
	defer s.Close()
	rows, err := Client{HTTP: httpfetch.Client{URL: s.URL, Token: "admin"}, Now: func() time.Time { return now }}.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	d := rows[0].Data()
	if d.Provider != "OpenAI" || math.Abs(*d.Used-5.39) > 1e-9 || *d.Limit != MonthlyLimitUSD || math.Abs(*d.Remaining-94.61) > 1e-9 || d.ResetAt != "2027-01-01T06:00:00Z" || !strings.HasPrefix(d.Reason, "5.39% of $100") {
		t.Fatal(d)
	}
}

func TestFetchErrorRedacted(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(401) }))
	defer s.Close()
	_, err := Client{HTTP: httpfetch.Client{URL: s.URL, Token: "sk-admin-secret"}}.Fetch(context.Background())
	if err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatal(err)
	}
	if _, err := (Client{}).Fetch(context.Background()); err == nil {
		t.Fatal("missing key accepted")
	}
}
