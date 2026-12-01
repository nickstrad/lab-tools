package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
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
	for _, name := range []string{"run", "failed", "cancelled", "list", "start", "stop", "start write failure", "write failure", "cleanup failure", "failed cleanup failure", "malformed start", "poll failure"} {
		t.Run(name, func(t *testing.T) {
			stopped := false
			canceled := false
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("X-Browser-Use-API-Key") != token {
					t.Error("wrong key")
				}
				switch {
				case r.URL.Path == "/runs":
					if name == "poll failure" {
						io.WriteString(w, strings.Replace(run, "completed", "queued", 1))
						return
					}
					io.WriteString(w, run)
				case strings.HasSuffix(r.URL.Path, "/status"):
					if name == "poll failure" {
						w.WriteHeader(503)
						return
					}
					status := "completed"
					if name == "failed" || name == "cancelled" || name == "failed cleanup failure" {
						status = strings.Fields(name)[0]
					}
					io.WriteString(w, `{"status":"`+status+`"}`)
				case strings.HasSuffix(r.URL.Path, "/cancel"):
					canceled = true
					io.WriteString(w, run)
				case strings.HasPrefix(r.URL.Path, "/runs/"):
					body := run
					if name == "failed" || name == "cancelled" || name == "failed cleanup failure" {
						body = strings.Replace(body, "completed", strings.Fields(name)[0], 1)
					}
					io.WriteString(w, body)
				case r.Method == "GET":
					if strings.Contains(name, "cleanup failure") {
						io.WriteString(w, `{"items":[`+strings.TrimSuffix(browser, "}")+`,"agentSessionId":"`+session+`"}],"totalItems":1,"pageNumber":1,"pageSize":100}`)
						return
					}
					io.WriteString(w, `{"items":[],"totalItems":0,"pageNumber":1,"pageSize":100}`)
				case r.Method == "POST":
					w.WriteHeader(201)
					if name == "malformed start" {
						io.WriteString(w, strings.Replace(browser, "wss://example.com/cdp", "bad-url", 1))
						return
					}
					io.WriteString(w, browser)
				case r.Method == "PATCH":
					stopped = true
					if strings.Contains(name, "cleanup failure") {
						w.WriteHeader(503)
						return
					}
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
			case "start", "start write failure", "malformed start":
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
			if strings.Contains(name, "failure") || name == "failed" || name == "cancelled" || name == "malformed start" {
				want = 1
			}
			if code != want || strings.Contains(stderr.String(), token) {
				t.Fatal(code, &out, &stderr)
			}
			if canceled && name != "poll failure" {
				t.Fatal("terminal run cancelled unnecessarily")
			}
			if strings.Contains(name, "cleanup failure") {
				var result struct {
					Status string  `json:"status"`
					Result *string `json:"result"`
				}
				wantStatus := "completed"
				if name == "failed cleanup failure" {
					wantStatus = "failed"
				}
				if json.Unmarshal(out.Bytes(), &result) != nil || result.Status != wantStatus || result.Result == nil || *result.Result != "Example Domain" || !strings.Contains(stderr.String(), "billing cleanup failed") || !stopped {
					t.Fatal(code, &out, &stderr)
				}
			}
			if name == "poll failure" && (out.Len() != 0 || !canceled || code != 1) {
				t.Fatal(code, &out, &stderr, canceled)
			}
			if name == "malformed start" && (out.Len() != 0 || !stopped || stderr.Len() == 0) {
				t.Fatal(code, &out, &stderr, stopped)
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
