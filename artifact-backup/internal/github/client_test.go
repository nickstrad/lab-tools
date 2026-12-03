package github

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nickstrad/lab-tools/artifact-backup/internal/domain"
)

func TestVisitAndPrivateAssetRedirect(t *testing.T) {
	cdn := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("API credential left origin")
		}
		fmt.Fprint(w, "file")
	}))
	defer cdn.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-key" {
			t.Error("missing auth")
		}
		switch r.URL.Path {
		case "/repos/test/project/releases":
			if r.URL.Query().Get("per_page") != "100" {
				t.Error("missing pagination")
			}
			fmt.Fprint(w, `[{"id":1,"tag_name":"v1"},{"id":2,"tag_name":"draft","draft":true}]`)
		case "/repos/test/project/releases/1/assets":
			fmt.Fprint(w, `[{"state":"uploaded","id":3,"name":"a.tar","size":4},{"state":"new","id":4}]`)
		case "/repos/test/project/releases/assets/3":
			if r.Header.Get("Accept") != "application/octet-stream" {
				t.Error("missing download header")
			}
			http.Redirect(w, r, cdn.URL+"/test?secret=private", http.StatusFound)
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer origin.Close()
	client := cdn.Client()
	client.CheckRedirect = Redirect
	c := Client{Base: origin.URL, Token: "test-key", HTTP: client}
	repo, _ := domain.ParseRepository("test/project")
	visits := 0
	err := c.Visit(t.Context(), repo, func(a domain.Asset) error {
		visits++
		if a.Key() != "github/test/project/1/3/a.tar" {
			t.Fatal(a.Key())
		}
		body, err := c.Open(t.Context(), a)
		if err != nil {
			return err
		}
		defer body.Close()
		data, err := io.ReadAll(body)
		if string(data) != "file" {
			t.Errorf("wrong body: %q", data)
		}
		return err
	})
	if err != nil || visits != 1 {
		t.Fatalf("visits=%d error=%v", visits, err)
	}
}

func TestReleasePaginationAndRedaction(t *testing.T) {
	pages := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("page") {
		case "1":
			pages++
			fmt.Fprint(w, "["+strings.Repeat(`{"id":2,"draft":true},`, 99)+`{"id":2,"draft":true}]`)
		case "2":
			pages++
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, "test-key")
		default:
			t.Error(r.URL)
		}
	}))
	defer server.Close()
	repo, _ := domain.ParseRepository("test/project")
	c := Client{Base: server.URL, Token: "test-key", HTTP: server.Client()}
	err := c.Visit(t.Context(), repo, func(domain.Asset) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "429") || strings.Contains(err.Error(), "test-key") || pages != 2 {
		t.Fatalf("pages=%d err=%v", pages, err)
	}
}
