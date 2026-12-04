// Package store implements durable SQLite persistence for labexp using the
// pure-Go modernc.org/sqlite driver (CGO_ENABLED=0 compatible).
//
// Production SQLite discipline:
//   - Dedicated single-writer pool (SetMaxOpenConns(1), _txlock=immediate) and
//     bounded reader pool (_txlock=deferred).
//   - Pragmas on every connection: journal_mode=WAL (verified), foreign_keys=ON,
//     busy_timeout=5000, synchronous=NORMAL, temp_store=MEMORY.
//   - Restricted permissions: 0700 directory, 0600 database files.
//   - Graceful Close runs PRAGMA wal_checkpoint(PASSIVE) and PRAGMA optimize.
//   - Every mutating operation atomically appends an immutable audit record to
//     events.
//   - Ad-hoc SQL queries execute on a locked-down read-only connection
//     (mode=ro, PRAGMA query_only=ON, ATTACH disabled, deny-by-default authorizer).
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	sqlite "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// BusyTimeoutMS is the SQLite busy_timeout configured on every connection.
const BusyTimeoutMS = 5000

// DefaultActor is recorded in events when no actor is set on the context.
const DefaultActor = "system"

// Sentinel errors returned by Store methods.
var (
	ErrNotFound      = errors.New("not found")
	ErrBusy          = errors.New("database busy")
	ErrAlreadyExists = errors.New("already exists")
	ErrLeaseConflict = errors.New("lease conflict")
	ErrInvalidState  = errors.New("invalid state")
	ErrWriteRefused  = errors.New("query refused: only a single read-only statement is allowed")
)

type actorContextKey struct{}

// WithActor attaches an actor identifier to ctx for event attribution.
func WithActor(ctx context.Context, actor string) context.Context {
	return context.WithValue(ctx, actorContextKey{}, actor)
}

func actorFromContext(ctx context.Context) string {
	if ctx != nil {
		if raw, ok := ctx.Value(actorContextKey{}).(string); ok {
			if cleaned, err := domain.CleanLine("actor", raw, domain.MaxActorLen); err == nil && cleaned != "" {
				return cleaned
			}
		}
	}
	return DefaultActor
}

// Store provides transactional SQLite persistence for labexp.
type Store struct {
	path  string
	write *sql.DB
	read  *sql.DB

	clockMu sync.RWMutex
	clock   func() time.Time
}

func checkDBPath(path string) error {
	if path == "" || strings.ContainsAny(path, "?#\x00") || strings.HasPrefix(path, "file:") {
		return fmt.Errorf("%w: database path %q must be a plain file path without '?', '#' or NUL", domain.ErrInvalid, path)
	}
	return nil
}

func basePragmaParams() string {
	return fmt.Sprintf(
		"_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)&_pragma=busy_timeout(%d)&_pragma=synchronous(NORMAL)&_pragma=temp_store(MEMORY)",
		BusyTimeoutMS,
	)
}

func writeDSN(path string) string {
	return fmt.Sprintf("%s?%s&_txlock=immediate", path, basePragmaParams())
}

func readDSN(path string) string {
	return fmt.Sprintf("%s?%s&_txlock=deferred", path, basePragmaParams())
}

// Open opens (or creates) the SQLite database at dbPath, creates parent
// directories with 0700 permissions, enforces 0600 file permissions, configures
// and verifies WAL/FK/sync/temp_store/busy_timeout pragmas, and applies pending
// migrations idempotently.
func Open(ctx context.Context, dbPath string) (*Store, error) {
	if err := checkDBPath(dbPath); err != nil {
		return nil, err
	}
	dir := filepath.Dir(dbPath)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("create database directory: %w", err)
		}
	}

	w, err := sql.Open("sqlite", writeDSN(dbPath))
	if err != nil {
		return nil, fmt.Errorf("open write sqlite pool: %w", err)
	}
	w.SetMaxOpenConns(1)

	r, err := sql.Open("sqlite", readDSN(dbPath))
	if err != nil {
		_ = w.Close()
		return nil, fmt.Errorf("open read sqlite pool: %w", err)
	}
	r.SetMaxOpenConns(4)

	s := &Store{
		path:  dbPath,
		write: w,
		read:  r,
		clock: func() time.Time { return time.Now().UTC() },
	}

	if err := s.verifyPragmas(ctx); err != nil {
		_ = s.Close()
		return nil, err
	}
	if err := s.migrate(ctx); err != nil {
		_ = s.Close()
		return nil, err
	}
	if err := restrictDBPermissions(dbPath); err != nil {
		_ = s.Close()
		return nil, err
	}
	return s, nil
}

