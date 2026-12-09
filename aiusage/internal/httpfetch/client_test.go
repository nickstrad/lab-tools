package httpfetch

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestBoundaries(t *testing.T) {
	for _, mode := range []string{"ok", "error", "oversize", "redirect", "slow"} {
		t.Run(mode, func(t *testing.T) {
			var leaked atomic.Bool
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { leaked.Store(true) }))
			defer target.Close()
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer secret" || r.Header.Get("ChatGPT-Account-Id") != "account" || r.Header.Get("anthropic-beta") == "" {
					t.Error("missing headers")
				}
				switch mode {
				case "ok":
					io.WriteString(w, `{}`)
				case "error":
					w.WriteHeader(401)
					io.WriteString(w, "secret")
				case "oversize":
					io.WriteString(w, strings.Repeat("x", MaxBody+1))
				case "redirect":
					http.Redirect(w, r, target.URL, 302)
				case "slow":
					<-r.Context().Done()
				}
			}))
			defer s.Close()
			c := Client{HTTP: &http.Client{Timeout: 100 * time.Millisecond}, URL: s.URL, Token: "secret", Account: "account", Claude: true}
			_, e := c.Get(context.Background())
			if mode == "ok" {
				if e != nil {
					t.Fatal(e)
				}
			} else if e == nil || strings.Contains(e.Error(), "secret") {
				t.Fatal("missing or unredacted error", e)
			}
			if leaked.Load() {
				t.Fatal("redirect followed")
			}
		})
	}
	c := Client{URL: "https://example.invalid"}
	if _, e := c.Get(context.Background()); e == nil {
		t.Fatal("missing credential accepted")
	}
}

func TestAPIKeyRedirects(t *testing.T) {
	for _, header := range []string{"X-Browser-Use-API-Key", "xi-api-key"} {
		t.Run(header, func(t *testing.T) {
			var leaked atomic.Bool
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { leaked.Store(true) }))
			defer target.Close()
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get(header) != "private-token" || r.Header.Get("Authorization") != "" {
					t.Error("wrong authentication header")
				}
				http.Redirect(w, r, target.URL, http.StatusFound)
			}))
			defer s.Close()
			_, err := (Client{URL: s.URL, Token: "private-token", TokenHeader: header}).Get(context.Background())
			if err == nil || strings.Contains(err.Error(), "private-token") || leaked.Load() {
				t.Fatal("API key redirect/redaction boundary failed", err)
			}
		})
	}
}
