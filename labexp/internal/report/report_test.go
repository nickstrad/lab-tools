package report

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/store"
)

var t0 = time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

type fixture struct {
	t    *testing.T
	dir  string
	db   string
	out  string
	arts string
	sql  *sql.DB
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	f := &fixture{t: t, dir: dir, db: filepath.Join(dir, "labexp.db"), out: filepath.Join(dir, "ops"), arts: filepath.Join(dir, "artifacts")}
	st, err := store.Open(context.Background(), f.db)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	f.sql, err = sql.Open("sqlite", f.db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.sql.Close() })
	f.exec(`INSERT INTO repos(id, slug, created_at, updated_at) VALUES (1, 'svc', ?, ?)`, ts(t0), ts(t0))
	f.exp(1, "alpha")
	f.exp(2, "beta")
	return f
}

func ts(t time.Time) string { return domain.FormatTime(t) }

func (f *fixture) exec(q string, args ...any) {
	f.t.Helper()
	if _, err := f.sql.Exec(q, args...); err != nil {
		f.t.Fatalf("%s: %v", q, err)
	}
}

func (f *fixture) exp(id int, slug string) {
	f.exec(`INSERT INTO experiments(id, repo_id, slug, kind, backend, seed_mode, spec_json, created_at, updated_at)
		VALUES (?, 1, ?, 'dst', 'local', 'range', '{}', ?, ?)`, id, slug, ts(t0), ts(t0))
}

