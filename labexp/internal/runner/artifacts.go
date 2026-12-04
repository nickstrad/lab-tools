package runner

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
)

// EvidenceSchemaVersion identifies the JSON evidence contract version for
// manifest.json and result.json.
const EvidenceSchemaVersion = "labexp/v1"

// Default output capture caps keep runner memory and per-run log files flat
// even under runaway test output.
const (
	DefaultMaxMemoryOutput int64 = 4 << 20  // 4 MiB in memory per stream
	DefaultMaxLogFileBytes int64 = 32 << 20 // 32 MiB on disk per stream
)

// RunIdentity names the exact code and labexp build behind a run. Its fields
// are flattened into manifest.json and result.json.
type RunIdentity struct {
	ArtifactName    string `json:"artifact_name,omitempty"`
	ArtifactCommit  string `json:"artifact_commit,omitempty"`
	ArtifactDigest  string `json:"artifact_digest,omitempty"`
	GitDirty        bool   `json:"git_dirty,omitempty"`
	GitStatusDigest string `json:"git_status_digest,omitempty"`
	LabexpVersion   string `json:"labexp_version,omitempty"`
}

// ArtifactManifest is persisted atomically to <artifactDir>/manifest.json
// before starting execution.
type ArtifactManifest struct {
	SchemaVersion string                `json:"schema_version"`
	RunID         int64                 `json:"run_id"`
	Cycle         int64                 `json:"cycle,omitempty"`
	CyclePosition int                   `json:"cycle_position,omitempty"`
	RepoSlug      string                `json:"repo_slug"`
	Experiment    string                `json:"experiment"`
	Kind          domain.ExperimentKind `json:"kind"`
	Backend       domain.Backend        `json:"backend"`
	SeedMode      domain.SeedMode       `json:"seed_mode"`
	SeedBase      *int64                `json:"seed_base,omitempty"`
	SeedCount     *int64                `json:"seed_count,omitempty"`
	Duration      string                `json:"duration,omitempty"`
	GitCommit     string                `json:"git_commit,omitempty"`
	ImageDigest   string                `json:"image_digest,omitempty"`
	Toolchain     string                `json:"toolchain,omitempty"`
	Argv          []string              `json:"argv"`
	Spec          domain.ExperimentSpec `json:"spec"`
	StartedAt     string                `json:"started_at"`
	RunIdentity

	// B4: the declared assertions mode and whether assertions were on (absent
	// when unknown).
	AssertionsMode domain.AssertionMode `json:"assertions_mode,omitempty"`
	AssertionsOn   *bool                `json:"assertions_on,omitempty"`
}

// ArtifactResult is persisted atomically to <artifactDir>/result.json upon run
// completion (including failure, timeout, cancellation, or infra error).
type ArtifactResult struct {
	SchemaVersion      string              `json:"schema_version"`
	RunID              int64               `json:"run_id"`
	Cycle              int64               `json:"cycle,omitempty"`
	CyclePosition      int                 `json:"cycle_position,omitempty"`
	Status             domain.RunStatus    `json:"status"`
	ExitCode           *int                `json:"exit_code,omitempty"`
	Signal             string              `json:"signal,omitempty"`
	SeedsPassed        int64               `json:"seeds_passed"`
	SeedsFailed        int64               `json:"seeds_failed"`
	SeedsSkipped       int64               `json:"seeds_skipped"`
	FailureFingerprint string              `json:"failure_fingerprint,omitempty"`
	FailureClass       domain.FailureClass `json:"failure_class,omitempty"`
	ReplayCmd          string              `json:"replay_cmd,omitempty"`
	FailedSeeds        []domain.FailedSeed `json:"failed_seeds,omitempty"`
	Metrics            map[string]float64  `json:"metrics,omitempty"`
	Resources          domain.RunResource  `json:"resources"`
	StartedAt          string              `json:"started_at"`
	FinishedAt         string              `json:"finished_at"`
	DurationMS         int64               `json:"duration_ms"`
	StdoutTruncated    bool                `json:"stdout_truncated,omitempty"`
	StderrTruncated    bool                `json:"stderr_truncated,omitempty"`
	Error              string              `json:"error,omitempty"`
	RunIdentity

	// B4: the declared assertions mode and whether assertions were on (absent
	// when unknown).
	AssertionsMode domain.AssertionMode `json:"assertions_mode,omitempty"`
	AssertionsOn   *bool                `json:"assertions_on,omitempty"`
}

// WriteAtomicJSON encodes v as formatted JSON and writes it atomically to path
// using a same-directory temporary file, fsync, close, and os.Rename so readers
// never observe partial or corrupt JSON.
func WriteAtomicJSON(path string, v any) (retErr error) {
	if path == "" {
		return fmt.Errorf("write atomic json: empty path")
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal json for %q: %w", path, err)
	}
	data = append(data, '\n')
	return WriteAtomicFile(path, data)
}

