package telemetry

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
)

const (
	defaultCSVPrefix         = "runs"
	defaultMaxRowsPerSegment = 1000
)

var csvHeader = []string{
	"ts_utc",
	"repo",
	"experiment",
	"kind",
	"backend",
	"outcome",
	"duration_sec",
	"cpu_sec",
	"peak_rss_bytes",
	"seeds_passed",
	"seeds_failed",
	"seeds_skipped",
	"seed_cursor",
}

// CSVHeader returns a defensive copy of the finalized CSV column headers.
func CSVHeader() []string {
	out := make([]string, len(csvHeader))
	copy(out, csvHeader)
	return out
}

// CSVConfig configures CSVEmitter.
type CSVConfig struct {
	// Dir is the directory where atomic finalized .csv segments are written.
	Dir string
	// Prefix is the filename prefix for segments (default "runs").
	Prefix string
	// MaxRowsPerSegment bounds in-memory buffered rows before automatic
	// atomic segment rotation (default 1000).
	MaxRowsPerSegment int
	// Now optionally supplies a clock for timestamps and segment filenames.
	Now func() time.Time
}

// CSVEmitter buffers validated RunRecord rows and writes atomic finalized .csv
// segments (temp-file + fsync + os.Rename) so offline DuckDB queries never
// observe partial files.
type CSVEmitter struct {
	mu                sync.Mutex
	dir               string
	prefix            string
	maxRowsPerSegment int
	now               func() time.Time

	rows   [][]string
	seq    uint64
	closed bool
}

// NewCSVEmitter validates cfg, creates cfg.Dir (0700) if needed, and returns a
// ready CSVEmitter.
func NewCSVEmitter(cfg CSVConfig) (*CSVEmitter, error) {
	dir, err := domain.CleanLine("csv dir", cfg.Dir, domain.MaxPathLen)
	if err != nil || dir == "" {
		return nil, fmt.Errorf("%w: csv dir is required", ErrInvalidConfig)
	}
	prefix := strings.TrimSpace(cfg.Prefix)
	if prefix == "" {
		prefix = defaultCSVPrefix
	}
	if _, err := domain.ParseSlug(prefix); err != nil {
		return nil, fmt.Errorf("%w: csv prefix %q must be a valid slug: %v", ErrInvalidConfig, prefix, err)
	}
	if cfg.MaxRowsPerSegment < 0 {
		return nil, fmt.Errorf("%w: max_rows_per_segment must be >= 0", ErrInvalidConfig)
	}
	maxRows := cfg.MaxRowsPerSegment
	if maxRows == 0 {
		maxRows = defaultMaxRowsPerSegment
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create csv directory %q: %w", dir, err)
	}

	return &CSVEmitter{
		dir:               dir,
		prefix:            prefix,
		maxRowsPerSegment: maxRows,
		now:               nowFn,
	}, nil
}

// RecordRun appends a validated run row and rotates an atomic segment if the
// configured MaxRowsPerSegment bound is reached.
func (c *CSVEmitter) RecordRun(ctx context.Context, rec RunRecord) error {
	if err := rec.Validate(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return ErrClosed
	}

	finishedAt := rec.FinishedAt
	if finishedAt.IsZero() {
		finishedAt = c.now()
	}

	row := []string{
		domain.FormatTime(finishedAt),
		strings.TrimSpace(rec.Repo),
		strings.TrimSpace(rec.Experiment),
		string(rec.Kind),
		string(rec.Backend),
		string(rec.Status),
		strconv.FormatFloat(rec.Duration.Seconds(), 'f', 6, 64),
		strconv.FormatFloat(rec.CPUSeconds, 'f', 6, 64),
		strconv.FormatInt(rec.PeakRSSBytes, 10),
		strconv.FormatInt(rec.SeedsPassed, 10),
		strconv.FormatInt(rec.SeedsFailed, 10),
		strconv.FormatInt(rec.SeedsSkipped, 10),
		strconv.FormatInt(rec.SeedCursor, 10),
	}
	domain.Assert(len(row) == len(csvHeader), "CSV row length must match header column count")
	c.rows = append(c.rows, row)

	if len(c.rows) >= c.maxRowsPerSegment {
		return c.flushLocked(ctx)
	}
	return nil
}

// RecordScheduler validates snap and succeeds without emitting CSV rows (the
// CSV adapter captures per-run tabular records).
func (c *CSVEmitter) RecordScheduler(_ context.Context, snap SchedulerSnapshot) error {
	if err := snap.Validate(); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return ErrClosed
	}
	return nil
}

// RecordHeartbeat validates instance and succeeds without emitting CSV rows.
func (c *CSVEmitter) RecordHeartbeat(_ context.Context, instance string) error {
	if err := validateAttrValue(AttrInstance, instance); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidRecord, err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return ErrClosed
	}
	return nil
}

// Flush atomically writes any buffered rows to a new finalized .csv segment.
func (c *CSVEmitter) Flush(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return ErrClosed
	}
	return c.flushLocked(ctx)
}

// Close flushes remaining buffered rows and marks the emitter closed.
// Close is idempotent.
func (c *CSVEmitter) Close(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	if err := c.flushLocked(ctx); err != nil {
		return err
	}
	c.closed = true
	return nil
}

func (c *CSVEmitter) flushLocked(ctx context.Context) error {
	if len(c.rows) == 0 {
		return nil
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}

	tmp, err := os.CreateTemp(c.dir, c.prefix+"-*.csv.tmp")
	if err != nil {
		return fmt.Errorf("create temp csv segment: %w", err)
	}
	tmpPath := tmp.Name()
	cleanupTmp := func() {
		_ = os.Remove(tmpPath)
	}

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		cleanupTmp()
		return fmt.Errorf("chmod temp csv segment: %w", err)
	}

	w := csv.NewWriter(tmp)
	if err := w.Write(csvHeader); err != nil {
		_ = tmp.Close()
		cleanupTmp()
		return fmt.Errorf("write csv header: %w", err)
	}
	for _, row := range c.rows {
		if err := w.Write(row); err != nil {
			_ = tmp.Close()
			cleanupTmp()
			return fmt.Errorf("write csv row: %w", err)
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		_ = tmp.Close()
		cleanupTmp()
		return fmt.Errorf("flush csv writer: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		cleanupTmp()
		return fmt.Errorf("sync temp csv segment: %w", err)
	}
	if err := tmp.Close(); err != nil {
		cleanupTmp()
		return fmt.Errorf("close temp csv segment: %w", err)
	}

	// Independent CLI processes can flush to the same directory at the
	// same timestamp. Publish atomically without replacing an existing file.
	ts := c.now().UTC().Format("20060102T150405.000000000Z")
	for {
		c.seq++
		name := fmt.Sprintf("%s-%s-%06d.csv", c.prefix, ts, c.seq)
		err := os.Link(tmpPath, filepath.Join(c.dir, name))
		if errors.Is(err, os.ErrExist) {
			continue
		}
		cleanupTmp()
		if err != nil {
			return fmt.Errorf("publish csv segment %q: %w", name, err)
		}
		break
	}

	c.rows = c.rows[:0]
	return nil
}
