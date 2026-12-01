package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestExecutable(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "bu-cloud")
	build := exec.Command("go", "build", "-o", binary, ".")
	if b, e := build.CombinedOutput(); e != nil {
		t.Fatalf("build: %s %v", b, e)
	}
	const id = "11111111-1111-1111-1111-111111111111"
	const session = "22222222-2222-2222-2222-222222222222"
	const run = `{"id":"` + id + `","sessionId":"` + session + `","status":"completed","model":"bu-ultrafast","result":"Example Domain"}`
	calls := []string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Browser-Use-API-Key") != "executable-test-token" {
			t.Error("key wiring")
		}
		calls = append(calls, r.Method+" "+r.URL.Path)
		switch r.URL.Path {
		case "/api/v4/runs", "/api/v4/runs/" + id, "/api/v4/runs/" + id + "/cancel":
			io.WriteString(w, run)
		case "/api/v4/runs/" + id + "/status":
			io.WriteString(w, `{"status":"completed"}`)
		case "/api/v4/browsers/" + id:
			if r.Method != "PATCH" {
				t.Error("expected PATCH")
			}
			body, _ := io.ReadAll(r.Body)
			if string(body) != `{"action":"stop"}` {
				t.Error(string(body))
			}
			io.WriteString(w, `{"id":"`+id+`","status":"stopped"}`)
		case "/api/v4/browsers":
			if r.Method == "POST" {
				w.WriteHeader(201)
				io.WriteString(w, `{"id":"`+id+`","status":"active","cdpUrl":42}`)
				return
			}
			io.WriteString(w, `{"items":[],"totalItems":0,"pageNumber":1,"pageSize":100}`)
		default:
			t.Error("wrong path")
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	for _, tc := range []struct {
		args []string
		key  string
		code int
		want string
	}{
		{[]string{"run", "--task=title of example.com"}, "executable-test-token", 0, "Example Domain"},
		{[]string{"browsers", "list"}, "executable-test-token", 0, "[]"},
		{[]string{"browser", "start"}, "executable-test-token", 1, "browser creation failed"},
		{[]string{"--help"}, "", 0, "Usage:"},
		{[]string{"browsers", "list"}, "", 1, "BROWSER_USE_API_KEY"},
		{[]string{"run", "--unknown"}, "", 2, "flag provided"},
	} {
		cmd := exec.Command(binary, tc.args...)
		for _, e := range os.Environ() {
			if !strings.HasPrefix(e, "BROWSER_USE_API_") {
				cmd.Env = append(cmd.Env, e)
			}
		}
		cmd.Env = append(cmd.Env, "BROWSER_USE_API_KEY="+tc.key, "BROWSER_USE_API_BASE="+server.URL+"/api/v4")
		var out, stderr bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &stderr
		err := cmd.Run()
		code := 0
		if err != nil {
			exit, ok := err.(*exec.ExitError)
			if !ok {
				t.Fatal(err)
			}
			code = exit.ExitCode()
		}
		if len(tc.args) == 2 && tc.args[1] == "start" && out.Len() != 0 {
			t.Fatal("failed start printed JSON", &out)
		}
		if code != tc.code || !strings.Contains(out.String()+stderr.String(), tc.want) {
			t.Fatal(tc.args, code, &out, &stderr)
		}
	}
	if strings.Join(calls, ",") != "POST /api/v4/runs,GET /api/v4/runs/"+id+"/status,GET /api/v4/runs/"+id+",GET /api/v4/browsers,GET /api/v4/browsers,POST /api/v4/browsers,PATCH /api/v4/browsers/"+id {
		t.Fatal(calls)
	}
}
