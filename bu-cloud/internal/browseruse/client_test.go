package browseruse

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/nickstrad/lab-tools/bu-cloud/internal/domain"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

const id = "11111111-1111-1111-1111-111111111111"
const session = "22222222-2222-2222-2222-222222222222"
const key = "test-token-never-disclose"
const result = `{"id":"` + id + `","sessionId":"` + session + `","status":"completed","model":"bu-fast","result":"Example Domain"}`
const browser = `{"id":"` + id + `","status":"active","cdpUrl":"wss://example.com/cdp","agentSessionId":"` + session + `"}`

func client(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	c, err := New(key, s.URL+"/api/v4", s.Client())
	if err != nil {
		t.Fatal(err)
	}
	return c
}
func TestWire(t *testing.T) {
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Browser-Use-API-Key") != key {
			t.Error("auth header")
		}
		switch r.Method + " " + r.URL.Path {
		case "POST /api/v4/runs":
			var body map[string]any
			if json.NewDecoder(r.Body).Decode(&body) != nil {
				t.Error("body")
			}
			if len(body) != 4 || body["model"] != "bu-fast" || body["task"] != "goal" || body["keepAlive"] != float64(120) || body["maxCostUsd"] != "25" {
				t.Errorf("payload %+v", body)
			}
			io.WriteString(w, result)
		case "GET /api/v4/runs/" + id + "/status":
			io.WriteString(w, `{"status":"completed"}`)
		case "GET /api/v4/runs/" + id, "POST /api/v4/runs/" + id + "/cancel":
			io.WriteString(w, result)
		case "GET /api/v4/browsers":
			if r.URL.Query().Get("agentSessionId") != session || r.URL.Query().Get("pageSize") != "100" {
				t.Error("list query")
			}
			io.WriteString(w, `{"items":[`+browser+`],"totalItems":1,"pageNumber":1,"pageSize":100}`)
		case "POST /api/v4/browsers":
			body, _ := io.ReadAll(r.Body)
			if string(body) != `{"timeout":10}` {
				t.Error(string(body))
			}
			w.WriteHeader(201)
			io.WriteString(w, browser)
		case "PATCH /api/v4/browsers/" + id:
			body, _ := io.ReadAll(r.Body)
			if string(body) != `{"action":"stop"}` {
				t.Error(string(body))
			}
			io.WriteString(w, strings.Replace(browser, `"active"`, `"stopped"`, 1))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
			w.WriteHeader(404)
		}
	})
	ctx := context.Background()
	task, _ := domain.NewTask("goal", "bu-fast", time.Minute)
	if _, e := c.CreateRun(ctx, task); e != nil {
		t.Fatal(e)
	}
	if s, e := c.Status(ctx, id); e != nil || s != "completed" {
		t.Fatal(s, e)
	}
	if _, e := c.GetRun(ctx, id); e != nil {
		t.Fatal(e)
	}
	if e := c.CancelRun(ctx, id); e != nil {
		t.Fatal(e)
	}
	if bs, e := c.ListBrowsers(ctx, session); e != nil || len(bs) != 1 {
		t.Fatal(bs, e)
	}
	if _, e := c.StartBrowser(ctx, 10); e != nil {
		t.Fatal(e)
	}
	if _, e := c.StopBrowser(ctx, id); e != nil {
		t.Fatal(e)
	}
}
func TestConfig(t *testing.T) {
	for _, base := range []string{"http://example.com/api/v4", "https://user:pw@example.com", "https://example.com?key=x", "https://example.com#x", "://", "https:///x"} {
		if _, err := New(key, base, &http.Client{}); err == nil {
			t.Fatal(base)
		}
	}
	c, e := New(key, APIBase, &http.Client{})
	if e != nil || c.http.Timeout != 30*time.Second {
		t.Fatal(e)
	}
}
func TestFailuresAndRedaction(t *testing.T) {
	for _, tc := range []struct {
		code int
		body string
	}{
		{200, `null`}, {200, `{}`}, {200, `{"status":"unknown"}`}, {200, `{"status":null}`}, {200, `{} trailing`}, {200, key}, {401, key}, {429, key}, {503, key}, {307, key}, {200, strings.Repeat(" ", (8<<20)+1)},
	} {
		calls := 0
		c := client(t, func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.Header().Set("Location", "/leak?"+key)
			w.WriteHeader(tc.code)
			io.WriteString(w, tc.body)
		})
		_, e := c.Status(context.Background(), id)
		if e == nil || strings.Contains(e.Error(), key) || calls != 1 {
			t.Fatal(e, calls)
		}
	}
}

type trip func(*http.Request) (*http.Response, error)

