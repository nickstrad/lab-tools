package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/engine"
	"github.com/nickstrad/lab-tools/labexp/internal/store"
)

// Listen binds the API to a numeric loopback address.
func Listen(addr string) (net.Listener, error) {
	parsed, err := netip.ParseAddrPort(addr)
	if err != nil || !parsed.Addr().IsLoopback() {
		return nil, fmt.Errorf("%w: HTTP address must be a numeric loopback IP and port", domain.ErrInvalid)
	}
	return net.Listen("tcp", parsed.String())
}

// New builds a loopback-only API with bounded request headers and bodies.
func New(e *engine.Engine) *http.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		write(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /api/v1/status", func(w http.ResponseWriter, _ *http.Request) {
		snapshot := e.Snapshot()
		snapshot.ActiveRuns = list(snapshot.ActiveRuns)
		write(w, http.StatusOK, snapshot)
	})
	mux.HandleFunc("GET /api/v1/repos", func(w http.ResponseWriter, r *http.Request) {
		rows, err := e.ListRepos(r.Context())
		respond(w, http.StatusOK, list(rows), err)
	})
	mux.HandleFunc("GET /api/v1/experiments", func(w http.ResponseWriter, r *http.Request) {
		rows, err := e.ListExperiments(r.Context(), store.ExperimentFilter{})
		respond(w, http.StatusOK, list(rows), err)
	})
	mux.HandleFunc("GET /api/v1/profiles", func(w http.ResponseWriter, r *http.Request) {
		rows, err := e.ListProfiles(r.Context())
		respond(w, http.StatusOK, list(rows), err)
	})
	mux.HandleFunc("GET /api/v1/runs", func(w http.ResponseWriter, r *http.Request) {
		f := store.RunFilter{Limit: 20}
		q := r.URL.Query()
		var err error
		if value := q.Get("limit"); value != "" {
			f.Limit, err = strconv.Atoi(value)
			if err != nil || f.Limit < 1 || f.Limit > 1000 {
				respond(w, 0, nil, fmt.Errorf("%w: limit must be between 1 and 1000", domain.ErrInvalid))
				return
			}
		}
		if value := q.Get("repo"); value != "" {
			f.RepoSlug, err = domain.ParseSlug(value)
		}
		if value := q.Get("status"); value != "" && err == nil {
			f.Status, err = domain.ParseRunStatus(value)
		}
		if err != nil {
			respond(w, 0, nil, err)
			return
		}
		rows, err := e.ListRuns(r.Context(), f)
		respond(w, http.StatusOK, list(rows), err)
	})
	mux.HandleFunc("GET /api/v1/runs/{id}", withID(func(w http.ResponseWriter, r *http.Request, id int64) {
		run, resource, err := e.GetRun(r.Context(), id)
		respond(w, http.StatusOK, map[string]any{"run": run, "resource": resource}, err)
	}))
	mux.HandleFunc("POST /api/v1/campaigns", func(w http.ResponseWriter, r *http.Request) {
		var request campaignRequest
		if !decode(w, r, &request, false) {
			return
		}
		opts, err := request.options()
		if err != nil {
			respond(w, 0, nil, err)
			return
		}
		campaign, queue, err := e.CreateCampaign(r.Context(), opts)
		respond(w, http.StatusCreated, map[string]any{"campaign": campaign, "queue": list(queue)}, err)
	})
	mux.HandleFunc("POST /api/v1/runs/{id}/replay", withID(func(w http.ResponseWriter, r *http.Request, id int64) {
		var body struct {
			Seed *int64 `json:"seed"`
		}
		if !decode(w, r, &body, true) {
			return
		}
		run, resource, err := e.Replay(r.Context(), id, body.Seed, nil)
		respond(w, http.StatusCreated, map[string]any{"run": run, "resource": resource}, err)
	}))
	mux.HandleFunc("POST /api/v1/queue/{id}/cancel", withID(func(w http.ResponseWriter, r *http.Request, id int64) {
		if !decode(w, r, &struct{}{}, true) {
			return
		}
		err := e.CancelQueueItem(r.Context(), id)
		respond(w, http.StatusOK, map[string]int64{"canceled": id}, err)
	}))
	return &http.Server{
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    16 * 1024,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			remote, _, _ := net.SplitHostPort(r.RemoteAddr)
			host := r.Host
			if name, _, err := net.SplitHostPort(host); err == nil {
				host = name
			}
			host = strings.TrimPrefix(strings.TrimSuffix(host, "]"), "[")
			if !net.ParseIP(remote).IsLoopback() || (host != "localhost" && !net.ParseIP(host).IsLoopback()) {
				write(w, http.StatusForbidden, map[string]string{"error": "loopback requests required"})
				return
			}
			if r.Method == http.MethodPost && r.Header.Get("Origin") != "" {
				write(w, http.StatusForbidden, map[string]string{"error": "browser writes are disabled"})
				return
			}
			mux.ServeHTTP(w, r.WithContext(store.WithActor(r.Context(), "httpapi")))
		}),
	}
}

