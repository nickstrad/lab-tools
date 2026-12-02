// Package sqlite implements coord.Store on a SQLite database file using the
// pure-Go modernc.org/sqlite driver (no cgo). Every connection runs with
// WAL journaling, a busy timeout and foreign keys on; write transactions
// begin IMMEDIATE so concurrent claimers queue on the write lock instead of
// failing on a read-to-write upgrade. The schema enforces at most one
// unreleased lease per chunk and append-only events.
package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nickstrad/lab-tools/sstate/internal/coord"
	"github.com/nickstrad/lab-tools/sstate/internal/domain"
	sqlite "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// DBName is the database file inside a coordination directory.
const DBName = "state.db"

// BusyTimeout bounds how long a connection waits for another writer.
const BusyTimeout = 10 * time.Second

// ErrNotInitialized means the directory has no database yet.
var ErrNotInitialized = errors.New("no sstate database here; run `sstate init` first")

// Store is a coord.Store backed by one SQLite file.
type Store struct {
	path  string
	write *sql.DB // _txlock=immediate
	read  *sql.DB // deferred transactions for consistent snapshots
}

func dsn(path, txlock string) string {
	return fmt.Sprintf("%s?_busy_timeout=%d&_journal_mode=WAL&_foreign_keys=1&_txlock=%s", path, BusyTimeout.Milliseconds(), txlock)
}

func checkPath(path string) error {
	if path == "" || strings.ContainsAny(path, "?#\x00") || strings.HasPrefix(path, "file:") {
		return fmt.Errorf("%w: database path %q must not contain '?', '#' or NUL", domain.ErrInvalid, path)
	}
	return nil
}

// Init creates dir (and parents) and the database, and migrates the schema.
// It is idempotent.
func Init(ctx context.Context, dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o775); err != nil {
		return nil, fmt.Errorf("create coordination directory: %w", err)
	}
	return open(ctx, filepath.Join(dir, DBName))
}

// Open opens an existing database in dir and applies pending migrations.
func Open(ctx context.Context, dir string) (*Store, error) {
	path := filepath.Join(dir, DBName)
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%s: %w", dir, ErrNotInitialized)
	} else if err != nil {
		return nil, err
	}
	return open(ctx, path)
}

func open(ctx context.Context, path string) (*Store, error) {
	if err := checkPath(path); err != nil {
		return nil, err
	}
	w, err := sql.Open("sqlite", dsn(path, "immediate"))
	if err != nil {
		return nil, err
	}
	w.SetMaxOpenConns(1)
	r, err := sql.Open("sqlite", dsn(path, "deferred"))
	if err != nil {
		w.Close()
		return nil, err
	}
	r.SetMaxOpenConns(4)
	s := &Store{path: path, write: w, read: r}
	if err := s.migrate(ctx); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Path() string { return s.path }

func (s *Store) Close() error {
	return errors.Join(s.write.Close(), s.read.Close())
}

// SchemaVersion returns the applied schema version.
func (s *Store) SchemaVersion(ctx context.Context) (int, error) {
	var v int
	err := s.read.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&v)
	return v, err
}

func (s *Store) migrate(ctx context.Context) error {
	tx, err := s.write.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY, applied_at TEXT NOT NULL)`); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	var have int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&have); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	if have > len(migrations) {
		return fmt.Errorf("database schema version %d is newer than this sstate (%d); upgrade sstate", have, len(migrations))
	}
	for v := have + 1; v <= len(migrations); v++ {
		for _, stmt := range migrations[v-1] {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("migrate to v%d: %w", v, err)
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations(version, applied_at) VALUES (?, ?)`, v, domain.FormatTime(time.Now())); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SchemaLatest is the newest schema version this binary knows.
func SchemaLatest() int { return len(migrations) }