// WriteAtomicFile writes data to path atomically (same-directory temporary
// file, fsync, close, rename) so readers never observe a partial file.
func WriteAtomicFile(path string, data []byte) (retErr error) {
	if path == "" {
		return fmt.Errorf("write atomic file: empty path")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("create directory %q: %w", dir, err)
	}

	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("create temp file in %q: %w", dir, err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp file %q: %w", tmpPath, err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp file %q: %w", tmpPath, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("fsync temp file %q: %w", tmpPath, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file %q: %w", tmpPath, err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("rename %q -> %q: %w", tmpPath, path, err)
	}
	cleanup = false
	return nil
}

// BoundedBuffer captures up to memCap bytes in memory while optionally writing
// up to fileCap bytes to a backing log file and mirroring bytes to a live
// stream. Write always consumes all input bytes (returning len(p), nil) so
// subprocess stdout/stderr pipes never block or deadlock when a cap is reached
// or a backing writer errors.
type BoundedBuffer struct {
	mu sync.Mutex

	memCap       int64
	mem          []byte
	memTruncated bool

	file          io.Writer
	fileCap       int64
	fileWritten   int64
	fileTruncated bool
	fileErr       error

	mirror    io.Writer
	mirrorErr error

	totalBytes int64
}

// NewBoundedBuffer constructs a BoundedBuffer that caps in-memory storage at
// memCap bytes and optionally writes up to fileCap bytes to file and mirrors
// to mirror. Negative caps are clamped to 0.
func NewBoundedBuffer(memCap int64, file io.Writer, fileCap int64, mirror io.Writer) *BoundedBuffer {
	if memCap < 0 {
		memCap = 0
	}
	if fileCap < 0 {
		fileCap = 0
	}
	return &BoundedBuffer{
		memCap:  memCap,
		file:    file,
		fileCap: fileCap,
		mirror:  mirror,
	}
}

// Write implements io.Writer. It enforces both memory and file caps strictly
// and always returns (len(p), nil).
func (b *BoundedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if n == 0 {
		return 0, nil
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	b.totalBytes += int64(n)

	// 1. Bounded in-memory buffer.
	memRem := b.memCap - int64(len(b.mem))
	if memRem > 0 {
		take := min(int64(n), memRem)
		b.mem = append(b.mem, p[:take]...)
		if int64(n) > take {
			b.memTruncated = true
		}
	} else {
		b.memTruncated = true
	}
	domain.Assert(int64(len(b.mem)) <= b.memCap, "BoundedBuffer memory exceeded cap")

	// 2. Bounded file persistence.
	if b.file != nil && b.fileErr == nil {
		fileRem := b.fileCap - b.fileWritten
		if fileRem > 0 {
			take := min(int64(n), fileRem)
			written, err := b.file.Write(p[:take])
			b.fileWritten += int64(written)
			if err != nil {
				b.fileErr = err
			}
			if int64(n) > take {
				b.fileTruncated = true
			}
		} else {
			b.fileTruncated = true
		}
		domain.Assert(b.fileWritten <= b.fileCap, "BoundedBuffer file write exceeded cap")
	}

	// 3. Best-effort live mirror (isolated so broken follow pipe never stalls child).
	if b.mirror != nil && b.mirrorErr == nil {
		if _, err := b.mirror.Write(p); err != nil {
			b.mirrorErr = err
		}
	}

	return n, nil
}

// Bytes returns a fresh copy of the captured in-memory bytes.
func (b *BoundedBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]byte, len(b.mem))
	copy(out, b.mem)
	return out
}

// String returns the captured in-memory bytes as a string.
func (b *BoundedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.mem)
}

// Len returns the current number of bytes stored in memory.
func (b *BoundedBuffer) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.mem)
}

// MemCap returns the configured in-memory byte cap.
func (b *BoundedBuffer) MemCap() int64 { return b.memCap }

// FileCap returns the configured backing-file byte cap.
func (b *BoundedBuffer) FileCap() int64 { return b.fileCap }

// TotalBytes returns the total number of bytes passed to Write.
func (b *BoundedBuffer) TotalBytes() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.totalBytes
}

// FileBytesWritten returns the total number of bytes written to the backing file.
func (b *BoundedBuffer) FileBytesWritten() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.fileWritten
}

// Truncated reports whether in-memory capture dropped bytes due to MemCap.
func (b *BoundedBuffer) Truncated() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.memTruncated
}

// FileTruncated reports whether backing-file capture dropped bytes due to FileCap.
func (b *BoundedBuffer) FileTruncated() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.fileTruncated
}

// Err returns the first write error encountered on the backing file, if any.
func (b *BoundedBuffer) Err() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.fileErr
}

// ResetMemory clears the in-memory buffer for the next loop iteration while
// preserving cumulative file and total byte accounting.
func (b *BoundedBuffer) ResetMemory() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.mem = b.mem[:0]
	b.memTruncated = false
}

// SyncWriter wraps an io.Writer with a mutex so concurrent stdout/stderr
// mirrors serialize cleanly without data races.
type SyncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

// NewSyncWriter returns a synchronized wrapper around w, or nil if w is nil.
func NewSyncWriter(w io.Writer) *SyncWriter {
	if w == nil {
		return nil
	}
	return &SyncWriter{w: w}
}

// Write serializes writes to the underlying io.Writer.
func (s *SyncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

// DirSizeBytes returns the sum of regular file sizes under dir.
func DirSizeBytes(dir string) (int64, error) {
	var total int64
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.Size() > 0 {
			total += info.Size()
		}
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("walk artifact dir %q: %w", dir, err)
	}
	return total, nil
}

// ApplyAssertions applies the "on" side of spec's assertions switch to cmd,
// in place, before any template is rendered, and returns the state to record.
// command.env keys that the switch also sets are overridden by it.
func ApplyAssertions(spec domain.ExperimentSpec, cmd *domain.CommandSpec) (domain.AssertionsState, error) {
	if spec.Interface == nil {
		return domain.AssertionsState{}, nil
	}
	argv, env, state, err := domain.ApplyAssertions(spec.Interface.Assertions, cmd.Argv, cmd.Env)
	if err != nil {
		return domain.AssertionsState{}, fmt.Errorf("%w: apply assertions switch: %w", ErrInvalidRequest, err)
	}
	cmd.Argv, cmd.Env = argv, env
	return state, nil
}
