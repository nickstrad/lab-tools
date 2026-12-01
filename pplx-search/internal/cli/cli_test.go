package cli_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/nickstrad/lab-tools/pplx-search/internal/cli"
	"github.com/nickstrad/lab-tools/pplx-search/internal/domain"
	"github.com/nickstrad/lab-tools/pplx-search/internal/search"
)

type fakeClient func(context.Context, domain.Query) ([]domain.Hit, error)

func (f fakeClient) Search(ctx context.Context, q domain.Query) ([]domain.Hit, error) {
	return f(ctx, q)
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, errors.New(testKey) }
func TestKeyAndServerResolution(t *testing.T) {
	for _, mode := range []string{"cli", "serve"} {
		for _, tc := range []struct {
			name, env, flag, want string
			explicit              bool
			code                  int
		}{
			{"env", "env-key", "", "env-key", false, 0},
			{"override", "env-key", "flag-key", "flag-key", true, 0},
			{"flag only", "", "flag-key", "flag-key", true, 0},
			{"missing", "", "", "", false, 1},
			{"blank override", "env-key", " ", "", true, 1},
			{"empty override", "env-key", "", "", true, 1},
		} {
			t.Run(mode+"/"+tc.name, func(t *testing.T) {
				args := []string{}
				if mode == "serve" {
					args = append(args, "serve")
				}
				if tc.explicit {
					args = append(args, "--api-key="+tc.flag)
				}
				if mode == "cli" {
					args = append(args, "--json", "query")
				}
				var out, stderr bytes.Buffer
				made, served := false, false
				factory := func(key string) *search.Service {
					made = true
					if key != tc.want {
						t.Errorf("wrong key resolution")
					}
					return search.New(fakeClient(func(context.Context, domain.Query) ([]domain.Hit, error) { return nil, nil }))
				}
				serve := func(_ context.Context, addr string, h http.Handler) error {
					served = true
					if addr != "127.0.0.1:8080" {
						t.Error(addr)
					}
					return nil
				}
				code := cli.Run(context.Background(), args, nil, &out, &stderr, func(string) string { return tc.env }, factory, serve)
				if code != tc.code || made != (code == 0) || served != (mode == "serve" && code == 0) {
					t.Fatalf("code=%d made=%v served=%v err=%s", code, made, served, &stderr)
				}
				if code != 0 && (!strings.Contains(stderr.String(), "--api-key") || !strings.Contains(stderr.String(), "PERPLEXITY_API_KEY")) {
					t.Fatal("missing-key error must name both sources")
				}
			})
		}
	}
}
func TestServerFlagsAndErrors(t *testing.T) {
	for _, tc := range []struct {
		args       []string
		code       int
		addr       string
		serveError bool
	}{
		{[]string{"serve", "--addr=127.0.0.1:9999"}, 0, "127.0.0.1:9999", false},
		{[]string{"serve", "--addr=bad"}, 1, "bad", true},
		{[]string{"serve", "extra"}, 1, "", false},
		{[]string{"serve", "--unknown"}, 2, "", false},
		{[]string{"serve", "--help"}, 0, "", false},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			var stderr bytes.Buffer
			called := false
			code := cli.Run(context.Background(), tc.args, nil, io.Discard, &stderr, func(string) string { return "key" }, func(string) *search.Service {
				return search.New(fakeClient(func(context.Context, domain.Query) ([]domain.Hit, error) { return nil, nil }))
			}, func(_ context.Context, addr string, _ http.Handler) error {
				called = true
				if addr != tc.addr {
					t.Error(addr)
				}
				if tc.serveError {
					return errors.New(testKey)
				}
				return nil
			})
			if code != tc.code || called != (tc.addr != "") || strings.Contains(stderr.String(), testKey) {
				t.Fatalf("code=%d called=%v err=%s", code, called, &stderr)
			}
			if strings.Contains(strings.Join(tc.args, " "), "help") && (!strings.Contains(stderr.String(), "shell history") || !strings.Contains(stderr.String(), "process list")) {
				t.Fatal("missing help disclosure")
			}
		})
	}
}
func TestOutputFailures(t *testing.T) {
	h, _ := domain.NewHit("title", "url", "snippet")
	for _, args := range [][]string{{"query"}, {"--json", "query"}} {
		var stderr bytes.Buffer
		code := cli.Run(context.Background(), args, nil, brokenWriter{}, &stderr, func(string) string { return "key" }, func(string) *search.Service {
			return search.New(fakeClient(func(context.Context, domain.Query) ([]domain.Hit, error) { return []domain.Hit{h}, nil }))
		}, nil)
		if code != 1 || !strings.Contains(stderr.String(), "could not write results") || strings.Contains(stderr.String(), testKey) {
			t.Fatal(code, &stderr)
		}
	}
}
