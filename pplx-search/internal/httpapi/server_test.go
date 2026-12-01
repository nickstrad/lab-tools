package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/quick"
	"time"

	"github.com/nickstrad/lab-tools/pplx-search/internal/domain"
	"github.com/nickstrad/lab-tools/pplx-search/internal/perplexity"
	"github.com/nickstrad/lab-tools/pplx-search/internal/search"
)

type fake func(context.Context, domain.Query) ([]domain.Hit, error)

func (f fake) Search(ctx context.Context, q domain.Query) ([]domain.Hit, error) { return f(ctx, q) }
func TestHTTPBoundary(t *testing.T) {
	calls := 0
	s := search.New(fake(func(context.Context, domain.Query) ([]domain.Hit, error) { calls++; return nil, nil }))
	h := Handler(s)
	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{"GET", "/healthz", 200}, {"POST", "/healthz", 405}, {"GET", "/other", 404},
		{"POST", "/search?q=q", 405}, {"GET", "/search", 400}, {"GET", "/search?q=+", 400},
		{"GET", "/search?q=q&n=bad", 400}, {"GET", "/search?q=q&n=", 400},
		{"GET", "/search?q=q&n=1&n=2", 400}, {"GET", "/search?q=q&q=other", 400},
		{"GET", "/search?q=q&domain=", 400}, {"GET", "/search?q=%zz", 400},
		{"GET", "/search?q=q&n=-10", 200}, {"GET", "/search?q=q&n=90", 200},
	} {
		t.Run(tc.method+tc.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
			if w.Code != tc.want {
				t.Fatal(w.Code, w.Body.String())
			}
			if w.Code == 405 && w.Header().Get("Allow") != "GET" {
				t.Fatal("missing Allow")
			}
			if strings.HasPrefix(tc.path, "/search") && w.Code == 200 && w.Body.String() != "[]\n" {
				t.Fatal(w.Body.String())
			}
		})
	}
	if calls != 2 {
		t.Fatal("invalid requests reached service", calls)
	}
	h = Handler(search.New(fake(func(context.Context, domain.Query) ([]domain.Hit, error) { return nil, errors.New("secret") })))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/search?q=q", nil))
	if w.Code != 502 || strings.Contains(w.Body.String(), "secret") {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestParameterParsingProperties(t *testing.T) {
	if err := quick.Check(func(raw string) bool {
		r := httptest.NewRequest("GET", "/search", nil)
		r.URL.RawQuery = raw
		values, err := parseValues(r)
		if err != nil {
			return true
		}
		q, err := domain.NewQuery(values.text, values.count, values.domains)
		if err == nil {
			q.AssertValid()
		}
		return true
	}, nil); err != nil {
		t.Fatal(err)
	}
}
func TestRealListenerIntegration(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer server-key" {
			t.Error("wrong key")
		}
		var body struct {
			Query   string   `json:"query"`
			Count   int      `json:"max_results"`
			Domains []string `json:"search_domain_filter"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if body.Query != "Go tutorials" || body.Count != 1 || len(body.Domains) != 2 || body.Domains[0] != "go.dev" || body.Domains[1] != "golang.org" {
			t.Errorf("body=%+v", body)
		}
		if calls.Add(1) == 1 {
			w.WriteHeader(503)
			return
		}
		io.WriteString(w, `{"results":[{"title":"Go","url":"https://go.dev","snippet":"Learn"},{"url":"https://golang.org"}]}`)
	}))
	defer upstream.Close()
	s := search.New(perplexity.New("server-key", upstream.Client(), upstream.URL, time.Millisecond))
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- ServeListener(ctx, listener, Handler(s)) }()
	base := "http://" + listener.Addr().String()
	client := &http.Client{Timeout: 3 * time.Second}
	for _, path := range []string{"/healthz", "/search?q=Go+tutorials&n=1&domain=go.dev&domain=golang.org"} {
		resp, err := client.Get(base + path)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != 200 {
			t.Fatal(resp.StatusCode, string(body), err)
		}
		if path == "/healthz" {
			if string(body) != "ok\n" {
				t.Fatal(string(body))
			}
		} else {
			if string(body) != "[{\"title\":\"Go\",\"url\":\"https://go.dev\",\"snippet\":\"Learn\"}]\n" {
				t.Fatal(string(body))
			}
		}
	}
	if calls.Load() != 2 {
		t.Fatal("retry count", calls.Load())
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("shutdown stalled")
	}
	if err := Serve(context.Background(), "bad address", Handler(s)); err == nil {
		t.Fatal("accepted invalid address")
	}
}
