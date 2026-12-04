package report

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestArtifactStatusStaleAndDigestBuilds(t *testing.T) {
	f := newFixture(t)
	f.run(1, t0.Add(-time.Minute), "passed", "", "")
	root := filepath.Join(f.dir, "labext")
	good, bad := strings.Repeat("a", 40), strings.Repeat("b", 40)
	adir := filepath.Join(root, "artifacts", "svc-bin")
	if err := os.MkdirAll(adir, 0o755); err != nil {
		t.Fatal(err)
	}
	built := t0.Add(-30 * time.Hour)
	write := func(name, s string) {
		if err := os.WriteFile(filepath.Join(adir, name), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("current", fmt.Sprintf(`{"commit":%q,"digest":"d","built_at":%q}`, good, built.Format(time.RFC3339Nano)))
	write("builds.jsonl", fmt.Sprintf(`{"kind":"build","commit":%q,"status":"ok","started_at":%q,"log":"l"}`+"\n"+
		`{"kind":"build","commit":%q,"status":"failed","started_at":%q,"log":"l","error":"compile error"}`+"\n",
		good, built.Format(time.RFC3339Nano), bad, t0.Add(-20*time.Hour).Format(time.RFC3339Nano)))
	o := f.opts(t0)
	o.LabextStore = root
	st, err := RunStatus(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if st.Level != "DEGRADED" || !strings.Contains(st.TopLine, "svc-bin") || len(st.Artifacts) != 1 ||
		st.Artifacts[0].LastFailure != bad || st.Artifacts[0].BuildAgeSec != 30*3600 {
		t.Fatalf("stale artifact should degrade: %q %+v", st.TopLine, st.Artifacts)
	}
	// A fresh build of the moved source clears it.
	write("current", fmt.Sprintf(`{"commit":%q,"digest":"d","built_at":%q}`, good, t0.Add(-time.Hour).Format(time.RFC3339Nano)))
	if st, _ = RunStatus(context.Background(), o); st.Level != "OK" {
		t.Fatalf("recently built artifact should be OK: %q", st.TopLine)
	}
	o.Day = "2026-12-03"
	d, err := BuildDigest(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.ArtifactBuilds) != 1 || d.ArtifactBuilds[0].OK != 1 || d.ArtifactBuilds[0].Failed != 1 {
		t.Fatalf("builds = %+v", d.ArtifactBuilds)
	}
}
