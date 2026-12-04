// Package store is the labext artifact store and builder.
//
// Layout under the store root (default ~/.local/share/labext/):
//
//	clones/<name>.git                      builder-owned bare clone of the source repo
//	artifacts/<name>/<commit>/             one immutable, read-only bundle per commit
//	artifacts/<name>/current               JSON pointer {commit, digest, built_at} to the newest good commit
//	artifacts/<name>/builds.jsonl          one record per build attempt (ok or failed)
//	artifacts/<name>/logs/                 build logs
//	artifacts/<name>/descriptors/<commit>.json  descriptor copy kept after GC so Rebuild can recreate the bundle
//	.lock                                  flock held by build, rebuild and gc
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/labext"
)

// ErrNotFound is wrapped when an artifact, commit or pointer does not exist.
var ErrNotFound = errors.New("not found")

// ErrBusy is wrapped when another labext process holds the store lock.
var ErrBusy = errors.New("store is busy")

// Options configure how a Store builds. The zero value uses the real tools.
type Options struct {
	Git     string           // git executable (default "git")
	Go      string           // go executable (default "go")
	By      string           // built.by (default "labext/1")
	Now     func() time.Time // clock (default time.Now)
	Timeout time.Duration    // per-step ceiling for go build/vet (default 20m)
}

// Store is a labext artifact store rooted at one directory.
type Store struct {
	root string
	opt  Options
}

// Open returns a Store for root. It creates nothing: readers may Open a store
// that does not exist yet and get ErrNotFound from Resolve.
func Open(root string) (*Store, error) { return OpenWith(root, Options{}) }

// OpenWith is Open with explicit options.
func OpenWith(root string, opt Options) (*Store, error) {
	if strings.TrimSpace(root) == "" {
		return nil, errors.New("store root is empty")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("store root: %w", err)
	}
	if opt.Git == "" {
		opt.Git = "git"
	}
	if opt.Go == "" {
		opt.Go = "go"
	}
	if opt.By == "" {
		opt.By = "labext/1"
	}
	if opt.Now == nil {
		opt.Now = time.Now
	}
	if opt.Timeout <= 0 {
		opt.Timeout = 20 * time.Minute
	}
	return &Store{root: abs, opt: opt}, nil
}

// Root returns the store's absolute root directory.
func (s *Store) Root() string { return s.root }

// Bundle is one stored artifact bundle.
type Bundle struct {
	Name       string
	Commit     string
	Dir        string
	Descriptor labext.Descriptor
}

// Pointer is the content of artifacts/<name>/current.
type Pointer struct {
	Commit  string    `json:"commit"`
	Digest  string    `json:"digest"`
	BuiltAt time.Time `json:"built_at"`
}

func (s *Store) artDir(name string) string      { return filepath.Join(s.root, "artifacts", name) }
func (s *Store) bundleDir(n, c string) string   { return filepath.Join(s.artDir(n), c) }
func (s *Store) pointerPath(name string) string { return filepath.Join(s.artDir(name), "current") }
func (s *Store) recordsPath(name string) string { return filepath.Join(s.artDir(name), "builds.jsonl") }
func (s *Store) descPath(n, c string) string {
	return filepath.Join(s.artDir(n), "descriptors", c+".json")
}
func (s *Store) clonePath(name string) string {
	return filepath.Join(s.root, "clones", name+".git")
}

func checkName(name string) error {
	if !labext.ValidName(name) {
		return fmt.Errorf("%w: artifact name %q", labext.ErrInvalid, name)
	}
	return nil
}

func checkCommit(c string) error {
	if !labext.ValidCommit(c) {
		return fmt.Errorf("%w: commit %q must be 40 lowercase hex digits", labext.ErrInvalid, c)
	}
	return nil
}

