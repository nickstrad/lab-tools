package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/nickstrad/lab-tools/labexp/internal/engine"
	"github.com/nickstrad/lab-tools/labexp/internal/store"
)

func TestLoopbackAPI(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(t.Context(), filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	e, err := engine.New(engine.Config{ArtifactRoot: dir}, st, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	api := New(e)
	for _, tc := range []struct {
		path  string
		code  int
		array bool
	}{
		{"/healthz", http.StatusOK, false},
		{"/api/v1/status", http.StatusOK, false},
		{"/api/v1/repos", http.StatusOK, true},
		{"/api/v1/experiments", http.StatusOK, true},
		{"/api/v1/profiles", http.StatusOK, true},
		{"/api/v1/runs", http.StatusOK, true},
		{"/api/v1/runs/99", http.StatusNotFound, false},
		{"/api/v1/runs?limit=0", http.StatusBadRequest, false},
	} {
		t.Run(tc.path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1"+tc.path, nil)
			req.RemoteAddr = "127.0.0.1:1234"
			w := httptest.NewRecorder()
			api.Handler.ServeHTTP(w, req)
			if w.Code != tc.code || !json.Valid(w.Body.Bytes()) {
				t.Fatalf("response %d: %s", w.Code, w.Body.String())
			}
			if tc.array && w.Body.String() != "[]\n" {
				t.Fatalf("expected empty array, got %s", w.Body.String())
			}
		})
	}
}

func TestAdmissionStatusCodes(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code int
	}{
		{engine.ErrHostGuardBlocked, http.StatusTooManyRequests},
		{store.ErrBusy, http.StatusServiceUnavailable},
		{context.DeadlineExceeded, http.StatusGatewayTimeout},
	} {
		w := httptest.NewRecorder()
		respond(w, 0, nil, tc.err)
		if w.Code != tc.code || !json.Valid(w.Body.Bytes()) {
			t.Errorf("%v mapped to %d, body %s", tc.err, w.Code, w.Body)
		}
	}
}
