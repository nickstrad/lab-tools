package store

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// Build statuses and kinds recorded in builds.jsonl.
const (
	StatusOK     = "ok"
	StatusFailed = "failed"
	KindBuild    = "build"
	KindRebuild  = "rebuild"
)

// BuildRecord is one line of builds.jsonl.
type BuildRecord struct {
	Kind       string    `json:"kind"`
	Commit     string    `json:"commit"`
	Status     string    `json:"status"`
	StartedAt  time.Time `json:"started_at"`
	DurationMS int64     `json:"duration_ms"`
	Log        string    `json:"log"` // relative to the store root
	Digest     string    `json:"digest,omitempty"`
	Error      string    `json:"error,omitempty"`
}

// appendRecord appends one record and fsyncs the file.
func (s *Store) appendRecord(name string, r BuildRecord) error {
	if err := os.MkdirAll(s.artDir(name), 0o755); err != nil {
		return err
	}
	line, err := json.Marshal(r)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(s.recordsPath(name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// Builds returns the artifact's build attempts, oldest first. Malformed lines
// (for example one torn by a crash) are skipped.
func (s *Store) Builds(name string) ([]BuildRecord, error) {
	if err := checkName(name); err != nil {
		return nil, err
	}
	f, err := os.Open(s.recordsPath(name))
	if errors.Is(err, os.ErrNotExist) {
		return []BuildRecord{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read builds %s: %w", name, err)
	}
	defer f.Close()
	out := []BuildRecord{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var r BuildRecord
		if json.Unmarshal(sc.Bytes(), &r) == nil && r.Commit != "" {
			out = append(out, r)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read builds %s: %w", name, err)
	}
	return out, nil
}

// failedBefore reports whether the latest build record for commit is a failure.
func (s *Store) failedBefore(name, commit string) (bool, error) {
	recs, err := s.Builds(name)
	if err != nil {
		return false, err
	}
	failed := false
	for _, r := range recs {
		if r.Commit == commit && r.Kind == KindBuild {
			failed = r.Status == StatusFailed
		}
	}
	return failed, nil
}

// lock takes the store-wide flock. wait polls until ctx ends instead of
// failing at once.
func (s *Store) lock(wait func() bool) (func(), error) {
	if err := os.MkdirAll(s.root, 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(s.root, ".lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() {
				_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
				_ = f.Close()
			}, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) || wait == nil || !wait() {
			_ = f.Close()
			if errors.Is(err, syscall.EWOULDBLOCK) {
				return nil, fmt.Errorf("%w: another labext process holds %s", ErrBusy, filepath.Join(s.root, ".lock"))
			}
			return nil, err
		}
	}
}
