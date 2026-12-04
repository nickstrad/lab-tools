package report

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	_ "modernc.org/sqlite" // registers the database/sql driver used by openRO
)

// Digest is DIGEST.md as data (also the --json output).
type Digest struct {
	Day         string `json:"day"`
	From        string `json:"from"`
	To          string `json:"to"`
	GeneratedAt string `json:"generated_at"`

	CyclesCompleted *int64             `json:"cycles_completed"` // null: no rotation data in the store
	SeedsSwept      int64              `json:"seeds_swept"`
	Runs            []RunCount         `json:"runs"`
	NewFingerprints []FingerprintRow   `json:"new_fingerprints"`
	Recurring       []FingerprintRow   `json:"recurring_fingerprints"`
	Regressions     []FingerprintRow   `json:"regressions"`
	QuarantineMoves []QuarantineChange `json:"quarantine_changes"`
	ArtifactBuilds  []BuildCount       `json:"artifact_builds"`
	GC              []GCEntry          `json:"gc"`
	DiskDelta       *DiskDelta         `json:"disk_delta"` // null: no samples for both ends
	WrittenTo       []string           `json:"written_to,omitempty"`
}

// QuarantineChange is one item.* event.
type QuarantineChange struct {
	At          string `json:"at"`
	Item        string `json:"item"`
	Event       string `json:"event"`
	From        string `json:"from_state,omitempty"`
	To          string `json:"to_state,omitempty"`
	Reason      string `json:"reason,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
}

// GCEntry is one gc.completed event.
type GCEntry struct {
	At                string `json:"at"`
	PrunedSuccessRuns int64  `json:"pruned_success_runs"`
	PrunedFailureRuns int64  `json:"pruned_failure_runs"`
	PreservedUnique   int64  `json:"preserved_unique_failures"`
	OrphanDirs        int64  `json:"orphan_dirs_removed"`
	BytesFreed        int64  `json:"bytes_freed"`
	BytesAfter        int64  `json:"bytes_after"`
}

// DiskDelta is the change between the first status samples of the day and of
// the next day.
type DiskDelta struct {
	From          string `json:"from"`
	To            string `json:"to"`
	FreeBytes     int64  `json:"free_bytes_change"`
	ArtifactBytes int64  `json:"artifact_bytes_change"`
	LabextBytes   int64  `json:"labext_bytes_change"`
	DBBytes       int64  `json:"db_bytes_change"`
}

// BuildDigest gathers the digest for o.Day (default: the UTC day before Now).
// It writes nothing.
func BuildDigest(ctx context.Context, o Options) (*Digest, error) {
	if err := o.validate(); err != nil {
		return nil, err
	}
	now := o.now()
	day := o.Day
	if day == "" {
		day = now.AddDate(0, 0, -1).Format("2006-01-02")
	}
	start, err := time.Parse("2006-01-02", day)
	if err != nil {
		return nil, fmt.Errorf("%w: --day %q must be YYYY-MM-DD", domain.ErrInvalid, day)
	}
	start = start.UTC()
	end := start.AddDate(0, 0, 1)
	d := &Digest{
		Day: day, From: domain.FormatTime(start), To: domain.FormatTime(end), GeneratedAt: domain.FormatTime(now),
		Runs: []RunCount{}, NewFingerprints: []FingerprintRow{}, Recurring: []FingerprintRow{}, Regressions: []FingerprintRow{},
		QuarantineMoves: []QuarantineChange{}, ArtifactBuilds: []BuildCount{}, GC: []GCEntry{},
	}
	db, err := openRO(o.DBPath)
	if err != nil {
		return nil, err
	}
	defer db.Close()

	hasClass := db.columns(ctx, "runs")["failure_class"]
	if d.Runs, err = runCounts(ctx, db, hasClass, start, end); err != nil {
		return nil, err
	}
	var seeds sql.NullInt64
	if err := db.db.QueryRowContext(ctx, `SELECT SUM(seeds_passed + seeds_failed) FROM runs WHERE started_at >= ? AND started_at < ?`,
		d.From, d.To).Scan(&seeds); err != nil {
		return nil, err
	}
	d.SeedsSwept = seeds.Int64

	// TODO(orchestrator): B3 emits the cycle events. Until it lands this counts
	// rotation.cycle_completed events and stays null when the store has no
	// rotation.* events at all. Adjust the event name after B3 merges.
	var anyRot int64
	_ = db.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM events WHERE event_type LIKE 'rotation.%'`).Scan(&anyRot)
	if anyRot > 0 {
		var n int64
		if err := db.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM events WHERE event_type = 'rotation.cycle_completed' AND ts >= ? AND ts < ?`,
			d.From, d.To).Scan(&n); err != nil {
			return nil, err
		}
		d.CyclesCompleted = &n
	}

	fps, err := fingerprintRows(ctx, db, start, end)
	if err != nil {
		return nil, err
	}
	for _, f := range fps {
		switch {
		case f.regression:
			d.Regressions = append(d.Regressions, f.FingerprintRow)
		case f.isNew:
			d.NewFingerprints = append(d.NewFingerprints, f.FingerprintRow)
		default:
			d.Recurring = append(d.Recurring, f.FingerprintRow)
		}
	}
	sort.SliceStable(d.Recurring, func(i, j int) bool { return d.Recurring[i].Count > d.Recurring[j].Count })

	if d.QuarantineMoves, err = quarantineChanges(ctx, db, d.From, d.To); err != nil {
		return nil, err
	}
	d.ArtifactBuilds = buildCounts(o.LabextStore, start, end)
	if d.GC, err = gcEntries(ctx, db, d.From, d.To); err != nil {
		return nil, err
	}
	d.DiskDelta = diskDelta(o.OutDir, day, end.Format("2006-01-02"))
	return d, nil
}

func quarantineChanges(ctx context.Context, db *roDB, from, to string) ([]QuarantineChange, error) {
	rows, err := db.db.QueryContext(ctx, `SELECT ts, event_type, payload_json FROM events
		WHERE event_type LIKE 'item.%' AND ts >= ? AND ts < ? ORDER BY id`, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []QuarantineChange{}
	for rows.Next() {
		var ts, et, payload string
		if err := rows.Scan(&ts, &et, &payload); err != nil {
			return nil, err
		}
		var p map[string]any
		_ = json.Unmarshal([]byte(payload), &p)
		str := func(k string) string { s, _ := p[k].(string); return s }
		out = append(out, QuarantineChange{At: ts, Item: str("repo") + "/" + str("experiment"), Event: et,
			From: str("from_state"), To: str("to_state"), Reason: str("reason"), Fingerprint: str("fingerprint")})
	}
	return out, rows.Err()
}

func gcEntries(ctx context.Context, db *roDB, from, to string) ([]GCEntry, error) {
	rows, err := db.db.QueryContext(ctx, `SELECT ts, payload_json FROM events WHERE event_type = 'gc.completed' AND ts >= ? AND ts < ? ORDER BY id`, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GCEntry{}
	for rows.Next() {
		var ts, payload string
		if err := rows.Scan(&ts, &payload); err != nil {
			return nil, err
		}
		var p map[string]float64
		_ = json.Unmarshal([]byte(payload), &p)
		out = append(out, GCEntry{At: ts, PrunedSuccessRuns: int64(p["pruned_success_runs"]), PrunedFailureRuns: int64(p["pruned_failure_runs"]),
			PreservedUnique: int64(p["preserved_unique_failures"]), OrphanDirs: int64(p["orphan_dirs_removed"]),
			BytesFreed: int64(p["bytes_freed"]), BytesAfter: int64(p["bytes_after"])})
	}
	return out, rows.Err()
}

func diskDelta(outDir, day, next string) *DiskDelta {
	s := loadState(outDir)
	a, ok1 := s.Days[day]
	b, ok2 := s.Days[next]
	if !ok1 || !ok2 {
		return nil
	}
	return &DiskDelta{From: a.At, To: b.At, FreeBytes: b.FreeBytes - a.FreeBytes, ArtifactBytes: b.ArtifactBytes - a.ArtifactBytes,
		LabextBytes: b.LabextBytes - a.LabextBytes, DBBytes: b.DBBytes - a.DBBytes}
}

// RunDigest builds the digest, writes DIGEST-<day>.md and DIGEST.md atomically
// and keeps only the newest DigestsKept dated files.
func RunDigest(ctx context.Context, o Options) (*Digest, error) {
	d, err := BuildDigest(ctx, o)
	if err != nil {
		return nil, err
	}
	body := []byte(d.Markdown())
	dated := filepath.Join(o.OutDir, "DIGEST-"+d.Day+".md")
	latest := filepath.Join(o.OutDir, DigestFileName)
	for _, p := range []string{dated, latest} {
		if err := WriteAtomic(p, body); err != nil {
			return nil, fmt.Errorf("write %s: %w", p, err)
		}
		d.WrittenTo = append(d.WrittenTo, p)
	}
	matches, _ := filepath.Glob(filepath.Join(o.OutDir, "DIGEST-????-??-??.md"))
	sort.Strings(matches)
	if len(matches) > DigestsKept {
		for _, old := range matches[:len(matches)-DigestsKept] {
			_ = os.Remove(old)
		}
	}
	return d, nil
}

// ---- markdown ----

func tableRuns(b *strings.Builder, rows []RunCount) {
	if len(rows) == 0 {
		b.WriteString("none\n\n")
		return
	}
	b.WriteString("| status | class | runs |\n| --- | --- | ---: |\n")
	for _, r := range rows {
		fmt.Fprintf(b, "| %s | %s | %d |\n", r.Status, dash(r.Class), r.Count)
	}
	b.WriteString("\n")
}

func tableFingerprints(b *strings.Builder, rows []FingerprintRow, window string) {
	if len(rows) == 0 {
		b.WriteString("none\n\n")
		return
	}
	fmt.Fprintf(b, "| experiment | class | fingerprint | runs %s | first run (ever) | first seen | run in window | REPRO.md of that run | note |\n| --- | --- | --- | ---: | ---: | --- | ---: | --- | --- |\n", window)
	for _, r := range rows {
		repro := "(no run dir)"
		if r.ReproPath != "" {
			repro = "`" + r.ReproPath + "`"
			if !r.ReproExists {
				repro += " (missing)"
			}
		}
		note := dash(r.NoteState)
		if r.NoteRef != "" {
			note += " " + r.NoteRef
		}
		fmt.Fprintf(b, "| %s | %s | `%s` | %d | %d | %s | %d | %s | %s |\n", r.Experiment, dash(r.Class), r.Fingerprint, r.Count, r.FirstRunID, r.FirstSeen, r.WindowRunID, repro, note)
	}
	b.WriteString("\n")
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// Markdown renders the digest.
func (d *Digest) Markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "# labexp digest %s (UTC)\n\nGenerated %s. Window %s to %s. Machine-written, no AI.\n\n", d.Day, d.GeneratedAt, d.From, d.To)
	b.WriteString("## Totals\n\n")
	if d.CyclesCompleted != nil {
		fmt.Fprintf(&b, "- cycles completed: %d\n", *d.CyclesCompleted)
	} else {
		b.WriteString("- cycles completed: n/a (no rotation data in the store)\n")
	}
	fmt.Fprintf(&b, "- seeds swept: %d\n\n## Runs by outcome and class\n\n", d.SeedsSwept)
	tableRuns(&b, d.Runs)
	fmt.Fprintf(&b, "## NEW fingerprints (%d)\n\n", len(d.NewFingerprints))
	tableFingerprints(&b, d.NewFingerprints, "that day")
	fmt.Fprintf(&b, "## Regressions: fixed-in fingerprints that reappeared (%d)\n\n", len(d.Regressions))
	tableFingerprints(&b, d.Regressions, "that day")
	fmt.Fprintf(&b, "## Known fingerprints that recurred (%d)\n\n", len(d.Recurring))
	tableFingerprints(&b, d.Recurring, "that day")
	fmt.Fprintf(&b, "## Quarantine changes (%d)\n\n", len(d.QuarantineMoves))
	if len(d.QuarantineMoves) == 0 {
		b.WriteString("none\n\n")
	}
	for _, q := range d.QuarantineMoves {
		fmt.Fprintf(&b, "- %s %s %s: %s -> %s, reason %s %s\n", q.At, q.Item, q.Event, dash(q.From), dash(q.To), dash(q.Reason), q.Fingerprint)
	}
	if len(d.QuarantineMoves) > 0 {
		b.WriteString("\n")
	}
	b.WriteString("## Artifact builds\n\n")
	if len(d.ArtifactBuilds) == 0 {
		b.WriteString("none\n\n")
	}
	for _, a := range d.ArtifactBuilds {
		fmt.Fprintf(&b, "- %s: %d ok, %d failed\n", a.Name, a.OK, a.Failed)
		for _, f := range a.Failures {
			fmt.Fprintf(&b, "  - failed %s\n", f)
		}
	}
	if len(d.ArtifactBuilds) > 0 {
		b.WriteString("\n")
	}
	b.WriteString("## GC\n\n")
	if len(d.GC) == 0 {
		b.WriteString("no gc.completed event that day\n\n")
	}
	for _, g := range d.GC {
		fmt.Fprintf(&b, "- %s: pruned %d passed and %d failed runs, preserved %d unique failures, removed %d orphan dirs, freed %s, %s left\n",
			g.At, g.PrunedSuccessRuns, g.PrunedFailureRuns, g.PreservedUnique, g.OrphanDirs, human(g.BytesFreed), human(g.BytesAfter))
	}
	if len(d.GC) > 0 {
		b.WriteString("\n")
	}
	b.WriteString("## Disk delta\n\n")
	if d.DiskDelta == nil {
		b.WriteString("n/a (no status sample for both the start of this day and of the next)\n")
	} else {
		x := d.DiskDelta
		fmt.Fprintf(&b, "Between status samples %s and %s:\n\n- free space: %s\n- artifact dir: %s\n- labext store: %s\n- database: %s\n",
			x.From, x.To, human(x.FreeBytes), human(x.ArtifactBytes), human(x.LabextBytes), human(x.DBBytes))
	}
	return b.String()
}

// Markdown renders STATUS.md. Line 1 is the top line the liveness contract reads.
func (st *Status) Markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n\n# labexp status\n\nGenerated %s.\n\n## Daemon\n\n", st.TopLine, st.GeneratedAt)
	if st.Daemon.AgeSeconds < 0 {
		b.WriteString("- last activity: none found\n")
	} else {
		fmt.Fprintf(&b, "- last activity: %s (%ds ago, via %s)\n", st.Daemon.LastActivity, st.Daemon.AgeSeconds, st.Daemon.Source)
	}
	fmt.Fprintf(&b, "- systemctl --user is-active labexp-daemon: %s\n", st.Daemon.Systemd)
	if st.Rotation.Present {
		fmt.Fprintf(&b, "- rotation cycle: %d\n", st.Rotation.Cycle)
	} else {
		b.WriteString("- rotation cycle: n/a (no rotation data)\n")
	}
	b.WriteString("\n## Queue depth\n\n")
	for _, k := range []string{"queued", "leased", "running", "done", "canceled"} {
		fmt.Fprintf(&b, "- %s: %d\n", k, st.Queue[k])
	}
	b.WriteString("\n## Runs, last 1h\n\n")
	tableRuns(&b, st.Runs1h)
	b.WriteString("## Runs, last 24h\n\n")
	tableRuns(&b, st.Runs24h)
	fmt.Fprintf(&b, "## Quarantined items (%d)\n\n", len(st.Quarantined))
	if len(st.Quarantined) == 0 {
		b.WriteString("none\n\n")
	} else {
		b.WriteString("| item | state | reason | fingerprint | since | next probation |\n| --- | --- | --- | --- | --- | --- |\n")
		for _, q := range st.Quarantined {
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s |\n", q.Item, q.State, dash(q.Reason), dash(q.Fingerprint), dash(q.QuarantinedAt), dash(q.ProbationDueAt))
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "## New fingerprints, last 24h (%d)\n\n", len(st.NewFingerprints))
	tableFingerprints(&b, st.NewFingerprints, "24h")
	b.WriteString("## Artifact store\n\n")
	switch {
	case st.ArtifactStore == "absent":
		b.WriteString("no labext store yet\n\n")
	case len(st.Artifacts) == 0:
		b.WriteString("store present, no artifacts\n\n")
	default:
		b.WriteString("| artifact | current commit | build age | newest attempted | last build failure |\n| --- | --- | --- | --- | --- |\n")
		for _, a := range st.Artifacts {
			age := "no current build"
			if a.BuildAgeSec >= 0 {
				age = (time.Duration(a.BuildAgeSec) * time.Second).Round(time.Second).String()
			}
			fail := "none"
			if a.LastFailure != "" {
				fail = short(a.LastFailure) + " at " + a.LastFailureAt
				if a.LastFailureErr != "" {
					fail += ": " + a.LastFailureErr
				}
			}
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n", a.Name, dash(short(a.CurrentCommit)), age, dash(short(a.NewestCommit)), fail)
		}
		b.WriteString("\n")
	}
	x := st.Disk
	b.WriteString("## Disk\n\n")
	if x.FreeBytes >= 0 {
		fmt.Fprintf(&b, "- free on data filesystem: %s (floor %s)\n", human(x.FreeBytes), human(x.FloorBytes))
	} else {
		b.WriteString("- free on data filesystem: unknown\n")
	}
	fmt.Fprintf(&b, "- artifact dir: %s\n- labext store: %s\n- database: %s\n- growth since first sample today (%s): %s\n",
		human(x.ArtifactBytes), human(x.LabextBytes), human(x.DBBytes), dash(x.GrowthSince), human(x.GrowthBytes))
	return b.String()
}
