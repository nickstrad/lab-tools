package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// Re-exec the actual main entry (including stdin detection, environment,
// production factory and os.Exit) with test-only transport redirection. The
// production binary has no endpoint override or testing environment hooks.
func TestMainEntryHelper(t *testing.T) {
	if os.Getenv("PPLX_TEST_CHILD") != "1" {
		return
	}
	endpoint, err := url.Parse(os.Getenv("PPLX_TEST_ENDPOINT"))
	if err != nil {
		panic(err)
	}
	http.DefaultTransport = redirectTransport{endpoint}
	for i, a := range os.Args {
		if a == "--" {
			os.Args = append([]string{"pplx-search"}, os.Args[i+1:]...)
			break
		}
	}
	main()
}

type redirectTransport struct{ endpoint *url.URL }

func (r redirectTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.URL.Scheme = r.endpoint.Scheme
	clone.URL.Host = r.endpoint.Host
	clone.Host = r.endpoint.Host
	return (&http.Transport{}).RoundTrip(clone)
}
func TestMainEntry(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/search" || r.Header.Get("Authorization") != "Bearer flag-key" {
			t.Errorf("wrong main request %s %s", r.Method, r.URL.Path)
		}
		var body struct {
			Query string `json:"query"`
			Count int    `json:"max_results"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if body.Query != "stdin query" || body.Count != 2 {
			t.Errorf("request=%+v", body)
		}
		io.WriteString(w, `{"results":[{"title":"Title","url":"https://example.com","snippet":"Snippet"}]}`)
	}))
	defer server.Close()
	for _, tc := range []struct {
		name       string
		args       []string
		stdin, key string
		code       int
		want       string
	}{
		{"query", []string{"--api-key=flag-key", "--json", "-n=2"}, " stdin query\n", "env-key", 0, "[{\"title\":"},
		{"help", []string{"--help"}, "", "", 0, "Usage:"},
		{"server help", []string{"serve", "--help"}, "", "", 0, "--addr"},
		{"missing key", []string{"query"}, "", "", 1, "--api-key or PERPLEXITY_API_KEY"},
		{"bad flag", []string{"--unknown"}, "", "", 2, "flag provided but not defined"},
		{"no query", nil, "", "env-key", 1, "query is required"},
		{"server bind error", []string{"serve", "--addr=bad address"}, "", "env-key", 1, "HTTP server failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"-test.run=^TestMainEntryHelper$", "--"}, tc.args...)
			cmd := exec.Command(os.Args[0], args...)
			for _, e := range os.Environ() {
				if !strings.HasPrefix(e, "PERPLEXITY_API_KEY=") && !strings.HasPrefix(e, "PPLX_TEST_") {
					cmd.Env = append(cmd.Env, e)
				}
			}
			cmd.Env = append(cmd.Env, "PPLX_TEST_CHILD=1", "PPLX_TEST_ENDPOINT="+server.URL, "PERPLEXITY_API_KEY="+tc.key)
			cmd.Stdin = strings.NewReader(tc.stdin)
			var out, stderr bytes.Buffer
			cmd.Stdout = &out
			cmd.Stderr = &stderr
			err := cmd.Run()
			code := 0
			if err != nil {
				if exit, ok := err.(*exec.ExitError); ok {
					code = exit.ExitCode()
				} else {
					t.Fatal(err)
				}
			}
			if code != tc.code || !strings.Contains(out.String()+stderr.String(), tc.want) {
				t.Fatalf("code=%d out=%q err=%q", code, &out, &stderr)
			}
		})
	}
}