func restrictDBPermissions(dbPath string) error {
	for _, p := range []string{dbPath, dbPath + "-wal", dbPath + "-shm"} {
		if _, err := os.Stat(p); err == nil {
			if err := os.Chmod(p, 0o600); err != nil {
				return fmt.Errorf("chmod %s: %w", p, err)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("stat %s: %w", p, err)
		}
	}
	return nil
}

func (s *Store) verifyPragmas(ctx context.Context) error {
	var mode string
	if err := s.write.QueryRowContext(ctx, `PRAGMA journal_mode = WAL`).Scan(&mode); err != nil {
		return fmt.Errorf("enable WAL mode: %w", err)
	}
	if !strings.EqualFold(mode, "wal") {
		return fmt.Errorf("failed to enable WAL mode: got journal_mode=%q", mode)
	}
	for _, stmt := range []string{
		`PRAGMA foreign_keys = ON`,
		fmt.Sprintf(`PRAGMA busy_timeout = %d`, BusyTimeoutMS),
		`PRAGMA synchronous = NORMAL`,
		`PRAGMA temp_store = MEMORY`,
	} {
		if _, err := s.write.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("apply pragma %q: %w", stmt, err)
		}
	}
	var fk int
	if err := s.write.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&fk); err != nil {
		return fmt.Errorf("verify foreign_keys: %w", err)
	}
	if fk != 1 {
		return fmt.Errorf("foreign_keys pragma did not take effect: got %d", fk)
	}
	if err := s.read.PingContext(ctx); err != nil {
		return fmt.Errorf("ping read sqlite pool: %w", err)
	}
	return nil
}

// Close runs PRAGMA wal_checkpoint(PASSIVE) and PRAGMA optimize on the writer
// connection before closing both pools.
func (s *Store) Close() error {
	var errs []error
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if s.write != nil {
		if _, err := s.write.ExecContext(ctx, `PRAGMA wal_checkpoint(PASSIVE)`); err != nil {
			errs = append(errs, fmt.Errorf("wal_checkpoint: %w", err))
		}
		if _, err := s.write.ExecContext(ctx, `PRAGMA optimize`); err != nil {
			errs = append(errs, fmt.Errorf("pragma optimize: %w", err))
		}
		errs = append(errs, s.write.Close())
	}
	if s.read != nil {
		errs = append(errs, s.read.Close())
	}
	return errors.Join(errs...)
}

// Path returns the filesystem path of the SQLite database file.
func (s *Store) Path() string { return s.path }

// SetClock overrides the clock used for timestamps (intended for deterministic
// tests). Passing nil resets to time.Now().UTC().
func (s *Store) SetClock(fn func() time.Time) {
	s.clockMu.Lock()
	defer s.clockMu.Unlock()
	if fn == nil {
		s.clock = func() time.Time { return time.Now().UTC() }
		return
	}
	s.clock = fn
}

func (s *Store) now() time.Time {
	s.clockMu.RLock()
	fn := s.clock
	s.clockMu.RUnlock()
	t := fn().UTC()
	domain.Assert(!t.IsZero(), "store clock returned zero time")
	return t
}

// SchemaVersion returns the highest applied migration version.
func (s *Store) SchemaVersion(ctx context.Context) (int, error) {
	var v int
	err := s.read.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&v)
	return v, err
}