var migrations = [][]string{
	{ // v1
		`CREATE TABLE plans (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			slug TEXT NOT NULL UNIQUE,
			title TEXT NOT NULL,
			description TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL)`,
		`CREATE TABLE chunks (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			plan_id INTEGER NOT NULL REFERENCES plans(id),
			slug TEXT NOT NULL,
			title TEXT NOT NULL,
			detail TEXT NOT NULL DEFAULT '',
			owner_side TEXT,
			status TEXT NOT NULL CHECK (status IN ('todo','claimed','in-progress','blocked','review','done')),
			blocked_on TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			UNIQUE (plan_id, slug))`,
		`CREATE TABLE chunk_deps (
			chunk_id INTEGER NOT NULL REFERENCES chunks(id),
			depends_on_chunk_id INTEGER NOT NULL REFERENCES chunks(id),
			PRIMARY KEY (chunk_id, depends_on_chunk_id),
			CHECK (chunk_id <> depends_on_chunk_id))`,
		`CREATE TABLE leases (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			chunk_id INTEGER NOT NULL REFERENCES chunks(id),
			holder TEXT NOT NULL,
			scope TEXT NOT NULL DEFAULT '',
			acquired_at TEXT NOT NULL,
			heartbeat_at TEXT NOT NULL,
			expires_at TEXT NOT NULL,
			released_at TEXT,
			release_reason TEXT CHECK (release_reason IN ('released','expired','completed')),
			CHECK ((released_at IS NULL) = (release_reason IS NULL)))`,
		// At most one unreleased lease per chunk. "Live" additionally needs
		// expires_at > now, which an index cannot express; the claim
		// transaction closes an expired lease before inserting a new one.
		`CREATE UNIQUE INDEX leases_one_unreleased ON leases(chunk_id) WHERE released_at IS NULL`,
		`CREATE INDEX leases_chunk ON leases(chunk_id, id)`,
		// Released leases are history: they never change again.
		`CREATE TRIGGER leases_released_immutable BEFORE UPDATE ON leases
			WHEN OLD.released_at IS NOT NULL
			BEGIN SELECT RAISE(ABORT, 'released leases are immutable'); END`,
		`CREATE TRIGGER leases_no_delete BEFORE DELETE ON leases
			BEGIN SELECT RAISE(ABORT, 'leases are never deleted'); END`,
		`CREATE TABLE events (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			ts TEXT NOT NULL,
			actor TEXT NOT NULL,
			plan_id INTEGER NOT NULL REFERENCES plans(id),
			chunk_id INTEGER REFERENCES chunks(id),
			type TEXT NOT NULL,
			payload TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(payload) AND json_type(payload) = 'object'))`,
		`CREATE INDEX events_plan ON events(plan_id, id)`,
		`CREATE INDEX events_chunk ON events(chunk_id, id)`,
		`CREATE TRIGGER events_no_update BEFORE UPDATE ON events
			BEGIN SELECT RAISE(ABORT, 'events are append-only'); END`,
		`CREATE TRIGGER events_no_delete BEFORE DELETE ON events
			BEGIN SELECT RAISE(ABORT, 'events are append-only'); END`,
	},
}

func (s *Store) Update(ctx context.Context, fn func(coord.Tx) error) error {
	return s.run(ctx, s.write, false, fn)
}

func (s *Store) View(ctx context.Context, fn func(coord.Tx) error) error {
	return s.run(ctx, s.read, true, fn)
}

func (s *Store) run(ctx context.Context, db *sql.DB, readOnly bool, fn func(coord.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return wrapBusy(err)
	}
	if err := fn(&sqlTx{ctx: ctx, tx: tx, readOnly: readOnly}); err != nil {
		tx.Rollback()
		return err
	}
	if readOnly {
		return tx.Rollback()
	}
	return wrapBusy(tx.Commit())
}

func wrapBusy(err error) error {
	var se *sqlite.Error
	if errors.As(err, &se) && (se.Code()&0xff == sqlite3.SQLITE_BUSY || se.Code()&0xff == sqlite3.SQLITE_LOCKED) {
		return fmt.Errorf("database busy for more than %s: %w", BusyTimeout, err)
	}
	return err
}

func isUnique(err error) bool {
	var se *sqlite.Error
	return errors.As(err, &se) && (se.Code() == sqlite3.SQLITE_CONSTRAINT_UNIQUE || se.Code() == sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY)
}

type sqlTx struct {
	ctx      context.Context
	tx       *sql.Tx
	readOnly bool
}

var errReadOnly = errors.New("sqlite store: write inside View")

func (t *sqlTx) exec(q string, args ...any) (sql.Result, error) {
	if t.readOnly {
		return nil, errReadOnly
	}
	return t.tx.ExecContext(t.ctx, q, args...)
}

func ft(t time.Time) string { return domain.FormatTime(t) }

func corrupt(what string, err error) error {
	return fmt.Errorf("invalid %s row in database: %w", what, err)
}

// ---- plans

const planCols = `id, slug, title, description, created_at`

