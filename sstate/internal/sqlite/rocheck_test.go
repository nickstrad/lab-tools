package sqlite

import (
	"database/sql"
	"path/filepath"
	"testing"
)

// The read-only connection (mode=ro + query_only + ATTACH limit 0 +
// authorizer) must refuse every write form by itself, independent of
// PrepareQuery's statement check.
func TestReadOnlyConnectionAloneRefusesWrites(t *testing.T) {
	s, dir := newStore(t)
	seed(t, s)
	before := dbFingerprint(t, s)
	dsn, _ := readOnlyDSN(filepath.Join(dir, DBName))
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `PRAGMA query_only = ON`); err != nil {
		t.Fatal(err)
	}
	if err := lockDown(conn); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `SELECT count(*) FROM events`); err != nil {
		t.Fatal("reads must still work:", err)
	}
	for _, q := range []string{
		"INSERT INTO plans(slug,title,created_at) VALUES ('x','x','x')",
		"UPDATE chunks SET status='done'",
		"DELETE FROM chunks",
		"DROP TABLE events",
		"CREATE TABLE x(a)",
		"CREATE TEMP TABLE x(a)",
		"ALTER TABLE plans ADD COLUMN z",
		"ATTACH DATABASE '" + filepath.Join(t.TempDir(), "x.db") + "' AS x",
		"PRAGMA user_version = 7",
		"VACUUM",
		"DETACH DATABASE main",
		"PRAGMA journal_mode = DELETE",
		"PRAGMA query_only = OFF",
		"PRAGMA wal_checkpoint(TRUNCATE)",
		"SELECT load_extension('x')",
		"ANALYZE",
		"REINDEX",
		"CREATE TEMP VIEW v AS SELECT 1",
		"SAVEPOINT s",
		"REPLACE INTO plans(slug,title,created_at) VALUES ('x','x','x')",
		"WITH x AS (SELECT 1) INSERT INTO plans(slug,title,created_at) SELECT 'z','z','z' FROM x",
	} {
		if _, err := conn.ExecContext(ctx, q); err == nil {
			t.Errorf("read-only connection accepted %q", q)
		}
	}
	if after := dbFingerprint(t, s); after != before {
		t.Fatalf("database changed:\n%s\n%s", before, after)
	}
}