func (s *Store) migrate(ctx context.Context) error {
	tx, err := s.write.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin migration tx: %w", err)
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version    INTEGER PRIMARY KEY,
		applied_at TEXT NOT NULL
	)`); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}

	var have int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&have); err != nil {
		return fmt.Errorf("read schema_migrations: %w", err)
	}
	if have > len(migrations) {
		return fmt.Errorf("database schema version %d is newer than supported version %d", have, len(migrations))
	}

	for v := have + 1; v <= len(migrations); v++ {
		for _, stmt := range migrations[v-1] {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("apply migration v%d: %w", v, err)
			}
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO schema_migrations(version, applied_at) VALUES (?, ?)`,
			v, domain.FormatTime(s.now()),
		); err != nil {
			return fmt.Errorf("record migration v%d: %w", v, err)
		}
	}
	return wrapBusy(tx.Commit())
}

func (s *Store) withWriteTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := s.write.BeginTx(ctx, nil)
	if err != nil {
		return wrapBusy(err)
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return wrapBusy(tx.Commit())
}

func (s *Store) withReadTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := s.read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return wrapBusy(err)
	}
	defer tx.Rollback()
	return fn(tx)
}

func (s *Store) appendEventTx(ctx context.Context, tx *sql.Tx, entityType string, entityID *int64, eventType string, payload map[string]any) (int64, error) {
	domain.Assert(entityType != "" && eventType != "", "event entity_type and event_type required")
	actor := actorFromContext(ctx)
	ts := s.now()
	raw := domain.EncodePayload(payload)
	var eid any
	if entityID != nil {
		domain.Assert(*entityID > 0, "event entity_id must be positive when set")
		eid = *entityID
	}
	res, err := tx.ExecContext(ctx,
		`INSERT INTO events(ts, actor, entity_type, entity_id, event_type, payload_json) VALUES (?, ?, ?, ?, ?, ?)`,
		domain.FormatTime(ts), actor, entityType, eid, eventType, string(raw),
	)
	if err != nil {
		return 0, fmt.Errorf("append event %s: %w", eventType, err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	domain.Assert(id > 0, "appended event id must be > 0")
	return id, nil
}

func wrapBusy(err error) error {
	if err == nil {
		return nil
	}
	var se *sqlite.Error
	if errors.As(err, &se) && (se.Code()&0xff == sqlite3.SQLITE_BUSY || se.Code()&0xff == sqlite3.SQLITE_LOCKED) {
		return fmt.Errorf("%w for more than %dms: %w", ErrBusy, BusyTimeoutMS, err)
	}
	return err
}

func isUniqueErr(err error) bool {
	var se *sqlite.Error
	return errors.As(err, &se) && (se.Code() == sqlite3.SQLITE_CONSTRAINT_UNIQUE || se.Code() == sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY)
}

func isForeignKeyErr(err error) bool {
	var se *sqlite.Error
	return errors.As(err, &se) && se.Code() == sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY
}

func corrupt(entity string, err error) error {
	return fmt.Errorf("corrupt %s row in database: %w", entity, err)
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func intToBool(v int) bool {
	return v != 0
}

func normalizeJSONObject(raw json.RawMessage) string {
	if len(raw) == 0 {
		return `{}`
	}
	return string(raw)
}

func nullInt64(v *int64) any {
	if v == nil {
		return nil
	}
	return *v
}

// nullPositive stores 0 (and below) as NULL.
func nullPositive(v int64) any {
	if v <= 0 {
		return nil
	}
	return v
}

func nullInt(v *int) any {
	if v == nil {
		return nil
	}
	return *v
}

func nullBool(b *bool) any {
	if b == nil {
		return nil
	}
	return boolToInt(*b)
}

func nullString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullTime(t *time.Time) any {
	if t == nil {
		return nil
	}
	return domain.FormatTime(*t)
}

func scanOptionalTime(ns sql.NullString) (*time.Time, error) {
	if !ns.Valid || ns.String == "" {
		return nil, nil
	}
	t, err := domain.ParseTime(ns.String)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func scanOptionalInt64(ni sql.NullInt64) *int64 {
	if !ni.Valid {
		return nil
	}
	v := ni.Int64
	return &v
}

func scanOptionalInt(ni sql.NullInt64) *int {
	if !ni.Valid {
		return nil
	}
	v := int(ni.Int64)
	return &v
}
