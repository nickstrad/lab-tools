package backup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"testing"

	"github.com/nickstrad/lab-tools/artifact-backup/internal/domain"
)

type sourceStub struct {
	asset   domain.Asset
	body    []byte
	opens   int
	listErr error
}

func (s *sourceStub) Visit(_ context.Context, _ domain.Repository, visit func(domain.Asset) error) error {
	if s.listErr != nil {
		return s.listErr
	}
	return visit(s.asset)
}
func (s *sourceStub) Open(_ context.Context, _ domain.Asset) (io.ReadCloser, error) {
	s.opens++
	return io.NopCloser(bytes.NewReader(s.body)), nil
}

type storeStub struct {
	data   map[string][]byte
	putErr error
	puts   int
}

func (s *storeStub) Size(_ context.Context, key string) (int64, bool, error) {
	body, ok := s.data[key]
	return int64(len(body)), ok, nil
}
func (s *storeStub) Put(_ context.Context, key, path string) error {
	s.puts++
	if s.putErr != nil {
		return s.putErr
	}
	data, err := os.ReadFile(path)
	if err == nil {
		s.data[key] = data
	}
	return err
}

func fixture(t *testing.T, expected, body []byte) (Service, []domain.Repository, *sourceStub, *storeStub) {
	t.Helper()
	repo, err := domain.ParseRepository("test/project")
	if err != nil {
		t.Fatal(err)
	}
	asset, err := domain.NewAsset(repo, 1, 2, "v1", "artifact.tar", int64(len(expected)), fmt.Sprintf("sha256:%x", sha256.Sum256(expected)))
	if err != nil {
		t.Fatal(err)
	}
	source := &sourceStub{asset: asset, body: body}
	store := &storeStub{data: make(map[string][]byte)}
	return Service{source, store, t.TempDir()}, []domain.Repository{repo}, source, store
}
func discard(Result) error { return nil }

func FuzzVerificationAndRepeat(f *testing.F) {
	f.Add([]byte("good"), []byte("good"))
	f.Add([]byte("good"), []byte("oops"))
	f.Add([]byte{}, []byte{})
	f.Fuzz(func(t *testing.T, expected, actual []byte) {
		if len(expected) > 64<<10 || len(actual) > 64<<10 {
			t.Skip()
		}
		service, repos, source, store := fixture(t, expected, actual)
		stats := Stats{}
		err := service.Sync(t.Context(), repos, &stats, discard)
		if !bytes.Equal(expected, actual) {
			if err == nil || store.puts != 0 || stats.GitHubFailed != 1 || stats.Loaded != 0 {
				t.Fatalf("corrupt bytes reached the store: %+v, %v", stats, err)
			}
		} else {
			if err != nil || stats.Uploaded != 1 || stats.Loaded != 1 || !bytes.Equal(store.data[source.asset.Key()], expected) {
				t.Fatalf("valid bytes not saved: %+v, %v", stats, err)
			}
			stats = Stats{}
			err = service.Sync(t.Context(), repos, &stats, discard)
			if err != nil || stats.Skipped != 1 || source.opens != 1 || store.puts != 1 {
				t.Fatalf("repeat did work: %+v, %v", stats, err)
			}
		}
		contents, err := os.ReadDir(service.TempDir)
		if err != nil || len(contents) != 0 {
			t.Fatalf("staging files leaked: %v, %v", contents, err)
		}
	})
}

func TestUploadFailureCanRetry(t *testing.T) {
	bytes := []byte("archive")
	service, repos, _, store := fixture(t, bytes, bytes)
	stats := Stats{}
	unavailable := errors.New("unavailable")
	store.putErr = unavailable
	err := service.Sync(t.Context(), repos, &stats, discard)
	if !errors.Is(err, unavailable) || stats.Loaded != 1 || stats.StoreFailed != 1 || stats.Uploaded != 0 {
		t.Fatalf("incorrect exit or accounting: %+v, %v", stats, err)
	}
	store.putErr = nil
	stats = Stats{}
	if err := service.Sync(t.Context(), repos, &stats, discard); err != nil || stats.Uploaded != 1 {
		t.Fatalf("retry failed: %+v, %v", stats, err)
	}
}

func TestBadRemoteSizeIsNeverOverwritten(t *testing.T) {
	service, repos, source, store := fixture(t, []byte("x"), []byte("x"))
	store.data[source.asset.Key()] = []byte("unexpected bytes")
	stats := Stats{}
	if err := service.Sync(t.Context(), repos, &stats, discard); err == nil || stats.StoreFailed != 1 || source.opens != 0 || store.puts != 0 {
		t.Fatalf("bad stored object accepted or replaced: %+v, %v", stats, err)
	}
}

func TestGitHubListFailureAndCancellation(t *testing.T) {
	service, repos, source, store := fixture(t, nil, nil)
	source.listErr = errors.New("github unavailable")
	stats := Stats{}
	if err := service.Sync(t.Context(), repos, &stats, discard); !errors.Is(err, source.listErr) || stats.GitHubFailed != 1 {
		t.Fatalf("%+v %v", stats, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := service.Sync(ctx, repos, &stats, discard); !errors.Is(err, context.Canceled) || store.puts != 0 {
		t.Fatal(err)
	}
}
