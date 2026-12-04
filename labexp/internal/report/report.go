// Package report writes the machine-only operations reports of plan section
// 6.3: STATUS.md (liveness and state, every few minutes) and DIGEST.md (one
// per UTC day). Everything comes from the store (opened read-only, never
// migrated), the artifact store files and the host. Nothing here needs the
// daemon to be up, and nothing is remembered between runs except the tiny
// disk-sample state file beside STATUS.md.
package report

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/runner"
)

// Defaults of the liveness contract (plan section 6.3, labexp/README.md).
const (
	DefaultDownAfter       = 10 * time.Minute
	DefaultDiskFloorBytes  = uint64(30) << 30
	HeartbeatFileName      = "daemon.heartbeat"
	StateFileName          = ".status-state.json"
	StatusFileName         = "STATUS.md"
	DigestFileName         = "DIGEST.md"
	DigestsKept            = 14
	artifactStaleAfter     = 24 * time.Hour
	failingStatuses        = `'failed','incomplete','infra_error'`
	systemctlTimeout       = 3 * time.Second
	stateDaysKept          = 20
	levelOK                = "OK"
	levelDegraded          = "DEGRADED"
	levelDown              = "DOWN"
	timeLayoutHuman        = "2006-01-02 15:04:05Z"
	unknown                = "unknown"
	notePresentRotationTbl = "rotation_state" // TODO(orchestrator): confirm B3's cycle table name after B3 lands.
)

// Options configure one report run. Zero values mean the documented default.
type Options struct {
	DBPath      string
	ArtifactDir string
	LabextStore string // artifact store root; absent or empty means "no store"
	OutDir      string
	Now         time.Time // zero: the real clock; tests and --now inject it
	Day         string    // digest only, YYYY-MM-DD; default: the UTC day before Now

	// HeartbeatFile is the file the daemon touches on every heartbeat tick.
	// Default: daemon.heartbeat beside the database.
	HeartbeatFile string
	// Systemctl returns "active", "inactive", "failed" ... or "unknown".
	// Default runs `systemctl --user is-active labexp-daemon` with a timeout.
	Systemctl func(ctx context.Context) string
	// Unit is the systemd user unit checked by the default Systemctl (default labexp-daemon).
	Unit           string
	DownAfter      time.Duration
	DiskFloorBytes uint64
}

func (o Options) now() time.Time {
	if o.Now.IsZero() {
		return time.Now().UTC()
	}
	return o.Now.UTC()
}

func (o Options) downAfter() time.Duration {
	if o.DownAfter <= 0 {
		return DefaultDownAfter
	}
	return o.DownAfter
}

func (o Options) diskFloor() uint64 {
	if o.DiskFloorBytes == 0 {
		return DefaultDiskFloorBytes
	}
	return o.DiskFloorBytes
}

func (o Options) heartbeatFile() string {
	if o.HeartbeatFile != "" {
		return o.HeartbeatFile
	}
	return filepath.Join(filepath.Dir(o.DBPath), HeartbeatFileName)
}

func (o Options) validate() error {
	if strings.TrimSpace(o.DBPath) == "" {
		return fmt.Errorf("%w: database path is required", domain.ErrInvalid)
	}
	if strings.TrimSpace(o.OutDir) == "" {
		return fmt.Errorf("%w: output directory is required", domain.ErrInvalid)
	}
	return nil
}

// ---- read-only database access ----

type roDB struct{ db *sql.DB }