func (f trip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type badBody struct{}

func (badBody) Read([]byte) (int, error) { return 0, errors.New(key) }
func (badBody) Close() error             { return nil }
func TestTransportAndBodyErrors(t *testing.T) {
	for _, tr := range []trip{
		func(*http.Request) (*http.Response, error) { return nil, errors.New(key) },
		func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: badBody{}}, nil
		},
		func(r *http.Request) (*http.Response, error) {
			if _, ok := r.Context().Deadline(); !ok {
				t.Error("no request deadline")
			}
			<-r.Context().Done()
			return nil, r.Context().Err()
		},
	} {
		c, _ := New(key, APIBase, &http.Client{Transport: tr})
		ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
		_, err := c.Status(ctx, id)
		cancel()
		if err == nil || strings.Contains(err.Error(), key) {
			t.Fatal(err)
		}
	}
}
func TestPaginationAndOwnership(t *testing.T) {
	calls := 0
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			io.WriteString(w, `{"items":[`+browser+`],"totalItems":2,"pageNumber":1,"pageSize":100}`)
		} else {
			io.WriteString(w, `{"items":[`+strings.Replace(browser, id, "33333333-3333-3333-3333-333333333333", 1)+`],"totalItems":2,"pageNumber":2,"pageSize":100}`)
		}
	})
	bs, err := c.ListBrowsers(context.Background(), session)
	if err != nil || len(bs) != 2 || calls != 2 {
		t.Fatal(bs, err, calls)
	}
	for _, body := range []string{`{}`, `{"items":[],"totalItems":1,"pageNumber":1,"pageSize":100}`, `{"items":[` + strings.Replace(browser, session, id, 1) + `],"totalItems":1,"pageNumber":1,"pageSize":100}`} {
		c := client(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, body) })
		if _, err := c.ListBrowsers(context.Background(), session); err == nil {
			t.Fatal(body)
		}
	}
}
func TestInvalidIDsNeverSent(t *testing.T) {
	c := client(t, func(http.ResponseWriter, *http.Request) { t.Error("request sent") })
	ctx := context.Background()
	if _, e := c.Status(ctx, "../bad"); e == nil {
		t.Fatal("status")
	}
	if _, e := c.GetRun(ctx, "bad"); e == nil {
		t.Fatal("get")
	}
	if e := c.CancelRun(ctx, "bad"); e == nil {
		t.Fatal("cancel")
	}
	if _, e := c.StopBrowser(ctx, "bad"); e == nil {
		t.Fatal("stop")
	}
	if _, e := c.ListBrowsers(ctx, "bad"); e == nil {
		t.Fatal("list")
	}
}

// Read-only opt-in smoke. The normal suite is offline when the key is absent.
func TestLiveList(t *testing.T) {
	k := os.Getenv("BROWSER_USE_API_KEY")
	if k == "" {
		t.Skip("BROWSER_USE_API_KEY absent")
	}
	base := os.Getenv("BROWSER_USE_API_BASE")
	if base == "" {
		base = APIBase
	}
	c, err := New(k, base, &http.Client{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if _, err := c.ListBrowsers(ctx, ""); err != nil {
		t.Fatal(err)
	}
}

func TestCreationIsNotRetried(t *testing.T) {
	task, _ := domain.NewTask("goal", "bu-fast", time.Minute)
	for _, status := range []int{429, 500, 503, 307} {
		calls := 0
		c := client(t, func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.Header().Set("Location", "/elsewhere")
			w.WriteHeader(status)
		})
		if _, err := c.CreateRun(context.Background(), task); err == nil || calls != 1 {
			t.Fatal(status, calls, err)
		}
		calls = 0
		if _, err := c.StartBrowser(context.Background(), 10); err == nil || calls != 1 {
			t.Fatal(status, calls, err)
		}
	}
}

func TestResponseIdentityAndStopConfirmation(t *testing.T) {
	for _, body := range []string{strings.Replace(result, id, session, 1), strings.Replace(result, "completed", "running", 1)} {
		c := client(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, body) })
		if err := c.CancelRun(context.Background(), id); err == nil {
			t.Fatal("cancel accepted", body)
		}
	}
	c := client(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, browser) })
	if _, err := c.StopBrowser(context.Background(), id); err == nil {
		t.Fatal("active stop accepted")
	}
}

func TestMalformedCreationRetainsIDs(t *testing.T) {
	task, _ := domain.NewTask("goal", "bu-fast", time.Minute)
	for _, body := range []string{
		strings.Replace(result, `"completed"`, `"unknown"`, 1),
		strings.Replace(result, `"bu-fast"`, `""`, 1),
		strings.Replace(result, `"status":"completed"`, `"status":42`, 1),
		strings.Replace(result, `"model":"bu-fast"`, `"model":{}`, 1),
		strings.Replace(result, `"result":"Example Domain"`, `"result":[]`, 1),
	} {
		t.Run(body, func(t *testing.T) {
			c := client(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, body) })
			r, err := c.CreateRun(context.Background(), task)
			if err == nil || r.ID != id || r.SessionID != session {
				t.Fatal(r, err)
			}
		})
	}
	for _, body := range []string{
		strings.Replace(browser, `"active"`, `"stopped"`, 1),
		strings.Replace(browser, `"active"`, `"unknown"`, 1),
		strings.Replace(browser, `"wss://example.com/cdp"`, `"bad-url"`, 1),
		strings.Replace(browser, `"wss://example.com/cdp"`, `null`, 1),
		strings.Replace(browser, `"status":"active"`, `"status":42`, 1),
		strings.Replace(browser, `"cdpUrl":"wss://example.com/cdp"`, `"cdpUrl":{}`, 1),
	} {
		t.Run(body, func(t *testing.T) {
			c := client(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(201); io.WriteString(w, body) })
			b, err := c.StartBrowser(context.Background(), 10)
			if err == nil || b.ID != id {
				t.Fatal(b, err)
			}
		})
	}
}