// run inserts one run and returns its id; a REPRO.md is written for failures.
func (f *fixture) run(exp int, started time.Time, status, class, fp string) int64 {
	f.t.Helper()
	dir := filepath.Join(f.arts, "svc", fmt.Sprintf("e%d", exp), fmt.Sprintf("r%d", started.UnixNano()))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		f.t.Fatal(err)
	}
	if fp != "" {
		_ = os.WriteFile(filepath.Join(dir, "REPRO.md"), []byte("repro\n"), 0o644)
	}
	res, err := f.sql.Exec(`INSERT INTO runs(experiment_id, backend, argv_json, seeds_passed, seeds_failed, status, failure_fingerprint, failure_class, artifact_dir, started_at, finished_at)
		VALUES (?, 'local', '[]', 10, ?, ?, ?, ?, ?, ?, ?)`, exp, map[bool]int{true: 1, false: 0}[fp != ""], status, fp, class, dir, ts(started), ts(started.Add(time.Second)))
	if err != nil {
		f.t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

func (f *fixture) opts(now time.Time) Options {
	return Options{DBPath: f.db, ArtifactDir: f.arts, OutDir: f.out, LabextStore: filepath.Join(f.dir, "no-labext"), Now: now,
		DiskFloorBytes: 1, Systemctl: func(context.Context) string { return "active" }, HeartbeatFile: filepath.Join(f.dir, "hb")}
}

func TestStatusLiveness(t *testing.T) {
	f := newFixture(t)
	f.run(1, t0.Add(-2*time.Minute), "passed", "", "")
	ctx := context.Background()

	st, err := RunStatus(ctx, f.opts(t0))
	if err != nil {
		t.Fatal(err)
	}
	if st.Level != "OK" || st.TopLine != "OK" {
		t.Fatalf("recent run activity should be OK, got %q", st.TopLine)
	}
	body, _ := os.ReadFile(filepath.Join(f.out, StatusFileName))
	if first, _, _ := strings.Cut(string(body), "\n"); first != "OK" {
		t.Fatalf("STATUS.md line 1 = %q", first)
	}

	// Just inside and just outside the 10-minute threshold, no heartbeat file.
	st, _ = RunStatus(ctx, f.opts(t0.Add(-2*time.Minute+time.Second+10*time.Minute)))
	if st.Level != "OK" {
		t.Fatalf("exactly 10 min must not be DOWN, got %q", st.TopLine)
	}
	st, _ = RunStatus(ctx, f.opts(t0.Add(-2*time.Minute+time.Second+10*time.Minute+time.Second)))
	if st.Level != "DOWN" || !strings.HasPrefix(st.TopLine, "DOWN: no daemon activity for") {
		t.Fatalf("want DOWN after the threshold, got %q", st.TopLine)
	}

	// A fresh heartbeat file revives it even with no runs.
	if err := os.WriteFile(filepath.Join(f.dir, "hb"), []byte(ts(t0.Add(9*time.Minute))+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, _ = RunStatus(ctx, f.opts(t0.Add(10*time.Minute)))
	if st.Level != "OK" || st.Daemon.Source != "daemon heartbeat file" {
		t.Fatalf("heartbeat should count: %q via %q", st.TopLine, st.Daemon.Source)
	}
}

func TestStatusNoActivityAndMissingDB(t *testing.T) {
	f := newFixture(t)
	st, err := RunStatus(context.Background(), f.opts(t0))
	if err != nil {
		t.Fatal(err)
	}
	if st.Level != "DOWN" || st.Daemon.AgeSeconds != -1 {
		t.Fatalf("empty store has no activity: %q", st.TopLine)
	}
	o := f.opts(t0)
	o.DBPath = filepath.Join(f.dir, "missing.db")
	st, err = RunStatus(context.Background(), o)
	if err != nil || st.Level != "DOWN" || !strings.Contains(st.TopLine, "store unreadable") {
		t.Fatalf("missing db: %v %q", err, st.TopLine)
	}
	if _, err := os.Stat(o.DBPath); err == nil {
		t.Fatal("report must never create the database")
	}
}

func TestStatusDegradedQuarantineAndDiskFloor(t *testing.T) {
	f := newFixture(t)
	f.run(1, t0.Add(-time.Minute), "failed", "test", "fp1")
	f.exec(`UPDATE experiments SET quarantine_state='quarantined', quarantine_reason='fingerprint', quarantine_fingerprint='fp1',
		quarantined_at=?, probation_due_at=? WHERE id=2`, ts(t0.Add(-time.Hour)), ts(t0.Add(5*time.Hour)))
	o := f.opts(t0)
	st, err := RunStatus(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if st.Level != "DEGRADED" || !strings.Contains(st.TopLine, "svc/beta") || len(st.Quarantined) != 1 ||
		st.Quarantined[0].ProbationDueAt != ts(t0.Add(5*time.Hour)) {
		t.Fatalf("quarantine should degrade: %q %+v", st.TopLine, st.Quarantined)
	}
	f.exec(`UPDATE experiments SET quarantine_state='none' WHERE id=2`)
	o.DiskFloorBytes = 1 << 62 // impossible floor: free disk is always below it
	st, _ = RunStatus(context.Background(), o)
	if st.Level != "DEGRADED" || !strings.Contains(st.TopLine, "free disk") {
		t.Fatalf("disk floor should degrade: %q", st.TopLine)
	}
}

func TestStatusRunsQueueFingerprintsAndGrowth(t *testing.T) {
	f := newFixture(t)
	f.exec(`INSERT INTO queue_items(experiment_id, est_cpu_millis, est_mem_mb, est_duration_sec, status, created_at, updated_at) VALUES (1,1,1,1,'queued',?,?),(2,1,1,1,'running',?,?)`,
		ts(t0), ts(t0), ts(t0), ts(t0))
	f.run(1, t0.Add(-30*time.Minute), "failed", "panic", "fp-new")
	f.run(1, t0.Add(-5*time.Hour), "passed", "", "")
	f.run(2, t0.Add(-40*time.Hour), "failed", "test", "fp-old")
	f.run(2, t0.Add(-10*time.Minute), "failed", "test", "fp-old")
	o := f.opts(t0)
	st, err := RunStatus(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if st.Queue["queued"] != 1 || st.Queue["running"] != 1 || st.Queue["done"] != 0 {
		t.Fatalf("queue = %v", st.Queue)
	}
	if len(st.Runs1h) != 2 || len(st.Runs24h) != 3 {
		t.Fatalf("runs 1h=%v 24h=%v", st.Runs1h, st.Runs24h)
	}
	if len(st.NewFingerprints) != 1 || st.NewFingerprints[0].Fingerprint != "fp-new" || !st.NewFingerprints[0].ReproExists {
		t.Fatalf("new fingerprints = %+v", st.NewFingerprints)
	}
	if st.Disk.GrowthBytes != 0 {
		t.Fatalf("first sample of the day has zero growth, got %d", st.Disk.GrowthBytes)
	}
	// Grow the artifact dir and check growth against the first sample of the day.
	if err := os.WriteFile(filepath.Join(f.arts, "big.bin"), make([]byte, 5000), 0o644); err != nil {
		t.Fatal(err)
	}
	st, _ = RunStatus(context.Background(), f.opts(t0.Add(time.Minute)))
	if st.Disk.GrowthBytes < 5000 || st.Disk.GrowthSince != ts(t0) {
		t.Fatalf("growth = %d since %s", st.Disk.GrowthBytes, st.Disk.GrowthSince)
	}
	// The next UTC day starts a new baseline.
	st, _ = RunStatus(context.Background(), f.opts(t0.Add(13*time.Hour)))
	if st.Disk.GrowthBytes != 0 {
		t.Fatalf("new day must reset growth, got %d", st.Disk.GrowthBytes)
	}
}

func TestDigestNewRecurringRegression(t *testing.T) {
	f := newFixture(t)
	day := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	// fp-known: first seen the day before, recurs on the day.
	f.run(1, day.Add(-20*time.Hour), "failed", "test", "fp-known")
	f.run(1, day.Add(3*time.Hour), "failed", "test", "fp-known")
	f.run(1, day.Add(4*time.Hour), "failed", "test", "fp-known")
	// fp-new: first seen on the day.
	first := f.run(2, day.Add(5*time.Hour), "failed", "panic", "fp-new")
	f.run(2, day.Add(6*time.Hour), "failed", "panic", "fp-new")
	// fp-fixed: fixed-in recorded before the day, reappears on the day.
	f.run(1, day.Add(-48*time.Hour), "failed", "crash", "fp-fixed")
	f.exec(`INSERT INTO fingerprint_notes(experiment_id, fingerprint, state, ref, updated_at, actor) VALUES (1, 'fp-fixed', 'fixed-in', 'abc1234', ?, 'test')`, ts(day.Add(-24*time.Hour)))
	f.run(1, day.Add(7*time.Hour), "failed", "crash", "fp-fixed")
	// fp-fixed-quiet: fixed-in and did NOT reappear: absent from all lists.
	f.run(2, day.Add(-48*time.Hour), "failed", "test", "fp-quiet")
	f.exec(`INSERT INTO fingerprint_notes(experiment_id, fingerprint, state, ref, updated_at, actor) VALUES (2, 'fp-quiet', 'fixed-in', 'def5678', ?, 'test')`, ts(day.Add(-24*time.Hour)))
	f.run(2, day.Add(8*time.Hour), "passed", "", "")
	// Events: quarantine move and gc, plus rotation cycle events.
	f.exec(`INSERT INTO events(ts, actor, entity_type, entity_id, event_type, payload_json) VALUES
		(?, 'daemon', 'experiment', 2, 'item.quarantined', '{"repo":"svc","experiment":"beta","from_state":"none","to_state":"quarantined","reason":"fingerprint","fingerprint":"fp-new"}'),
		(?, 'cli', 'gc', NULL, 'gc.completed', '{"pruned_success_runs":3,"pruned_failure_runs":1,"preserved_unique_failures":2,"bytes_freed":2048,"bytes_after":4096,"orphan_dirs_removed":1}'),
		(?, 'daemon', 'rotation', NULL, 'rotation.cycle_completed', '{"cycle":7}'),
		(?, 'daemon', 'rotation', NULL, 'rotation.cycle_completed', '{"cycle":8}')`,
		ts(day.Add(9*time.Hour)), ts(day.Add(10*time.Hour)), ts(day.Add(11*time.Hour)), ts(day.Add(12*time.Hour)))

	o := f.opts(day.AddDate(0, 0, 1).Add(10 * time.Minute)) // 00:10 the next day
	d, err := RunDigest(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if d.Day != "2026-12-03" {
		t.Fatalf("default day = %s", d.Day)
	}
	if len(d.NewFingerprints) != 1 || d.NewFingerprints[0].Fingerprint != "fp-new" || d.NewFingerprints[0].Count != 2 ||
		d.NewFingerprints[0].FirstRunID != first || d.NewFingerprints[0].Class != "panic" || !d.NewFingerprints[0].ReproExists {
		t.Fatalf("new = %+v", d.NewFingerprints)
	}
	if len(d.Recurring) != 1 || d.Recurring[0].Fingerprint != "fp-known" || d.Recurring[0].Count != 2 {
		t.Fatalf("recurring = %+v", d.Recurring)
	}
	if len(d.Regressions) != 1 || d.Regressions[0].Fingerprint != "fp-fixed" || d.Regressions[0].NoteRef != "abc1234" ||
		d.Regressions[0].FirstRunID >= d.Regressions[0].WindowRunID || !d.Regressions[0].ReproExists {
		t.Fatalf("regressions = %+v", d.Regressions)
	}
	if d.CyclesCompleted == nil || *d.CyclesCompleted != 2 {
		t.Fatalf("cycles = %v", d.CyclesCompleted)
	}
	if d.SeedsSwept != 65 { // 5 failing runs x 11 seeds + 1 passing run x 10
		t.Fatalf("seeds swept = %d", d.SeedsSwept)
	}
	if len(d.QuarantineMoves) != 1 || d.QuarantineMoves[0].Item != "svc/beta" || d.QuarantineMoves[0].To != "quarantined" {
		t.Fatalf("quarantine = %+v", d.QuarantineMoves)
	}
	if len(d.GC) != 1 || d.GC[0].OrphanDirs != 1 || d.GC[0].BytesFreed != 2048 {
		t.Fatalf("gc = %+v", d.GC)
	}
	body, err := os.ReadFile(filepath.Join(f.out, DigestFileName))
	if err != nil {
		t.Fatal(err)
	}
	dated, err := os.ReadFile(filepath.Join(f.out, "DIGEST-2026-12-03.md"))
	if err != nil || string(dated) != string(body) {
		t.Fatalf("dated copy differs: %v", err)
	}
	for _, want := range []string{"## NEW fingerprints (1)", "## Regressions: fixed-in fingerprints that reappeared (1)", "## Known fingerprints that recurred (1)", "fp-fixed", "REPRO.md"} {
		if !strings.Contains(string(body), want) {
			t.Fatalf("DIGEST.md lacks %q:\n%s", want, body)
		}
	}
	if _, err := RunDigest(context.Background(), Options{DBPath: f.db, OutDir: f.out, Day: "12/03"}); err == nil {
		t.Fatal("bad --day must be rejected")
	}
}

func TestDigestKeepsLastFourteenAndDiskDelta(t *testing.T) {
	f := newFixture(t)
	f.run(1, t0.Add(-time.Minute), "passed", "", "")
	for i := 1; i <= 16; i++ {
		day := time.Date(2026, 11, i, 0, 0, 0, 0, time.UTC)
		o := f.opts(day.AddDate(0, 0, 1))
		o.Day = day.Format("2006-01-02")
		if _, err := RunDigest(context.Background(), o); err != nil {
			t.Fatal(err)
		}
	}
	matches, _ := filepath.Glob(filepath.Join(f.out, "DIGEST-*.md"))
	if len(matches) != DigestsKept {
		t.Fatalf("kept %d dated digests, want %d", len(matches), DigestsKept)
	}
	if _, err := os.Stat(filepath.Join(f.out, "DIGEST-2026-11-01.md")); err == nil {
		t.Fatal("oldest digest should be pruned")
	}

	// Disk delta needs the first sample of the day and of the next day.
	if _, err := RunStatus(context.Background(), f.opts(t0)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.arts, "x.bin"), make([]byte, 3000), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := RunStatus(context.Background(), f.opts(t0.Add(13*time.Hour))); err != nil {
		t.Fatal(err)
	}
	o := f.opts(t0.Add(13 * time.Hour))
	o.Day = "2026-12-04"
	d, err := BuildDigest(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if d.DiskDelta == nil || d.DiskDelta.ArtifactBytes != 3000 {
		t.Fatalf("disk delta = %+v", d.DiskDelta)
	}
}

func TestStatusReportsWithoutRotationOrLabext(t *testing.T) {
	f := newFixture(t)
	f.run(1, t0, "passed", "", "")
	st, err := RunStatus(context.Background(), f.opts(t0))
	if err != nil {
		t.Fatal(err)
	}
	if st.Rotation.Present || st.ArtifactStore != "absent" || len(st.Artifacts) != 0 {
		t.Fatalf("rotation=%+v store=%s", st.Rotation, st.ArtifactStore)
	}
	body, _ := os.ReadFile(filepath.Join(f.out, StatusFileName))
	for _, want := range []string{"rotation cycle: n/a", "no labext store yet", "systemctl --user is-active labexp-daemon: active"} {
		if !strings.Contains(string(body), want) {
			t.Fatalf("STATUS.md lacks %q:\n%s", want, body)
		}
	}
}

func TestWriteAtomicLeavesNoTempFiles(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "x", "STATUS.md")
	for i := 0; i < 3; i++ {
		if err := WriteAtomic(p, []byte(fmt.Sprint(i))); err != nil {
			t.Fatal(err)
		}
	}
	ents, _ := os.ReadDir(filepath.Dir(p))
	if len(ents) != 1 {
		t.Fatalf("leftover files: %v", ents)
	}
	if b, _ := os.ReadFile(p); string(b) != "2" {
		t.Fatalf("content %q", b)
	}
}