func list[T any](values []T) []T {
	if values == nil {
		return []T{}
	}
	return values
}

func withID(handler func(http.ResponseWriter, *http.Request, int64)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id <= 0 {
			respond(w, 0, nil, fmt.Errorf("%w: positive ID required", domain.ErrInvalid))
			return
		}
		handler(w, r, id)
	}
}

func decode(w http.ResponseWriter, r *http.Request, out any, optional bool) bool {
	if optional && r.ContentLength == 0 {
		return true
	}
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		write(w, http.StatusUnsupportedMediaType, map[string]string{"error": "application/json required"})
		return false
	}
	reader := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024))
	reader.DisallowUnknownFields()
	if err := reader.Decode(out); err != nil {
		respond(w, 0, nil, fmt.Errorf("%w: invalid JSON body: %v", domain.ErrInvalid, err))
		return false
	}
	if err := reader.Decode(new(any)); err != io.EOF {
		respond(w, 0, nil, fmt.Errorf("%w: expected a single JSON object", domain.ErrInvalid))
		return false
	}
	return true
}

func respond(w http.ResponseWriter, success int, value any, err error) {
	if err == nil {
		write(w, success, value)
		return
	}
	code := http.StatusInternalServerError
	message := "internal server error"
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		code = http.StatusGatewayTimeout
	case errors.Is(err, store.ErrNotFound):
		code = http.StatusNotFound
	case errors.Is(err, store.ErrBusy), errors.Is(err, engine.ErrNoRunner):
		code = http.StatusServiceUnavailable
	case errors.Is(err, engine.ErrHostGuardBlocked):
		code = http.StatusTooManyRequests
	case errors.Is(err, store.ErrInvalidState), errors.Is(err, store.ErrLeaseConflict), errors.Is(err, domain.ErrTransition):
		code = http.StatusConflict
	case errors.Is(err, domain.ErrInvalid), errors.Is(err, domain.ErrOverflow):
		code = http.StatusBadRequest
	}
	if code != http.StatusInternalServerError {
		message = err.Error()
	}
	write(w, code, map[string]string{"error": message})
}

func write(w http.ResponseWriter, code int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(value)
}

type campaignRequest struct {
	Slug        string          `json:"slug"`
	Repo        string          `json:"repo"`
	Experiment  string          `json:"experiment"`
	GoalType    string          `json:"goal_type"`
	SeedStart   *int64          `json:"seed_start"`
	SeedEnd     *int64          `json:"seed_end"`
	SeedCount   *int64          `json:"seed_count"`
	ChunkSize   int             `json:"chunk_size"`
	Duration    string          `json:"duration"`
	Priority    *int            `json:"priority"`
	TargetSeeds int64           `json:"target_seeds"`
	ParamsJSON  json.RawMessage `json:"params_json"`
}

func (r campaignRequest) options() (engine.CreateCampaignOpts, error) {
	opts := engine.CreateCampaignOpts{
		SeedStart: r.SeedStart, SeedEnd: r.SeedEnd, SeedCount: r.SeedCount,
		ChunkSize: r.ChunkSize, Priority: r.Priority, TargetSeeds: r.TargetSeeds, ParamsJSON: r.ParamsJSON,
	}
	var err error
	if opts.RepoSlug, err = domain.ParseSlug(r.Repo); err != nil {
		return opts, err
	}
	if opts.ExpSlug, err = domain.ParseSlug(r.Experiment); err != nil {
		return opts, err
	}
	if r.Slug != "" {
		if opts.Slug, err = domain.ParseSlug(r.Slug); err != nil {
			return opts, err
		}
	}
	if opts.GoalType, err = domain.ParseCampaignGoalType(r.GoalType); err != nil {
		return opts, err
	}
	if r.Duration != "" {
		if opts.Duration, err = time.ParseDuration(r.Duration); err != nil || opts.Duration <= 0 {
			return opts, fmt.Errorf("%w: duration must be positive", domain.ErrInvalid)
		}
	}
	return opts, nil
}
