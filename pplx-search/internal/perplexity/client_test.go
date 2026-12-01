package perplexity

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/quick"
	"time"

	"github.com/nickstrad/lab-tools/pplx-search/internal/domain"
	"github.com/nickstrad/lab-tools/pplx-search/internal/search"
)

func TestParseProperties(t *testing.T) {
	if err := quick.Check(func(s []byte) bool {
		hits, err := ParseResults(s)
		if err != nil {
			return hits == nil
		}
		if hits == nil {
			return false
		}
		for _, h := range hits {
			if strings.TrimSpace(h.URL()) == "" {
				return false
			}
		}
		return true
	}, &quick.Config{MaxCount: 1000}); err != nil {
		t.Fatal(err)
	}
	// Generate valid payloads too, rather than only random malformed JSON.
	if err := quick.Check(func(title, url, snippet string) bool {
		h, err := domain.NewHit(title, url, snippet)
		if err != nil {
			return true
		}
		body, err := h.MarshalJSON()
		if err != nil {
			return false
		}
		hits, err := ParseResults(append(append([]byte(`{"results":[`), body...), []byte(`]}`)...))
		// JSON normalizes invalid UTF-8; quick strings are valid Unicode.
		return err == nil && len(hits) == 1 && hits[0] == h
	}, nil); err != nil {
		t.Fatal(err)
	}
}

type trip func(*http.Request) (*http.Response, error)

func (f trip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type badBody struct{}

func (badBody) Read([]byte) (int, error) { return 0, errors.New("secret") }
func (badBody) Close() error             { return nil }
func TestAdapterFailures(t *testing.T) {
	q, _ := domain.NewQuery("query", 10, nil)
	for _, tc := range []struct {
		name, endpoint string
		transport      http.RoundTripper
	}{
		{"invalid endpoint", "://bad", nil},
		{"read failure", Endpoint, trip(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: badBody{}}, nil
		})},
		{"oversize", Endpoint, trip(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(strings.Repeat(" ", (8<<20)+1)))}, nil
		})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := New("secret", &http.Client{Transport: tc.transport}, tc.endpoint, 0)
			if _, err := c.Search(context.Background(), q); err == nil || strings.Contains(err.Error(), "secret") {
				t.Fatal(err)
			}
		})
	}
}
func TestRetryCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503); cancel() }))
	defer server.Close()
	c := New("key", server.Client(), server.URL, time.Hour)
	q, _ := domain.NewQuery("q", 1, nil)
	start := time.Now()
	if _, err := c.Search(ctx, q); err == nil {
		t.Fatal("expected cancellation")
	}
	if time.Since(start) > time.Second {
		t.Fatal("backoff not interrupted")
	}
}
func TestServiceIntegration(t *testing.T) {
	// Request shape, headers, retry statuses, redirects and redaction are also
	// exercised end to end by internal/cli/integration_test.go.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{"results":[]}`) }))
	defer server.Close()
	q, _ := domain.NewQuery("query", 1, nil)
	response, err := search.New(New("key", server.Client(), server.URL, 0)).Search(context.Background(), q)
	hits := response.Hits()
	if err != nil || hits == nil || len(hits) != 0 {
		t.Fatal(hits, err)
	}
}

func TestAdapterRequest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/search" || r.Header.Get("Authorization") != "Bearer key" || r.Header.Get("Content-Type") != "application/json" {
			t.Error("incorrect request metadata")
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		if string(body) != `{"query":"Go tutorials","max_results":3,"search_domain_filter":["go.dev","golang.org"]}` {
			t.Errorf("body=%s", body)
		}
		io.WriteString(w, `{"results":[{"title":"Go","url":"https://go.dev","snippet":"Learn"}]}`)
	}))
	defer server.Close()
	q, _ := domain.NewQuery(" Go tutorials ", 3, []string{"go.dev", "golang.org"})
	hits, err := New("key", server.Client(), server.URL+"/search", 0).Search(context.Background(), q)
	if err != nil || len(hits) != 1 || hits[0].Title() != "Go" || hits[0].URL() != "https://go.dev" || hits[0].Snippet() != "Learn" {
		t.Fatal(hits, err)
	}
}
func TestMalformedParsing(t *testing.T) {
	for _, body := range []string{`null`, `{}`, `{"results":null}`, `{"results":{}}`, `{"results":[null]}`, `{"results":[{"url":" "}]}`, `{"results":[{"url":123}]}`, `{"results":[{"url":"ok","title":false}]}`, `{"results":[]} trailing`} {
		if _, err := ParseResults([]byte(body)); err == nil {
			t.Errorf("accepted %s", body)
		}
	}
}
