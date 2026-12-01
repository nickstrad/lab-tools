// Package httpapi translates HTTP requests into search service calls.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/nickstrad/lab-tools/pplx-search/internal/domain"
	"github.com/nickstrad/lab-tools/pplx-search/internal/search"
)

func Handler(service *search.Service) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			http.Error(w, "method not allowed", 405)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("/search", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			http.Error(w, "method not allowed", 405)
			return
		}
		values, err := parseValues(r)
		if err != nil {
			http.Error(w, "invalid query parameters", 400)
			return
		}
		q, err := domain.NewQuery(values.text, values.count, values.domains)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		response, err := service.Search(ctx, q)
		if err != nil {
			http.Error(w, "search failed", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(response.Hits())
	})
	return mux
}

type queryValues struct {
	text    string
	count   int
	domains []string
}

func parseValues(r *http.Request) (queryValues, error) {
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return queryValues{}, err
	}
	count := 10
	if ns, ok := values["n"]; ok {
		if len(ns) != 1 {
			return queryValues{}, errors.New("duplicate count")
		}
		count, err = strconv.Atoi(ns[0])
		if err != nil {
			return queryValues{}, err
		}
	}
	if len(values["q"]) != 1 {
		return queryValues{}, errors.New("one query required")
	}
	return queryValues{values.Get("q"), count, values["domain"]}, nil
}

// Serve owns the listener and shuts down when ctx is canceled.
func Serve(ctx context.Context, addr string, handler http.Handler) error {
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return errors.New("could not listen on server address")
	}
	return ServeListener(ctx, listener, handler)
}

// ServeListener supports an already bound listener, including random-port tests.
func ServeListener(ctx context.Context, listener net.Listener, handler http.Handler) error {
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 35 * time.Second, IdleTimeout: 60 * time.Second}
	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		select {
		case <-ctx.Done():
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if server.Shutdown(shutdownCtx) != nil {
				server.Close()
			}
		case <-done:
		}
	}()
	err := server.Serve(listener)
	close(done)
	<-stopped
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	if err != nil {
		return errors.New("HTTP server failed")
	}
	return nil
}
