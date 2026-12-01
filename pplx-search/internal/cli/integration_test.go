package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/nickstrad/lab-tools/pplx-search/internal/cli"
	"github.com/nickstrad/lab-tools/pplx-search/internal/domain"
	"github.com/nickstrad/lab-tools/pplx-search/internal/perplexity"
	"github.com/nickstrad/lab-tools/pplx-search/internal/search"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

const testKey = "test-token-never-disclose"

func testClient(t *testing.T, handler http.HandlerFunc) *perplexity.Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return perplexity.New(testKey, server.Client(), server.URL+"/search", time.Millisecond)
}

func invoke(args []string, in io.Reader, key string, c *perplexity.Client) (int, string, string) {
	var out, errOut bytes.Buffer
	code := cli.Run(context.Background(), args, in, &out, &errOut, func(name string) string {
		if name != "PERPLEXITY_API_KEY" {
			panic("unexpected environment lookup")
		}
		return key
	}, func(key string) *search.Service { return search.New(c) }, nil)
	return code, out.String(), errOut.String()
}

func TestRequestAndJSON(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/search" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer "+testKey || r.Header.Get("Content-Type") != "application/json" {
			t.Error("wrong request headers")
		}
		var got map[string]any
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Error(err)
		}
		want := map[string]any{"query": "Go tutorials", "max_results": float64(5), "search_domain_filter": []any{"go.dev", "golang.org"}}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("body = %#v, want %#v", got, want)
		}
		io.WriteString(w, `{"results":[{"title":"Go","url":"https://go.dev","snippet":"Learn Go"}]}`)
	})
	code, out, stderr := invoke([]string{"--json", "-n", "5", "--domain", "go.dev", "--domain=golang.org", "Go", "tutorials"}, nil, testKey, c)
	want := "[{\"title\":\"Go\",\"url\":\"https://go.dev\",\"snippet\":\"Learn Go\"}]\n"
	if code != 0 || out != want || stderr != "" {
		t.Fatalf("code %d stdout %q stderr %q", code, out, stderr)
	}
}

func TestCountsAndStdin(t *testing.T) {
	for _, tc := range []struct {
		name  string
		flags []string
		want  int
	}{
		{"default", nil, 10},
		{"short lower", []string{"-n", "-3"}, 1},
		{"long upper", []string{"--max-results=99"}, 10},
		{"long", []string{"--max-results", "4"}, 4},
		{"alias last wins", []string{"-n=2", "--max-results=6"}, 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Query   string   `json:"query"`
					Count   int      `json:"max_results"`
					Domains []string `json:"search_domain_filter"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Fatal(err)
				}
				if body.Query != "stdin query" || body.Count != tc.want || body.Domains != nil {
					t.Errorf("body = %+v", body)
				}
				io.WriteString(w, `{"results":[]}`)
			})
			code, out, stderr := invoke(append([]string{"--json"}, tc.flags...), strings.NewReader(" \nstdin query\n"), testKey, c)
			if code != 0 || out != "[]\n" || stderr != "" {
				t.Fatalf("code %d stdout %q stderr %q", code, out, stderr)
			}
		})
	}
}

func TestReadableAndArgumentPriority(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"results":[{"title":"First","url":"https://one.example","snippet":"One snippet"},{"title":"Second","url":"https://two.example","snippet":"Two snippet"}]}`)
	})
	code, out, stderr := invoke([]string{"argument query"}, brokenReader{}, testKey, c)
	want := "1. First\n   https://one.example\n   One snippet\n\n2. Second\n   https://two.example\n   Two snippet\n\n"
	if code != 0 || out != want || stderr != "" {
		t.Fatalf("code %d stdout %q stderr %q", code, out, stderr)
	}
}

type brokenReader struct{}

func (brokenReader) Read([]byte) (int, error) { return 0, errors.New(testKey) }

func TestInputErrors(t *testing.T) {
	for _, tc := range []struct {
		name      string
		args      []string
		in        io.Reader
		key, want string
		code      int
	}{
		{"missing key", []string{"query"}, nil, "", "PERPLEXITY_API_KEY", 1},
		{"blank key", []string{"query"}, nil, "  ", "PERPLEXITY_API_KEY", 1},
		{"no query", nil, nil, testKey, "query is required", 1},
		{"empty stdin", nil, strings.NewReader(" \n"), testKey, "query is required", 1},
		{"stdin failure", nil, brokenReader{}, testKey, "could not read", 1},
		{"invalid count", []string{"-n=wrong"}, nil, testKey, "invalid value", 2},
		{"empty domain", []string{"--domain= "}, nil, testKey, "domain must not be empty", 2},
		{"help", []string{"--help"}, nil, "", "Usage:", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, out, stderr := invoke(tc.args, tc.in, tc.key, nil)
			if code != tc.code || out != "" || !strings.Contains(stderr, tc.want) || strings.Contains(stderr, testKey) {
				t.Fatalf("code %d stdout %q stderr %q", code, out, stderr)
			}
		})
	}
}