func scanPlan(sc interface{ Scan(...any) error }) (domain.Plan, error) {
	var p domain.Plan
	var slug, created string
	if err := sc.Scan(&p.ID, &slug, &p.Title, &p.Description, &created); err != nil {
		return p, err
	}
	var err error
	if p.Slug, err = domain.NewSlug(slug); err != nil {
		return p, corrupt("plan", err)
	}
	if p.CreatedAt, err = domain.ParseTime(created); err != nil {
		return p, corrupt("plan", err)
	}
	if err := p.Validate(); err != nil || p.ID <= 0 {
		return p, corrupt("plan", errors.Join(err, errors.New("id")))
	}
	return p, nil
}

func (t *sqlTx) InsertPlan(p domain.Plan) (domain.Plan, error) {
	if err := p.Validate(); err != nil || p.ID != 0 {
		return p, errors.Join(errors.New("sqlite store: invalid plan"), err)
	}
	r, err := t.exec(`INSERT INTO plans(slug, title, description, created_at) VALUES (?,?,?,?)`, p.Slug.String(), p.Title, p.Description, ft(p.CreatedAt))
	if isUnique(err) {
		return p, coord.ErrExists
	}
	if err != nil {
		return p, err
	}
	p.ID, err = r.LastInsertId()
	return p, err
}

func (t *sqlTx) onePlan(q string, arg any) (domain.Plan, error) {
	p, err := scanPlan(t.tx.QueryRowContext(t.ctx, `SELECT `+planCols+` FROM plans WHERE `+q, arg))
	if errors.Is(err, sql.ErrNoRows) {
		return p, coord.ErrNotFound
	}
	return p, err
}

func (t *sqlTx) PlanBySlug(s domain.Slug) (domain.Plan, error) { return t.onePlan(`slug = ?`, s.String()) }
func (t *sqlTx) PlanByID(id int64) (domain.Plan, error)        { return t.onePlan(`id = ?`, id) }

