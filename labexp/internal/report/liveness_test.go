package report

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The threshold is compared on the exact age, not on whole seconds: 10m00.9s is DOWN.
func TestDownThresholdUsesExactAge(t *testing.T) {
	f := newFixture(t)
	hb := filepath.Join(f.dir, "hb")
	if err := os.WriteFile(hb, []byte(ts(t0)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		after time.Duration
		want  string
	}{
		{10 * time.Minute, "OK"},
		{10*time.Minute + 900*time.Millisecond, "DOWN"},
		{15 * time.Minute, "DOWN"},
	} {
		st, err := RunStatus(context.Background(), f.opts(t0.Add(tc.after)))
		if err != nil {
			t.Fatal(err)
		}
		if st.Level != tc.want {
			t.Fatalf("heartbeat %s old: level %q (%s), want %q", tc.after, st.Level, st.TopLine, tc.want)
		}
	}
}