// Names lists the artifacts that have a directory in the store.
func (s *Store) Names() ([]string, error) {
	ents, err := os.ReadDir(filepath.Join(s.root, "artifacts"))
	if errors.Is(err, os.ErrNotExist) {
		return []string{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list artifacts: %w", err)
	}
	names := []string{}
	for _, e := range ents {
		if e.IsDir() && labext.ValidName(e.Name()) {
			names = append(names, e.Name())
		}
	}
	return names, nil
}

// Current reads the artifact's pointer.
func (s *Store) Current(name string) (Pointer, error) {
	if err := checkName(name); err != nil {
		return Pointer{}, err
	}
	data, err := os.ReadFile(s.pointerPath(name))
	if errors.Is(err, os.ErrNotExist) {
		return Pointer{}, fmt.Errorf("%w: artifact %q has no current pointer", ErrNotFound, name)
	}
	if err != nil {
		return Pointer{}, fmt.Errorf("read pointer %s: %w", name, err)
	}
	var p Pointer
	if err := json.Unmarshal(data, &p); err != nil {
		return Pointer{}, fmt.Errorf("pointer %s is corrupt: %w", name, err)
	}
	if !labext.ValidCommit(p.Commit) {
		return Pointer{}, fmt.Errorf("pointer %s is corrupt: bad commit %q", name, p.Commit)
	}
	return p, nil
}

// Resolve returns the bundle the artifact's current pointer names. It does
// not re-hash the bundle: call labext.VerifyDigest(b.Dir) for that.
func (s *Store) Resolve(name string) (Bundle, error) {
	p, err := s.Current(name)
	if err != nil {
		return Bundle{}, err
	}
	return s.Lookup(name, p.Commit)
}

// Lookup returns the stored bundle for one full commit id.
func (s *Store) Lookup(name, commit string) (Bundle, error) {
	if err := checkName(name); err != nil {
		return Bundle{}, err
	}
	if err := checkCommit(commit); err != nil {
		return Bundle{}, err
	}
	dir := s.bundleDir(name, commit)
	fi, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return Bundle{}, fmt.Errorf("%w: no bundle for %s@%s", ErrNotFound, name, commit)
	}
	if err != nil {
		return Bundle{}, fmt.Errorf("lookup %s@%s: %w", name, commit, err)
	}
	if !fi.IsDir() {
		return Bundle{}, fmt.Errorf("lookup %s@%s: %s is not a directory", name, commit, dir)
	}
	data, err := os.ReadFile(filepath.Join(dir, labext.DescriptorFile))
	if err != nil {
		return Bundle{}, fmt.Errorf("lookup %s@%s: %w", name, commit, err)
	}
	desc, err := labext.DecodeDescriptor(data)
	if err != nil {
		return Bundle{}, fmt.Errorf("lookup %s@%s: %w", name, commit, err)
	}
	if desc.Name != name || desc.Source.Commit != commit {
		return Bundle{}, fmt.Errorf("%w: bundle %s describes %s@%s", labext.ErrInvalid, dir, desc.Name, desc.Source.Commit)
	}
	return Bundle{Name: name, Commit: commit, Dir: dir, Descriptor: desc}, nil
}

// commits lists the commit-named directories of an artifact.
func (s *Store) commits(name string) ([]string, error) {
	ents, err := os.ReadDir(s.artDir(name))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", name, err)
	}
	var out []string
	for _, e := range ents {
		if e.IsDir() && labext.ValidCommit(e.Name()) {
			out = append(out, e.Name())
		}
	}
	return out, nil
}

// List returns every readable bundle of the artifact, newest build first.
// Unreadable bundle directories are skipped; GC reports them.
func (s *Store) List(name string) ([]Bundle, error) {
	if err := checkName(name); err != nil {
		return nil, err
	}
	cs, err := s.commits(name)
	if err != nil {
		return nil, err
	}
	out := []Bundle{}
	for _, c := range cs {
		b, err := s.Lookup(name, c)
		if err != nil {
			continue
		}
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if !a.Descriptor.Built.At.Equal(b.Descriptor.Built.At) {
			return a.Descriptor.Built.At.After(b.Descriptor.Built.At)
		}
		return a.Commit > b.Commit
	})
	return out, nil
}

// ExpandCommit resolves a full commit or a unique prefix (at least 7 hex
// digits) against the bundles stored for name.
func (s *Store) ExpandCommit(name, prefix string) (string, error) {
	if err := checkName(name); err != nil {
		return "", err
	}
	if labext.ValidCommit(prefix) {
		return prefix, nil
	}
	if len(prefix) < 7 {
		return "", fmt.Errorf("%w: commit %q: give the full commit or at least 7 hex digits", labext.ErrInvalid, prefix)
	}
	cs, err := s.commits(name)
	if err != nil {
		return "", err
	}
	var hit []string
	for _, c := range cs {
		if strings.HasPrefix(c, prefix) {
			hit = append(hit, c)
		}
	}
	switch len(hit) {
	case 0:
		return "", fmt.Errorf("%w: no bundle of %s matches %q", ErrNotFound, name, prefix)
	case 1:
		return hit[0], nil
	}
	return "", fmt.Errorf("%w: %q matches %d bundles of %s", labext.ErrInvalid, prefix, len(hit), name)
}

// writeFileAtomic writes data to path via a temp file in the same directory,
// fsyncs it and renames it into place.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-"+filepath.Base(path)+"-")
	if err != nil {
		return err
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Chmod(perm); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	ok = true
	return syncDir(filepath.Dir(path))
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	serr := d.Sync()
	cerr := d.Close()
	if serr != nil {
		return serr
	}
	return cerr
}

func (s *Store) writePointer(name string, b Bundle) error {
	data, err := json.Marshal(Pointer{Commit: b.Commit, Digest: b.Descriptor.Digest, BuiltAt: b.Descriptor.Built.At})
	if err != nil {
		return err
	}
	return writeFileAtomic(s.pointerPath(name), append(data, '\n'), 0o644)
}