func (t *sqlTx) Plans() ([]domain.Plan, error) {
	rows, err := t.tx.QueryContext(t.ctx, `SELECT `+planCols+` FROM plans ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Plan{}
	for rows.Next() {
		p, err := scanPlan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ---- chunks

const chunkCols = `id, plan_id, slug, title, detail, owner_side, status, blocked_on, created_at, updated_at`

func scanChunk(sc interface{ Scan(...any) error }) (domain.Chunk, error) {
	var c domain.Chunk
	var slug, status, created, updated string
	var side sql.NullString
	if err := sc.Scan(&c.ID, &c.PlanID, &slug, &c.Title, &c.Detail, &side, &status, &c.BlockedOn, &created, &updated); err != nil {
		return c, err
	}
	var err error
	if c.Slug, err = domain.NewSlug(slug); err != nil {
		return c, corrupt("chunk", err)
	}
	if c.Status, err = domain.ParseStatus(status); err != nil {
		return c, corrupt("chunk", err)
	}
	if side.Valid {
		v := side.String
		c.OwnerSide = &v
	}
	if c.CreatedAt, err = domain.ParseTime(created); err != nil {
		return c, corrupt("chunk", err)
	}
	if c.UpdatedAt, err = domain.ParseTime(updated); err != nil {
		return c, corrupt("chunk", err)
	}
	if err := c.Validate(); err != nil || c.ID <= 0 {
		return c, corrupt("chunk", errors.Join(err, errors.New("id")))
	}
	return c, nil
}

func (t *sqlTx) InsertChunk(c domain.Chunk) (domain.Chunk, error) {
	if err := c.Validate(); err != nil || c.ID != 0 {
		return c, errors.Join(errors.New("sqlite store: invalid chunk"), err)
	}
	var side any
	if c.OwnerSide != nil {
		side = *c.OwnerSide
	}
	r, err := t.exec(`INSERT INTO chunks(plan_id, slug, title, detail, owner_side, status, blocked_on, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?)`, c.PlanID, c.Slug.String(), c.Title, c.Detail, side, string(c.Status), c.BlockedOn, ft(c.CreatedAt), ft(c.UpdatedAt))
	if isUnique(err) {
		return c, coord.ErrExists
	}
	if err != nil {
		return c, err
	}
	c.ID, err = r.LastInsertId()
	return c, err
}

func (t *sqlTx) ChunkBySlug(plan int64, s domain.Slug) (domain.Chunk, error) {
	c, err := scanChunk(t.tx.QueryRowContext(t.ctx, `SELECT `+chunkCols+` FROM chunks WHERE plan_id = ? AND slug = ?`, plan, s.String()))
	if errors.Is(err, sql.ErrNoRows) {
		return c, coord.ErrNotFound
	}
	return c, err
}

func (t *sqlTx) Chunks(plan int64) ([]domain.Chunk, error) {
	rows, err := t.tx.QueryContext(t.ctx, `SELECT `+chunkCols+` FROM chunks WHERE plan_id = ? ORDER BY id`, plan)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Chunk{}
	for rows.Next() {
		c, err := scanChunk(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (t *sqlTx) UpdateChunk(c domain.Chunk) error {
	if err := c.Validate(); err != nil {
		return err
	}
	r, err := t.exec(`UPDATE chunks SET status = ?, blocked_on = ?, updated_at = ? WHERE id = ?`, string(c.Status), c.BlockedOn, ft(c.UpdatedAt), c.ID)
	if err != nil {
		return err
	}
	if n, err := r.RowsAffected(); err != nil || n != 1 {
		return errors.Join(err, coord.ErrNotFound)
	}
	return nil
}

func (t *sqlTx) InsertDep(a, b int64) error {
	_, err := t.exec(`INSERT INTO chunk_deps(chunk_id, depends_on_chunk_id) VALUES (?, ?)`, a, b)
	if isUnique(err) {
		return coord.ErrExists
	}
	return err
}

func (t *sqlTx) Deps(plan int64) (map[int64][]int64, error) {
	rows, err := t.tx.QueryContext(t.ctx, `SELECT d.chunk_id, d.depends_on_chunk_id FROM chunk_deps d
		JOIN chunks c ON c.id = d.chunk_id WHERE c.plan_id = ? ORDER BY d.chunk_id, d.depends_on_chunk_id`, plan)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]int64{}
	for rows.Next() {
		var a, b int64
		if err := rows.Scan(&a, &b); err != nil {
			return nil, err
		}
		out[a] = append(out[a], b)
	}
	return out, rows.Err()
}

// ---- leases

const leaseCols = `l.id, l.chunk_id, l.holder, l.scope, l.acquired_at, l.heartbeat_at, l.expires_at, l.released_at, l.release_reason`

func scanLease(sc interface{ Scan(...any) error }) (domain.Lease, error) {
	var l domain.Lease
	var holder, acq, hb, exp string
	var rel, reason sql.NullString
	if err := sc.Scan(&l.ID, &l.ChunkID, &holder, &l.Scope, &acq, &hb, &exp, &rel, &reason); err != nil {
		return l, err
	}
	var err error
	if l.Holder, err = domain.NewActor(holder); err != nil {
		return l, corrupt("lease", err)
	}
	for _, p := range []struct {
		dst *time.Time
		src string
	}{{&l.AcquiredAt, acq}, {&l.HeartbeatAt, hb}, {&l.ExpiresAt, exp}} {
		if *p.dst, err = domain.ParseTime(p.src); err != nil {
			return l, corrupt("lease", err)
		}
	}
	if rel.Valid {
		t, err := domain.ParseTime(rel.String)
		if err != nil {
			return l, corrupt("lease", err)
		}
		l.ReleasedAt = &t
	}
	l.ReleaseReason = reason.String
	if err := l.Validate(); err != nil || l.ID <= 0 {
		return l, corrupt("lease", errors.Join(err, errors.New("id")))
	}
	return l, nil
}

func (t *sqlTx) UnreleasedLease(chunk int64) (domain.Lease, bool, error) {
	l, err := scanLease(t.tx.QueryRowContext(t.ctx, `SELECT `+leaseCols+` FROM leases l WHERE l.chunk_id = ? AND l.released_at IS NULL`, chunk))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Lease{}, false, nil
	}
	return l, err == nil, err
}

func (t *sqlTx) Leases(plan int64, includeReleased bool) ([]domain.Lease, error) {
	q := `SELECT ` + leaseCols + ` FROM leases l JOIN chunks c ON c.id = l.chunk_id WHERE c.plan_id = ?`
	if !includeReleased {
		q += ` AND l.released_at IS NULL`
	}
	rows, err := t.tx.QueryContext(t.ctx, q+` ORDER BY l.id`, plan)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Lease{}
	for rows.Next() {
		l, err := scanLease(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func nullTime(t *time.Time) any {
	if t == nil {
		return nil
	}
	return ft(*t)
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (t *sqlTx) InsertLease(l domain.Lease) (domain.Lease, error) {
	if err := l.Validate(); err != nil || l.ID != 0 || !l.Unreleased() {
		return l, errors.Join(errors.New("sqlite store: invalid lease"), err)
	}
	r, err := t.exec(`INSERT INTO leases(chunk_id, holder, scope, acquired_at, heartbeat_at, expires_at) VALUES (?,?,?,?,?,?)`,
		l.ChunkID, l.Holder.String(), l.Scope, ft(l.AcquiredAt), ft(l.HeartbeatAt), ft(l.ExpiresAt))
	if isUnique(err) {
		return l, coord.ErrExists
	}
	if err != nil {
		return l, err
	}
	l.ID, err = r.LastInsertId()
	return l, err
}

func (t *sqlTx) UpdateLease(l domain.Lease) error {
	if err := l.Validate(); err != nil {
		return err
	}
	// Only an unreleased lease may change, and never its identity fields.
	r, err := t.exec(`UPDATE leases SET heartbeat_at = ?, expires_at = ?, released_at = ?, release_reason = ?
		WHERE id = ? AND chunk_id = ? AND holder = ? AND acquired_at = ? AND released_at IS NULL`,
		ft(l.HeartbeatAt), ft(l.ExpiresAt), nullTime(l.ReleasedAt), nullStr(l.ReleaseReason),
		l.ID, l.ChunkID, l.Holder.String(), ft(l.AcquiredAt))
	if err != nil {
		return err
	}
	if n, err := r.RowsAffected(); err != nil || n != 1 {
		return errors.Join(err, errors.New("sqlite store: lease update matched no unreleased lease"))
	}
	return nil
}

// ---- events (insert and select only; the schema rejects UPDATE/DELETE)

func (t *sqlTx) AppendEvent(e domain.Event) (domain.Event, error) {
	if err := e.Validate(); err != nil || e.ID != 0 {
		return e, errors.Join(errors.New("sqlite store: invalid event"), err)
	}
	var chunk any
	if e.ChunkID != nil {
		chunk = *e.ChunkID
	}
	r, err := t.exec(`INSERT INTO events(ts, actor, plan_id, chunk_id, type, payload) VALUES (?,?,?,?,?,?)`,
		ft(e.TS), e.Actor.String(), e.PlanID, chunk, string(e.Type), string(e.Payload))
	if err != nil {
		return e, err
	}
	e.ID, err = r.LastInsertId()
	e.TS = e.TS.UTC()
	return e, err
}

func (t *sqlTx) Events(f coord.EventFilter) ([]domain.Event, error) {
	var where []string
	var args []any
	add := func(cond string, v any) { where = append(where, cond); args = append(args, v) }
	if f.PlanID != 0 {
		add(`plan_id = ?`, f.PlanID)
	}
	if f.ChunkID != 0 {
		add(`chunk_id = ?`, f.ChunkID)
	}
	if f.Actor != "" {
		add(`actor = ?`, f.Actor)
	}
	if f.Type != "" {
		add(`type = ?`, string(f.Type))
	}
	if !f.Since.IsZero() {
		add(`ts >= ?`, ft(f.Since))
	}
	if f.AfterID > 0 {
		add(`id > ?`, f.AfterID)
	}
	q := `SELECT id, ts, actor, plan_id, chunk_id, type, payload FROM events`
	if len(where) > 0 {
		q += ` WHERE ` + strings.Join(where, ` AND `)
	}
	if f.Limit > 0 {
		q = `SELECT * FROM (` + q + ` ORDER BY id DESC LIMIT ?) ORDER BY id`
		args = append(args, f.Limit)
	} else {
		q += ` ORDER BY id`
	}
	rows, err := t.tx.QueryContext(t.ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Event{}
	for rows.Next() {
		var e domain.Event
		var ts, actor, typ, payload string
		var chunk sql.NullInt64
		if err := rows.Scan(&e.ID, &ts, &actor, &e.PlanID, &chunk, &typ, &payload); err != nil {
			return nil, err
		}
		if e.TS, err = domain.ParseTime(ts); err != nil {
			return nil, corrupt("event", err)
		}
		if e.Actor, err = domain.NewActor(actor); err != nil {
			return nil, corrupt("event", err)
		}
		if chunk.Valid {
			v := chunk.Int64
			e.ChunkID = &v
		}
		e.Type = domain.EventType(typ)
		e.Payload = json.RawMessage(payload)
		if err := e.Validate(); err != nil || e.ID <= 0 {
			return nil, corrupt("event", errors.Join(err, errors.New("id")))
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