func TestHTTPStatusesAndRetries(t *testing.T) {
	for _, tc := range []struct {
		name        string
		statuses    []int
		calls, code int
	}{
		{"rate limit then success", []int{429, 200}, 2, 0},
		{"server error then success", []int{503, 200}, 2, 0},
		{"persistent rate limit", []int{429, 429}, 2, 1},
		{"persistent server error", []int{500, 502}, 2, 1},
		{"unauthorized", []int{401}, 1, 1},
		{"bad request", []int{400}, 1, 1},
		{"created", []int{201}, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				index := calls
				calls++
				if index >= len(tc.statuses) {
					index = len(tc.statuses) - 1
				}
				status := tc.statuses[index]
				w.WriteHeader(status)
				if status == 200 {
					io.WriteString(w, `{"results":[]}`)
				} else {
					io.WriteString(w, testKey)
				}
			})
			code, out, stderr := invoke([]string{"--json", "query"}, nil, testKey, c)
			if code != tc.code || calls != tc.calls || strings.Contains(out+stderr, testKey) {
				t.Fatalf("code %d calls %d stdout %q stderr %q", code, calls, out, stderr)
			}
			if code != 0 && (out != "" || !strings.Contains(stderr, "HTTP ")) {
				t.Fatalf("stdout %q stderr %q", out, stderr)
			}
		})
	}
}

func TestEmptyAndMalformedResponses(t *testing.T) {
	for _, body := range []string{
		`{"results":[]}`,
		`{"results":null}`,
		`{}`,
		`null`,
		`{"results":[{"title":"Missing URL"}]}`,
		`{"results":[{"url":null}]}`,
		`{"results":[{"url":""}]}`,
		`{"results":[{"url":" \t\n"}]}`,
		`{"results":[{"url":"https://one.example"},{"title":"Missing URL"}]}`,
		`not json ` + testKey,
		`{"results":"` + testKey + `"}`,
		`{} trailing`,
	} {
		t.Run(body, func(t *testing.T) {
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, body) })
			code, out, stderr := invoke([]string{"--json", "query"}, nil, testKey, c)
			valid := body == `{"results":[]}`
			if valid {
				if code != 0 || out != "[]\n" || stderr != "" {
					t.Fatalf("code %d stdout %q stderr %q", code, out, stderr)
				}
			} else if code != 1 || out != "" || stderr != "pplx-search: invalid search API response\n" {
				t.Fatalf("code %d stdout %q stderr %q", code, out, stderr)
			}
		})
	}
}

func TestRedirectDoesNotForwardCredentials(t *testing.T) {
	calls := 0
	// Same-host redirects would normally retain Authorization, so test that case.
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/search" {
			t.Error("redirect was followed")
		}
		w.Header().Set("Location", "/elsewhere?secret="+testKey)
		w.WriteHeader(http.StatusTemporaryRedirect)
		io.WriteString(w, testKey)
	})
	code, out, stderr := invoke([]string{"query"}, nil, testKey, c)
	if code != 1 || calls != 1 || out != "" || strings.Contains(stderr, testKey) || !strings.Contains(stderr, "HTTP 307") {
		t.Fatalf("code %d calls %d stdout %q stderr %q", code, calls, out, stderr)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestTransportErrorDoesNotDiscloseCredentials(t *testing.T) {
	c := perplexity.New(testKey, &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, errors.New(testKey) })}, perplexity.Endpoint, time.Millisecond)
	code, out, stderr := invoke([]string{"query"}, nil, testKey, c)
	if code != 1 || out != "" || strings.Contains(stderr, testKey) || !strings.Contains(stderr, "network error or timeout") {
		t.Fatalf("code %d stdout %q stderr %q", code, out, stderr)
	}
}

func TestCanceledRetry(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503); cancel() })

	start := time.Now()
	q, _ := domain.NewQuery("query", 10, nil)
	if _, err := c.Search(ctx, q); err == nil {
		t.Fatal("expected cancellation error")
	}
	if time.Since(start) > time.Second {
		t.Fatal("cancellation did not interrupt backoff")
	}
}
