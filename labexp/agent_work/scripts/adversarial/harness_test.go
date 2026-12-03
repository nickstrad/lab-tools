//go:build adversarial

// Package adversarial hosts reusable, extendable adversarial test harnesses
// targeting labexp's internal packages (SQLite concurrency & sandbox breakouts,
// parser/YAML bombs, nasty-fault OTLP servers, process-group kill & symlink
// escapes, bin-packing/circuit-breaker stress, k8s & HTTP abuse).
//
// Run all adversarial suites from labexp/:
//
//	go test -tags=adversarial -race -v ./agent_work/scripts/adversarial/...
//	make test-adversarial
//
// Harnesses are build-tagged so they never affect default builds or fast unit
// tests, while staying inside the labexp module so they can exercise internal/
// boundaries directly.
package adversarial

import (
	"context"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/store"
)

// OpenTempStore creates an isolated SQLite Store in t.TempDir() for adversarial
// tests and registers automatic Close cleanup.
func OpenTempStore(t *testing.T) *store.Store {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "adversarial.db")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("store.Open(%q): %v", dbPath, err)
	}
	t.Cleanup(func() {
		_ = st.Close()
	})
	return st
}

// AssertNoGoroutineLeak checks that goroutine count returns within slack of
// baseline after a short settle window (catching leaked workers/watchers).
func AssertNoGoroutineLeak(t *testing.T, baseline int, slack int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if runtime.NumGoroutine() <= baseline+slack {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Errorf("potential goroutine leak: baseline=%d, current=%d (allowed slack=%d)",
		baseline, runtime.NumGoroutine(), slack)
}
