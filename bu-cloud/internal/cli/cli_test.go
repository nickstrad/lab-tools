package cli_test

import (
	"bytes"
	"context"
	"errors"
	"github.com/nickstrad/lab-tools/bu-cloud/internal/browseruse"
	"github.com/nickstrad/lab-tools/bu-cloud/internal/cli"
	"github.com/nickstrad/lab-tools/bu-cloud/internal/cloud"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const id = "11111111-1111-1111-1111-111111111111"
const session = "22222222-2222-2222-2222-222222222222"
const token = "test-token-never-disclose"
const run = `{"id":"` + id + `","sessionId":"` + session + `","status":"completed","model":"bu-fast","result":"Example Domain"}`
const browser = `{"id":"` + id + `","status":"active","cdpUrl":"wss://example.com/cdp"}`

func TestCLIValidation(t *testing.T) {
	for _, tc := range []struct {
		args []string
		code int
		key  string
	}{
		{nil, 2, ""}, {[]string{"--help"}, 0, ""}, {[]string{"run", "--help"}, 0, ""}, {[]string{"browser"}, 2, ""},
		{[]string{"wat"}, 2, ""}, {[]string{"run", "--bad"}, 2, ""}, {[]string{"run", "--api-key=secret"}, 2, ""}, {[]string{"run", "--max-steps=2"}, 2, ""},
		{[]string{"run"}, 1, token}, {[]string{"run", "--task=x", "--model=wrong"}, 1, token}, {[]string{"run", "--task=x", "--timeout=0"}, 1, token},
		{[]string{"browser", "stop", "../oops"}, 1, token}, {[]string{"browsers", "list", "extra"}, 1, token},
		{[]string{"browser", "start", "--timeout-minutes=0"}, 1, token}, {[]string{"browsers", "list"}, 1, ""},
	} {
		var out, stderr bytes.Buffer
		code := cli.Run(context.Background(), tc.args, &out, &stderr, func(string) string { return tc.key }, func(string, string) (*cloud.Service, error) { t.Fatal("unexpected factory"); return nil, nil })
		if code != tc.code || out.Len() != 0 || strings.Contains(stderr.String(), token) {
			t.Fatal(tc.args, code, &out, &stderr)
		}
	}
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, errors.New(token) }
func TestCLIIntegration(t *testing.T) {
	for _, name := range []string{"run", "failed", "cancelled", "list", "start", "stop", "start write failure", "write failure"} {
		t.Run(name, func(t *testing.T) {
			stopped := false
			canceled := false
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("X-Browser-Use-API-Key") != token {
					t.Error("wrong key")
				}
				switch {
				case r.URL.Path == "/runs":
					io.WriteString(w, run)
				case strings.HasSuffix(r.URL.Path, "/status"):
					status := "completed"
					if name == "failed" || name == "cancelled" {
						status = name
					}
					io.WriteString(w, `{"status":"`+status+`"}`)
				case strings.HasSuffix(r.URL.Path, "/cancel"):
					canceled = true
					io.WriteString(w, run)
				case strings.HasPrefix(r.URL.Path, "/runs/"):
					body := run
					if name == "failed" || name == "cancelled" {
						body = strings.Replace(body, "completed", name, 1)
					}
					io.WriteString(w, body)
				case r.Method == "GET":
					io.WriteString(w, `{"items":[],"totalItems":0,"pageNumber":1,"pageSize":100}`)
				case r.Method == "POST":
					w.WriteHeader(201)
					io.WriteString(w, browser)
				case r.Method == "PATCH":
					stopped = true
					io.WriteString(w, strings.Replace(browser, "active", "stopped", 1))
				default:
					t.Error("unexpected request")
				}
			}))
			defer server.Close()
			args := []string{"run", "--task=goal"}
			switch name {
			case "list":
				args = []string{"browsers", "list"}
			case "start", "start write failure":
				args = []string{"browser", "start"}
			case "stop":
				args = []string{"browser", "stop", id}
			}
			var out, stderr bytes.Buffer
			var writer io.Writer = &out
			if strings.Contains(name, "write failure") {
				writer = brokenWriter{}
			}
			code := cli.Run(context.Background(), args, writer, &stderr, func(s string) string {
				if s == "BROWSER_USE_API_KEY" {
					return token
				}
				return server.URL
			}, func(k, b string) (*cloud.Service, error) {
				c, e := browseruse.New(k, b, server.Client())
				return cloud.New(c, time.Millisecond, time.Second), e
			})
			want := 0
			if strings.Contains(name, "failure") || name == "failed" || name == "cancelled" {
				want = 1
			}
			if code != want || strings.Contains(stderr.String(), token) {
				t.Fatal(code, &out, &stderr)
			}
			if (name == "run" || name == "failed" || name == "cancelled" || name == "write failure") && !canceled {
				t.Fatal("missing cancel")
			}
			if (name == "stop" || name == "start write failure") && !stopped {
				t.Fatal("missing stop")
			}
			if name == "start" && stopped {
				t.Fatal("successful start stopped")
			}
			if (name == "failed" || name == "cancelled") && !strings.Contains(out.String(), `"status":"`+name+`"`) {
				t.Fatal("terminal JSON missing")
			}
		})
	}
}
