package backup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/nickstrad/lab-tools/artifact-backup/internal/domain"
)

type Source interface {
	Visit(context.Context, domain.Repository, func(domain.Asset) error) error
	Open(context.Context, domain.Asset) (io.ReadCloser, error)
}

type Store interface {
	Size(context.Context, string) (int64, bool, error)
	Put(context.Context, string, string) error // key, local file
}

type Result struct {
	Key    string `json:"key"`
	Tag    string `json:"tag,omitempty"`
	Status string `json:"status"`
}

// Stats describes work completed during one invocation.
type Stats struct {
	Discovered, Loaded, Uploaded, Skipped  int
	GitHubFailed, StoreFailed, LocalFailed int
}

type failure struct {
	stage string
	err   error
}

func (f failure) Error() string { return f.stage + ": " + f.err.Error() }
func (f failure) Unwrap() error { return f.err }

func (s *Stats) record(err error) {
	var f failure
	if errors.As(err, &f) {
		switch f.stage {
		case "github":
			s.GitHubFailed++
			return
		case "store":
			s.StoreFailed++
			return
		}
	}
	s.LocalFailed++
}

type Service struct {
	Source  Source
	Store   Store
	TempDir string
}

func (s Service) Sync(ctx context.Context, repos []domain.Repository, stats *Stats, report func(Result) error) error {
	if s.Source == nil || s.Store == nil || stats == nil || report == nil || len(repos) == 0 {
		panic("backup.Sync requires source, store, repositories, stats and reporter")
	}
	var failures error
	for _, repo := range repos {
		if err := ctx.Err(); err != nil {
			return errors.Join(failures, err)
		}
		err := s.Source.Visit(ctx, repo, func(asset domain.Asset) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			stats.Discovered++
			result, err := s.syncAsset(ctx, asset, stats)
			if err != nil {
				stats.record(err)
				failures = errors.Join(failures, fmt.Errorf("%s: %w", asset.Key(), err))
				return nil
			}
			if err := report(result); err != nil {
				return failure{"output", err}
			}
			return nil
		})
		if err != nil {
			var classified failure
			if !errors.As(err, &classified) {
				err = failure{"github", err}
			}
			stats.record(err)
			failures = errors.Join(failures, fmt.Errorf("%s: %w", repo, err))
		}
	}
	return failures
}

func (s Service) syncAsset(ctx context.Context, a domain.Asset, stats *Stats) (Result, error) {
	result := Result{Key: a.Key(), Tag: a.Tag(), Status: "skipped"}
	exists, err := s.present(ctx, a.Key(), a.Size())
	if err != nil {
		return result, err
	}
	if exists {
		stats.Skipped++
		return result, nil
	}

	file, err := os.CreateTemp(s.TempDir, "release-asset-*")
	if err != nil {
		return result, err
	}
	defer os.Remove(file.Name())
	defer file.Close()

	body, err := s.Source.Open(ctx, a)
	if err != nil {
		return result, failure{"github", err}
	}
	digest := sha256.New()
	size, err := io.Copy(io.MultiWriter(file, digest), io.LimitReader(githubReader{body}, a.Size()+1))
	closeErr := body.Close()
	if closeErr != nil {
		closeErr = failure{"github", closeErr}
	}
	if err := errors.Join(err, closeErr, file.Close()); err != nil {
		return result, err
	}
	if size != a.Size() {
		return result, failure{"github", fmt.Errorf("asset size mismatch")}
	}
	if a.Digest() != "" && hex.EncodeToString(digest.Sum(nil)) != a.Digest() {
		return result, failure{"github", fmt.Errorf("asset SHA-256 mismatch")}
	}
	stats.Loaded++
	return s.upload(ctx, result, file.Name(), stats)
}

func (s Service) Save(ctx context.Context, path string, stats *Stats) (result Result, runErr error) {
	if s.Store == nil || stats == nil {
		panic("backup.Save requires store and stats")
	}
	defer func() {
		if runErr != nil {
			stats.record(runErr)
		}
	}()
	stats.Discovered++
	name := filepath.Base(path)
	if !domain.SafeName(name) {
		return Result{}, fmt.Errorf("use a filename containing letters, numbers, dots, underscores or hyphens")
	}
	source, err := os.Open(path)
	if err != nil {
		return Result{}, err
	}
	defer source.Close()
	info, err := source.Stat()
	if err != nil {
		return Result{}, err
	}
	if !info.Mode().IsRegular() {
		return Result{}, fmt.Errorf("backup source must be a regular file")
	}
	file, err := os.CreateTemp(s.TempDir, "local-artifact-*")
	if err != nil {
		return Result{}, err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	digest := sha256.New()
	size, err := io.Copy(io.MultiWriter(file, digest), contextReader{ctx, source})
	if err := errors.Join(err, file.Close()); err != nil {
		return Result{}, err
	}
	key := fmt.Sprintf("local/%x/%s", digest.Sum(nil), name)
	result = Result{Key: key, Status: "skipped"}
	stats.Loaded++
	exists, err := s.present(ctx, key, size)
	if err != nil {
		return result, err
	}
	if exists {
		stats.Skipped++
		return result, nil
	}
	return s.upload(ctx, result, file.Name(), stats)
}

func (s Service) upload(ctx context.Context, result Result, file string, stats *Stats) (Result, error) {
	if err := s.Store.Put(ctx, result.Key, file); err != nil {
		return result, failure{"store", err}
	}
	stats.Uploaded++
	result.Status = "uploaded"
	return result, nil
}

func (s Service) present(ctx context.Context, key string, size int64) (bool, error) {
	remoteSize, exists, err := s.Store.Size(ctx, key)
	if err == nil && exists && remoteSize != size {
		err = fmt.Errorf("stored object has unexpected size for %s", key)
	}
	if err != nil {
		return false, failure{"store", err}
	}
	return exists, nil
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

type githubReader struct{ io.Reader }

func (r githubReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if err != nil && err != io.EOF {
		err = failure{"github", err}
	}
	return n, err
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}