func openRO(path string) (*roDB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(abs); err != nil {
		return nil, fmt.Errorf("database %s: %w", abs, err)
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(abs)}
	db, err := sql.Open("sqlite", u.String()+"?mode=ro&_pragma=query_only(ON)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return &roDB{db: db}, nil
}

func (d *roDB) Close() error { return d.db.Close() }

// columns returns the column set of table (empty when the table is absent).
func (d *roDB) columns(ctx context.Context, table string) map[string]bool {
	out := map[string]bool{}
	rows, err := d.db.QueryContext(ctx, `SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var n string
		if rows.Scan(&n) == nil {
			out[n] = true
		}
	}
	return out
}

func (d *roDB) scalarString(ctx context.Context, q string, args ...any) (string, error) {
	var ns sql.NullString
	if err := d.db.QueryRowContext(ctx, q, args...).Scan(&ns); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	return ns.String, nil
}

// ---- status data ----

// Status is STATUS.md as data (also the --json output).
type Status struct {
	GeneratedAt     string            `json:"generated_at"`
	Level           string            `json:"level"` // OK | DEGRADED | DOWN
	TopLine         string            `json:"top_line"`
	Reasons         []string          `json:"reasons"`
	Daemon          DaemonInfo        `json:"daemon"`
	Rotation        RotationInfo      `json:"rotation"`
	Queue           map[string]int64  `json:"queue_depth"`
	Runs1h          []RunCount        `json:"runs_1h"`
	Runs24h         []RunCount        `json:"runs_24h"`
	Quarantined     []QuarantineEntry `json:"quarantined"`
	NewFingerprints []FingerprintRow  `json:"new_fingerprints_24h"`
	Artifacts       []ArtifactInfo    `json:"artifacts"`
	ArtifactStore   string            `json:"artifact_store"` // "absent" | "present"
	Disk            DiskInfo          `json:"disk"`
	WrittenTo       string            `json:"written_to,omitempty"`

	age time.Duration // exact age of the newest daemon activity; AgeSeconds is its truncation
}

// DaemonInfo is the liveness evidence.
type DaemonInfo struct {
	LastActivity string `json:"last_activity"` // empty when none was found
	AgeSeconds   int64  `json:"age_seconds"`   // -1 when none was found
	Source       string `json:"source"`
	Systemd      string `json:"systemd"` // active|inactive|failed|...|unknown
}

// RotationInfo is the current rotation cycle (plan B3), when it exists.
type RotationInfo struct {
	Present bool  `json:"present"`
	Cycle   int64 `json:"cycle"`
}

// RunCount is runs grouped by status and failure class.
type RunCount struct {
	Status string `json:"status"`
	Class  string `json:"class"`
	Count  int64  `json:"count"`
}

// QuarantineEntry is one quarantined item.
type QuarantineEntry struct {
	Item           string `json:"item"`
	State          string `json:"state"`
	Reason         string `json:"reason"`
	Fingerprint    string `json:"fingerprint,omitempty"`
	QuarantinedAt  string `json:"quarantined_at,omitempty"`
	ProbationDueAt string `json:"probation_due_at,omitempty"`
}

// FingerprintRow is a failure fingerprint summarized over a window.
type FingerprintRow struct {
	Experiment  string `json:"experiment"`
	Fingerprint string `json:"fingerprint"`
	Class       string `json:"class"`
	Count       int64  `json:"count"`         // runs inside the window
	FirstRunID  int64  `json:"first_run_id"`  // the all-time first failing run of this fingerprint
	WindowRunID int64  `json:"window_run_id"` // the first such run inside the window; ReproPath is its REPRO.md
	FirstSeen   string `json:"first_seen"`
	ReproPath   string `json:"repro_path,omitempty"`
	ReproExists bool   `json:"repro_exists"`
	NoteState   string `json:"note_state,omitempty"`
	NoteRef     string `json:"note_ref,omitempty"`
}

// ArtifactInfo is one artifact of the labext store.
type ArtifactInfo struct {
	Name           string `json:"name"`
	CurrentCommit  string `json:"current_commit,omitempty"`
	BuiltAt        string `json:"built_at,omitempty"`
	BuildAgeSec    int64  `json:"build_age_seconds"` // -1 without a current build
	NewestCommit   string `json:"newest_attempted_commit,omitempty"`
	SourceMoved    bool   `json:"source_moved"`
	LastFailure    string `json:"last_failure,omitempty"`
	LastFailureAt  string `json:"last_failure_at,omitempty"`
	LastFailureErr string `json:"last_failure_error,omitempty"`
	Stale          bool   `json:"stale"`
}

// DiskInfo is free space, sizes and growth.
type DiskInfo struct {
	FreeBytes      int64  `json:"free_bytes"` // -1 when unknown
	ArtifactBytes  int64  `json:"artifact_bytes"`
	LabextBytes    int64  `json:"labext_bytes"`
	DBBytes        int64  `json:"db_bytes"`
	GrowthBytes    int64  `json:"growth_bytes_today"`
	GrowthSince    string `json:"growth_since"`
	FloorBytes     int64  `json:"free_floor_bytes"`
	GrowthBaseline *Disk  `json:"growth_baseline,omitempty"`
}

// Disk is one disk sample kept in the state file.
type Disk struct {
	At            string `json:"at"`
	FreeBytes     int64  `json:"free_bytes"`
	ArtifactBytes int64  `json:"artifact_bytes"`
	LabextBytes   int64  `json:"labext_bytes"`
	DBBytes       int64  `json:"db_bytes"`
}

func (d Disk) total() int64 { return d.ArtifactBytes + d.LabextBytes + d.DBBytes }

type stateFile struct {
	Days map[string]Disk `json:"first_sample_of_day"`
}

// BuildStatus gathers STATUS data. It writes nothing.
func BuildStatus(ctx context.Context, o Options) (*Status, *Disk, error) {
	if err := o.validate(); err != nil {
		return nil, nil, err
	}
	now := o.now()
	st := &Status{
		GeneratedAt: domain.FormatTime(now),
		Reasons:     []string{},
		Queue:       map[string]int64{},
		Runs1h:      []RunCount{}, Runs24h: []RunCount{},
		Quarantined: []QuarantineEntry{}, NewFingerprints: []FingerprintRow{},
		Artifacts: []ArtifactInfo{}, ArtifactStore: "absent",
	}
	sysctl := o.Systemctl
	if sysctl == nil {
		unit := o.Unit
		if unit == "" {
			unit = "labexp-daemon"
		}
		sysctl = func(c context.Context) string { return realSystemctl(c, unit) }
	}
	st.Daemon = DaemonInfo{AgeSeconds: -1, Systemd: sysctl(ctx)}

	db, err := openRO(o.DBPath)
	if err != nil {
		st.Level, st.Reasons = levelDown, []string{"store unreadable: " + err.Error()}
		st.TopLine = levelDown + ": " + st.Reasons[0]
		st.fillDisk(ctx, o, now)
		return st, nil, nil
	}
	defer db.Close()

	// Daemon liveness: the newest of the heartbeat file, the newest daemon
	// event and the newest run activity.
	best, src := latestActivity(ctx, db, o.heartbeatFile())
	if !best.IsZero() {
		st.Daemon.LastActivity = domain.FormatTime(best)
		st.Daemon.Source = src
		age := max(now.Sub(best), 0)
		st.Daemon.AgeSeconds = int64(age / time.Second)
		st.age = age
	}

	st.Rotation = rotationInfo(ctx, db)
	if st.Queue, err = queueDepth(ctx, db); err != nil {
		return nil, nil, err
	}
	hasClass := db.columns(ctx, "runs")["failure_class"]
	if st.Runs1h, err = runCounts(ctx, db, hasClass, now.Add(-time.Hour), now.Add(time.Nanosecond)); err != nil {
		return nil, nil, err
	}
	if st.Runs24h, err = runCounts(ctx, db, hasClass, now.Add(-24*time.Hour), now.Add(time.Nanosecond)); err != nil {
		return nil, nil, err
	}
	if st.Quarantined, err = quarantined(ctx, db); err != nil {
		return nil, nil, err
	}
	fps, err := fingerprintRows(ctx, db, now.Add(-24*time.Hour), now.Add(time.Nanosecond))
	if err != nil {
		return nil, nil, err
	}
	for _, f := range fps {
		if f.isNew {
			st.NewFingerprints = append(st.NewFingerprints, f.FingerprintRow)
		}
	}
	st.Artifacts, st.ArtifactStore = artifactStatus(o.LabextStore, now)
	baseline := st.fillDisk(ctx, o, now)

	st.verdict(o)
	return st, baseline, nil
}

// verdict sets Level, Reasons and TopLine from the gathered data.
func (st *Status) verdict(o Options) {
	var reasons []string
	if st.Daemon.AgeSeconds < 0 {
		st.Level = levelDown
		st.Reasons = []string{fmt.Sprintf("no daemon activity found (systemd %s)", st.Daemon.Systemd)}
		st.TopLine = levelDown + ": " + st.Reasons[0]
		return
	}
	if age := st.age; age > o.downAfter() {
		st.Level = levelDown
		st.Reasons = []string{fmt.Sprintf("no daemon activity for %s (last %s via %s; systemd %s)",
			age.Round(time.Second), st.Daemon.LastActivity, st.Daemon.Source, st.Daemon.Systemd)}
		st.TopLine = levelDown + ": " + st.Reasons[0]
		return
	}
	if n := len(st.Quarantined); n > 0 {
		names := make([]string, 0, n)
		for _, q := range st.Quarantined {
			names = append(names, q.Item)
		}
		reasons = append(reasons, fmt.Sprintf("%d item(s) quarantined: %s", n, strings.Join(names, ", ")))
	}
	if st.Disk.FreeBytes >= 0 && uint64(st.Disk.FreeBytes) < o.diskFloor() {
		reasons = append(reasons, fmt.Sprintf("free disk %s below floor %s", gib(st.Disk.FreeBytes), gib(int64(o.diskFloor()))))
	}
	for _, a := range st.Artifacts {
		if a.Stale {
			reasons = append(reasons, fmt.Sprintf("artifact %s: no build for %s while source moved to %s",
				a.Name, (time.Duration(a.BuildAgeSec)*time.Second).Round(time.Minute), short(a.NewestCommit)))
		}
	}
	st.Reasons = reasons
	if len(reasons) > 0 {
		st.Level = levelDegraded
		st.TopLine = levelDegraded + ": " + strings.Join(reasons, "; ")
		return
	}
	st.Level, st.TopLine = levelOK, levelOK
}

func (st *Status) fillDisk(ctx context.Context, o Options, now time.Time) *Disk {
	d := &st.Disk
	d.FloorBytes = int64(o.diskFloor())
	d.FreeBytes = freeBytes(filepath.Dir(o.DBPath))
	d.ArtifactBytes = dirSize(o.ArtifactDir)
	d.LabextBytes = dirSize(o.LabextStore)
	d.DBBytes = fileSizes(o.DBPath, o.DBPath+"-wal", o.DBPath+"-shm")
	sample := Disk{At: domain.FormatTime(now), FreeBytes: d.FreeBytes, ArtifactBytes: d.ArtifactBytes, LabextBytes: d.LabextBytes, DBBytes: d.DBBytes}
	state := loadState(o.OutDir)
	day := now.Format("2006-01-02")
	base, ok := state.Days[day]
	if !ok {
		base = sample
	}
	d.GrowthBaseline = &base
	d.GrowthSince = base.At
	d.GrowthBytes = sample.total() - base.total()
	_ = ctx
	return &sample
}

func latestActivity(ctx context.Context, db *roDB, heartbeat string) (time.Time, string) {
	var best time.Time
	var src string
	consider := func(s, name string) {
		if s == "" {
			return
		}
		if t, err := domain.ParseTime(s); err == nil && t.After(best) {
			best, src = t, name
		}
	}
	if b, err := os.ReadFile(heartbeat); err == nil {
		consider(strings.TrimSpace(strings.SplitN(string(b), "\n", 2)[0]), "daemon heartbeat file")
	}
	if s, err := db.scalarString(ctx, `SELECT MAX(ts) FROM events WHERE entity_type = 'daemon'`); err == nil {
		consider(s, "daemon event")
	}
	if s, err := db.scalarString(ctx, `SELECT MAX(COALESCE(finished_at, started_at)) FROM runs`); err == nil {
		consider(s, "run activity")
	}
	return best, src
}

func rotationInfo(ctx context.Context, db *roDB) RotationInfo {
	// TODO(orchestrator): B3 owns the rotation schema. Until it lands, read the
	// cycle number from table rotation_state(cycle) or, failing that, from the
	// newest rotation.* event payload's "cycle". Adjust names after B3 merges.
	if cols := db.columns(ctx, notePresentRotationTbl); cols["cycle"] {
		var n sql.NullInt64
		if db.db.QueryRowContext(ctx, `SELECT MAX(cycle) FROM `+notePresentRotationTbl).Scan(&n) == nil && n.Valid {
			return RotationInfo{Present: true, Cycle: n.Int64}
		}
	}
	var n sql.NullInt64
	if db.db.QueryRowContext(ctx, `SELECT MAX(CAST(json_extract(payload_json, '$.cycle') AS INTEGER)) FROM events WHERE event_type LIKE 'rotation.%'`).Scan(&n) == nil && n.Valid {
		return RotationInfo{Present: true, Cycle: n.Int64}
	}
	return RotationInfo{}
}

func queueDepth(ctx context.Context, db *roDB) (map[string]int64, error) {
	out := map[string]int64{"queued": 0, "leased": 0, "running": 0, "done": 0, "canceled": 0}
	rows, err := db.db.QueryContext(ctx, `SELECT status, COUNT(*) FROM queue_items GROUP BY status`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var s string
		var n int64
		if err := rows.Scan(&s, &n); err != nil {
			return nil, err
		}
		out[s] = n
	}
	return out, rows.Err()
}

func runCounts(ctx context.Context, db *roDB, hasClass bool, from, to time.Time) ([]RunCount, error) {
	class := `''`
	if hasClass {
		class = `failure_class`
	}
	rows, err := db.db.QueryContext(ctx, `SELECT status, `+class+`, COUNT(*) FROM runs WHERE started_at >= ? AND started_at < ?
		GROUP BY 1, 2 ORDER BY 1, 2`, domain.FormatTime(from), domain.FormatTime(to))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RunCount{}
	for rows.Next() {
		var c RunCount
		if err := rows.Scan(&c.Status, &c.Class, &c.Count); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func quarantined(ctx context.Context, db *roDB) ([]QuarantineEntry, error) {
	out := []QuarantineEntry{}
	if !db.columns(ctx, "experiments")["quarantine_state"] {
		return out, nil
	}
	rows, err := db.db.QueryContext(ctx, `SELECT p.slug || '/' || e.slug, e.quarantine_state, e.quarantine_reason, e.quarantine_fingerprint,
			COALESCE(e.quarantined_at, ''), COALESCE(e.probation_due_at, '')
		FROM experiments e JOIN repos p ON p.id = e.repo_id WHERE e.quarantine_state <> 'none' ORDER BY 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var q QuarantineEntry
		if err := rows.Scan(&q.Item, &q.State, &q.Reason, &q.Fingerprint, &q.QuarantinedAt, &q.ProbationDueAt); err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

type fpWindowRow struct {
	FingerprintRow
	isNew      bool
	regression bool // note says fixed-in and a run after the note reappeared
}

// fingerprintRows lists every failing fingerprint with a run in [from, to),
// with its all-time first sighting and its triage note.
func fingerprintRows(ctx context.Context, db *roDB, from, to time.Time) ([]fpWindowRow, error) {
	cols := db.columns(ctx, "runs")
	class := `''`
	if cols["failure_class"] {
		class = `MAX(r.failure_class)`
	}
	noteJoin, noteCols := ``, `'', '', '', 0`
	if len(db.columns(ctx, "fingerprint_notes")) > 0 {
		noteJoin = ` LEFT JOIN fingerprint_notes n ON n.experiment_id = r.experiment_id AND n.fingerprint = r.failure_fingerprint`
		noteCols = `COALESCE(n.state, ''), COALESCE(n.ref, ''), COALESCE(n.updated_at, ''),
			COALESCE(SUM(CASE WHEN n.state = 'fixed-in' AND r.started_at > n.updated_at THEN 1 ELSE 0 END), 0)`
	}
	rows, err := db.db.QueryContext(ctx, `SELECT p.slug || '/' || e.slug, r.failure_fingerprint, `+class+`,
			COUNT(*), MIN(r.id),
			(SELECT MIN(y.id) FROM runs y WHERE y.experiment_id = r.experiment_id AND y.failure_fingerprint = r.failure_fingerprint AND y.status IN (`+failingStatuses+`)),
			(SELECT MIN(y.started_at) FROM runs y WHERE y.experiment_id = r.experiment_id AND y.failure_fingerprint = r.failure_fingerprint AND y.status IN (`+failingStatuses+`)),
			`+noteCols+`
		FROM runs r JOIN experiments e ON e.id = r.experiment_id JOIN repos p ON p.id = e.repo_id`+noteJoin+`
		WHERE r.failure_fingerprint <> '' AND r.status IN (`+failingStatuses+`) AND r.started_at >= ? AND r.started_at < ?
		GROUP BY r.experiment_id, r.failure_fingerprint
		ORDER BY 7 DESC, 1, 2`, domain.FormatTime(from), domain.FormatTime(to))
	if err != nil {
		return nil, err
	}
	var out []fpWindowRow
	for rows.Next() {
		var f fpWindowRow
		var noteUpdated string
		var afterNote int64
		if err := rows.Scan(&f.Experiment, &f.Fingerprint, &f.Class, &f.Count, &f.WindowRunID, &f.FirstRunID, &f.FirstSeen,
			&f.NoteState, &f.NoteRef, &noteUpdated, &afterNote); err != nil {
			rows.Close()
			return nil, err
		}
		f.isNew = f.FirstSeen >= domain.FormatTime(from)
		f.regression = f.NoteState == string(domain.NoteFixedIn) && afterNote > 0
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	for i := range out {
		var dir sql.NullString
		_ = db.db.QueryRowContext(ctx, `SELECT artifact_dir FROM runs WHERE id = ?`, out[i].WindowRunID).Scan(&dir)
		if dir.Valid && dir.String != "" {
			out[i].ReproPath = filepath.Join(dir.String, runner.ReproFileName)
			_, err := os.Stat(out[i].ReproPath)
			out[i].ReproExists = err == nil
		}
	}
	return out, nil
}

// ---- host ----

func realSystemctl(ctx context.Context, unit string) string {
	cctx, cancel := context.WithTimeout(ctx, systemctlTimeout)
	defer cancel()
	out, err := exec.CommandContext(cctx, "systemctl", "--user", "is-active", unit).Output()
	s := strings.TrimSpace(string(out))
	if cctx.Err() != nil || (err != nil && s == "") {
		return unknown
	}
	if s == "" {
		return unknown
	}
	return strings.SplitN(s, "\n", 2)[0] // is-active exits non-zero for inactive/failed but still prints the state
}

func freeBytes(dir string) int64 {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return -1
	}
	return int64(uint64(st.Bavail) * uint64(st.Bsize))
}

func dirSize(dir string) int64 {
	if dir == "" {
		return 0
	}
	n, err := runner.DirSizeBytes(dir)
	if err != nil {
		return 0
	}
	return n
}

func fileSizes(paths ...string) int64 {
	var n int64
	for _, p := range paths {
		if fi, err := os.Stat(p); err == nil {
			n += fi.Size()
		}
	}
	return n
}

// ---- state file and atomic output ----

func loadState(outDir string) stateFile {
	s := stateFile{Days: map[string]Disk{}}
	if b, err := os.ReadFile(filepath.Join(outDir, StateFileName)); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	if s.Days == nil {
		s.Days = map[string]Disk{}
	}
	return s
}

func saveState(outDir, day string, sample Disk) error {
	s := loadState(outDir)
	if _, ok := s.Days[day]; !ok {
		s.Days[day] = sample
	}
	if len(s.Days) > stateDaysKept {
		keys := make([]string, 0, len(s.Days))
		for k := range s.Days {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys[:len(keys)-stateDaysKept] {
			delete(s.Days, k)
		}
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return WriteAtomic(filepath.Join(outDir, StateFileName), append(b, '\n'))
}

// WriteAtomic writes data beside path as a temp file, syncs it and renames it
// over path, so a reader never sees a partial file.
func WriteAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	cleanup := func() { _ = os.Remove(name) }
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Chmod(name, 0o644); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(name, path); err != nil {
		cleanup()
		return err
	}
	return nil
}

// RunStatus builds the status, writes STATUS.md atomically and records the
// day's first disk sample. The returned Status is the --json output.
func RunStatus(ctx context.Context, o Options) (*Status, error) {
	st, sample, err := BuildStatus(ctx, o)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(o.OutDir, StatusFileName)
	if err := WriteAtomic(path, []byte(st.Markdown())); err != nil {
		return nil, fmt.Errorf("write %s: %w", path, err)
	}
	st.WrittenTo = path
	if sample == nil {
		s := Disk{At: st.GeneratedAt, FreeBytes: st.Disk.FreeBytes, ArtifactBytes: st.Disk.ArtifactBytes, LabextBytes: st.Disk.LabextBytes, DBBytes: st.Disk.DBBytes}
		sample = &s
	}
	if err := saveState(o.OutDir, o.now().Format("2006-01-02"), *sample); err != nil {
		return nil, fmt.Errorf("write state: %w", err)
	}
	return st, nil
}

// ---- small formatting helpers ----

func gib(b int64) string { return fmt.Sprintf("%.1f GiB", float64(b)/(1<<30)) }

func human(b int64) string {
	neg := ""
	if b < 0 {
		neg, b = "-", -b
	}
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%s%d B", neg, b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%s%.1f %ciB", neg, float64(b)/float64(div), "KMGTPE"[exp])
}

func short(c string) string {
	if len(c) > 12 {
		return c[:12]
	}
	return c
}
