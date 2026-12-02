package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nickstrad/lab-tools/sstate/internal/coord"
	"github.com/nickstrad/lab-tools/sstate/internal/coordtest"
	"github.com/nickstrad/lab-tools/sstate/internal/domain"
)

var ctx = context.Background()

func newStore(t testing.TB) (*Store, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "coord")
	s, err := Init(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, dir
}

func TestInitOpenAndMigrations(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a", "b")
	if _, err := Open(ctx, dir); !errors.Is(err, ErrNotInitialized) {
		t.Fatal("open before init", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("Open must not create the directory")
	}
	s, err := Init(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	v, err := s.SchemaVersion(ctx)
	if err != nil || v != SchemaLatest() || v < 1 {
		t.Fatal(v, err)
	}
	var mode string
	if err := s.read.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil || mode != "wal" {
		t.Fatal("journal mode", mode, err)
	}
	var fk, busy int
	s.read.QueryRow(`PRAGMA foreign_keys`).Scan(&fk)
	s.write.QueryRow(`PRAGMA busy_timeout`).Scan(&busy)
	if fk != 1 || busy != int(BusyTimeout.Milliseconds()) {
		t.Fatal("pragmas", fk, busy)
	}
	s.Close()
	// Idempotent init and open.
	for i := 0; i < 2; i++ {
		s, err = Init(ctx, dir)
		if err != nil {
			t.Fatal(err)
		}
		s.Close()
	}
	s, err = Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	var n int
	s.read.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&n)
	if n != SchemaLatest() {
		t.Fatal("migrations applied twice", n)
	}
	// A newer schema is refused.
	if _, err := s.write.Exec(`INSERT INTO schema_migrations(version, applied_at) VALUES (999, 'x')`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if _, err := Open(ctx, dir); err == nil || !strings.Contains(err.Error(), "newer") {
		t.Fatal("newer schema accepted", err)
	}
	if _, err := Init(ctx, filepath.Join(t.TempDir(), "bad?x")); !errors.Is(err, domain.ErrInvalid) {
		t.Fatal("path with ? accepted", err)
	}
}

func seed(t testing.TB, s coord.Store) (*coord.Service, *coordtest.Clock) {
	t.Helper()
	clock := coordtest.NewClock(time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC))
	svc := coord.New(s, clock)
	a := domain.MustActor("opus")
	if _, err := svc.CreatePlan(ctx, a, domain.MustSlug("p"), "Plan", ""); err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{"c1", "c2"} {
		if _, err := svc.AddChunk(ctx, a, domain.MustSlug("p"), coord.ChunkSpec{Slug: domain.MustSlug(c)}); err != nil {
			t.Fatal(err)
		}
	}
	return svc, clock
}

func TestSchemaInvariants(t *testing.T) {
	s, _ := newStore(t)
	svc, _ := seed(t, s)
	if _, err := svc.Claim(ctx, coord.ClaimRequest{Actor: domain.MustActor("opus"), Plan: domain.MustSlug("p"), Chunk: domain.MustSlug("c1"), TTL: time.Minute}); err != nil {
		t.Fatal(err)
	}
	for name, q := range map[string]string{
		"event update":           `UPDATE events SET actor = 'x'`,
		"event delete":           `DELETE FROM events`,
		"second unreleased":      `INSERT INTO leases(chunk_id, holder, acquired_at, heartbeat_at, expires_at) VALUES (1,'astra','a','a','b')`,
		"lease delete":           `DELETE FROM leases`,
		"bad status":             `UPDATE chunks SET status = 'nope'`,
		"self dep":               `INSERT INTO chunk_deps VALUES (1, 1)`,
		"dangling fk":            `INSERT INTO chunk_deps VALUES (1, 999)`,
		"payload not object":     `INSERT INTO events(ts, actor, plan_id, type, payload) VALUES ('t','a',1,'note','[]')`,
		"reason without release": `UPDATE leases SET release_reason = 'released'`,
	} {
		if _, err := s.write.Exec(q); err == nil {
			t.Errorf("%s: schema accepted %q", name, q)
		}
	}
	// Released leases are immutable; a new unreleased lease is then allowed.
	if _, err := s.write.Exec(`UPDATE leases SET released_at = 'x', release_reason = 'released'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.write.Exec(`UPDATE leases SET holder = 'z'`); err == nil {
		t.Fatal("released lease modified")
	}
	if _, err := s.write.Exec(`INSERT INTO leases(chunk_id, holder, acquired_at, heartbeat_at, expires_at) VALUES (1,'astra','a','a','b')`); err != nil {
		t.Fatal("unreleased lease after release:", err)
	}
}

func TestStoreRoundTripAndErrors(t *testing.T) {
	s, _ := newStore(t)
	svc, _ := seed(t, s)
	if _, err := svc.CreatePlan(ctx, domain.MustActor("x"), domain.MustSlug("p"), "", ""); !errors.Is(err, coord.ErrExists) {
		t.Fatal(err)
	}
	if _, err := svc.AddChunk(ctx, domain.MustActor("x"), domain.MustSlug("p"), coord.ChunkSpec{Slug: domain.MustSlug("c1")}); !errors.Is(err, coord.ErrExists) {
		t.Fatal(err)
	}
	if _, err := svc.Board(ctx, domain.MustSlug("zz")); !errors.Is(err, coord.ErrNotFound) {
		t.Fatal(err)
	}
	side := "astra"
	v, err := svc.AddChunk(ctx, domain.MustActor("x"), domain.MustSlug("p"), coord.ChunkSpec{Slug: domain.MustSlug("c3"), Title: "Three", Detail: "multi\nline", OwnerSide: &side,
		DependsOn: []domain.Slug{domain.MustSlug("c2"), domain.MustSlug("c1")}})
	if err != nil {
		t.Fatal(err)
	}
	d, err := svc.ShowChunk(ctx, domain.MustSlug("p"), domain.MustSlug("c3"), 0)
	if err != nil || d.Chunk.Detail != "multi\nline" || *d.Chunk.OwnerSide != "astra" || fmt.Sprint(d.DependsOn) != "[c1 c2]" || d.Chunk.ID != v.Chunk.ID {
		t.Fatalf("%+v %v", d, err)
	}
	// View cannot write.
	err = s.View(ctx, func(tx coord.Tx) error {
		_, err := tx.InsertPlan(domain.Plan{Slug: domain.MustSlug("v"), Title: "v", CreatedAt: time.Now()})
		return err
	})
	if !errors.Is(err, errReadOnly) {
		t.Fatal(err)
	}
	// A corrupted row is reported, not passed through.
	if _, err := s.write.Exec(`UPDATE chunks SET slug = 'BAD SLUG' WHERE slug = 'c3'`); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Board(ctx, domain.MustSlug("p")); err == nil || !strings.Contains(err.Error(), "invalid chunk row") {
		t.Fatal("corrupt row accepted", err)
	}
}

// Property: the same random op sequences as the fake-store property test,
// run against the real SQLite store.
func TestLeasePropertiesSQLite(t *testing.T) {
	seeds, ops := 25, 150
	if testing.Short() {
		seeds = 5
	}
	for seed := int64(1); seed <= int64(seeds); seed++ {
		s, _ := newStore(t)
		h, err := coordtest.NewHarness(ctx, s, 2+int(seed%6), 1+int(seed%4))
		if err != nil {
			t.Fatal(err)
		}
		r := rand.New(rand.NewSource(seed))
		if err := h.Run(ctx, coordtest.RandomOps(r, ops, len(h.Actors), len(h.Chunks))); err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		s.Close()
	}
}

// Concurrency (a): N goroutines, each with its own Store (own connections),
// race to claim the same chunk.
func TestConcurrentClaimsSeparateConnections(t *testing.T) {
	s, dir := newStore(t)
	seed(t, s)
	const n = 16
	stores := make([]*Store, n)
	for i := range stores {
		var err error
		if stores[i], err = Open(ctx, dir); err != nil {
			t.Fatal(err)
		}
		defer stores[i].Close()
	}
	start := make(chan struct{})
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			svc := coord.New(stores[i], coord.SystemClock{})
			<-start
			_, errs[i] = svc.Claim(ctx, coord.ClaimRequest{Actor: domain.MustActor(fmt.Sprintf("agent-%d", i)), Plan: domain.MustSlug("p"), Chunk: domain.MustSlug("c1"), TTL: time.Minute})
		}(i)
	}
	close(start)
	wg.Wait()
	wins := 0
	for i, err := range errs {
		var held *coord.LeaseHeldError
		switch {
		case err == nil:
			wins++
		case errors.As(err, &held):
		default:
			t.Fatalf("claimer %d: unexpected error %v", i, err)
		}
	}
	var acquired, unreleased int
	s.read.QueryRow(`SELECT COUNT(*) FROM events WHERE type = 'lease-acquired'`).Scan(&acquired)
	s.read.QueryRow(`SELECT COUNT(*) FROM leases WHERE released_at IS NULL`).Scan(&unreleased)
	if wins != 1 || acquired != 1 || unreleased != 1 {
		t.Fatalf("wins=%d acquired=%d unreleased=%d", wins, acquired, unreleased)
	}
}

func dbFingerprint(t testing.TB, s *Store) string {
	t.Helper()
	var b strings.Builder
	for _, tbl := range []string{"plans", "chunks", "chunk_deps", "leases", "events", "schema_migrations"} {
		var n int
		if err := s.read.QueryRow(`SELECT COUNT(*) FROM ` + tbl).Scan(&n); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&b, "%s=%d ", tbl, n)
	}
	var maxID sql.NullInt64
	var schema string
	s.read.QueryRow(`SELECT MAX(id) FROM events`).Scan(&maxID)
	s.read.QueryRow(`SELECT group_concat(sql, ';') FROM sqlite_master`).Scan(&schema)
	var uv int
	s.read.QueryRow(`PRAGMA user_version`).Scan(&uv)
	var status string
	s.read.QueryRow(`SELECT group_concat(status) FROM chunks`).Scan(&status)
	fmt.Fprintf(&b, "maxevent=%d uv=%d status=%s schema=%d", maxID.Int64, uv, status, len(schema))
	return b.String()
}

func TestQueryReadsAndRefusesWrites(t *testing.T) {
	s, dir := newStore(t)
	seed(t, s)
	before := dbFingerprint(t, s)
	res, err := Query(ctx, dir, "-- answers: chunk count\n-- db: test\nSELECT slug, status, NULL AS n, 1.5 AS f FROM chunks ORDER BY id;\n", 10, time.Second)
	if err != nil || len(res.Rows) != 2 || fmt.Sprint(res.Columns) != "[slug status n f]" || res.Rows[0][0] != "c1" || res.Rows[0][2] != nil || res.Rows[0][3] != 1.5 {
		t.Fatalf("%+v %v", res, err)
	}
	if res, err := Query(ctx, dir, "SELECT id FROM events", 2, time.Second); err != nil || len(res.Rows) != 2 || !res.Truncated {
		t.Fatal("limit", res, err)
	}
	for _, q := range []string{"PRAGMA table_info(chunks)", "WITH x AS (SELECT 1) SELECT * FROM x", "VALUES (1)", "EXPLAIN SELECT 1", "select ';' as semi; -- trailing", "/* c */ SELECT 1 /* ; */"} {
		if _, err := Query(ctx, dir, q, 10, time.Second); err != nil {
			t.Errorf("%q: %v", q, err)
		}
	}
	writes := []string{
		"INSERT INTO plans(slug,title,created_at) VALUES ('x','x','x')",
		"UPDATE chunks SET status='done'",
		"DELETE FROM chunks",
		"DROP TABLE events",
		"CREATE TABLE x(a)",
		"CREATE TEMP TABLE x(a)",
		"ALTER TABLE plans ADD COLUMN z",
		"ATTACH DATABASE '" + filepath.Join(t.TempDir(), "x.db") + "' AS x",
		"DETACH DATABASE main",
		"PRAGMA user_version = 7",
		"PRAGMA journal_mode = DELETE",
		"PRAGMA query_only = OFF",
		"PRAGMA wal_checkpoint(TRUNCATE)",
		"VACUUM",
		"REINDEX",
		"ANALYZE",
		"BEGIN",
		"REPLACE INTO plans(slug,title,created_at) VALUES ('x','x','x')",
		"SELECT 1; DELETE FROM chunks",
		"SELECT 1; SELECT 2",
		// These pass the statement-prefix check and must be stopped by the
		// read-only connection itself.
		"WITH x AS (SELECT 1) INSERT INTO plans(slug,title,created_at) SELECT 'z','z','z' FROM x",
		"WITH x AS (SELECT 1) UPDATE chunks SET status = 'done'",
		"WITH x AS (SELECT 1) DELETE FROM chunks",
		"'unterminated",
	}
	for _, q := range writes {
		_, err := Query(ctx, dir, q, 10, time.Second)
		if err == nil {
			t.Errorf("write accepted: %q", q)
			continue
		}
		if strings.HasPrefix(q, "WITH") && !errors.Is(err, ErrWriteRefused) {
			t.Errorf("%q: want ErrWriteRefused from the read-only connection, got %v", q, err)
		}
	}
	if after := dbFingerprint(t, s); after != before {
		t.Fatalf("database changed:\n%s\n%s", before, after)
	}
	if _, err := Query(ctx, t.TempDir(), "SELECT 1", 1, time.Second); !errors.Is(err, ErrNotInitialized) {
		t.Fatal(err)
	}
	// The read-only connection rejects writes even without the prefix check.
	dsn, _ := readOnlyDSN(filepath.Join(dir, DBName))
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`DELETE FROM chunks`); err == nil {
		t.Fatal("read-only DSN allowed a write")
	}
}

func TestQueryTimeout(t *testing.T) {
	_, dir := newStore(t)
	_, err := Query(ctx, dir, "WITH RECURSIVE r(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM r) SELECT count(*) FROM r", 1, 50*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "time") && !strings.Contains(err.Error(), "interrupt") {
		t.Fatal("infinite query not stopped", err)
	}
}

func TestPrepareQuery(t *testing.T) {
	for in, want := range map[string]string{
		"SELECT 1;":                     "SELECT 1",
		"-- h\n-- h2\nselect 1 ; ;\n":   "-- h\n-- h2\nselect 1",
		"select 'a;b'":                  "select 'a;b'",
		"select \"x;\" from [t;]":       "select \"x;\" from [t;]",
		"select 1 -- c; delete":         "select 1 -- c; delete",
		"pragma main.table_info(plans)": "pragma main.table_info(plans)",
	} {
		got, err := PrepareQuery(in)
		if err != nil || got != want {
			t.Errorf("PrepareQuery(%q) = %q, %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "  ;", "-- only comment", "select 1; select 2", "/* x", "select 'x", "pragma foo", "drop table x", "\xff"} {
		if _, err := PrepareQuery(bad); err == nil {
			t.Errorf("PrepareQuery(%q) accepted", bad)
		}
	}
}

// FuzzQuery: arbitrary SQL never panics and never changes the database.
func FuzzQuery(f *testing.F) {
	for _, s := range []string{"SELECT 1", "DELETE FROM events", "WITH x AS (SELECT 1) DELETE FROM chunks", "PRAGMA user_version=1",
		"select 1; drop table plans", "ATTACH 'x' AS y", "'", "/*", "--", "CREATE TEMP TABLE t(a)", "SELECT * FROM events"} {
		f.Add(s)
	}
	s, dir := newStore(f)
	seed(f, s)
	before := dbFingerprint(f, s)
	f.Fuzz(func(t *testing.T, q string) {
		_, _ = Query(ctx, dir, q, 5, 200*time.Millisecond)
		if after := dbFingerprint(t, s); after != before {
			t.Fatalf("query %q changed the database:\n%s\n%s", q, before, after)
		}
	})
}
