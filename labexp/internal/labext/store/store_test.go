package store

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/labext"
)

func need(t *testing.T) {
	t.Helper()
	for _, p := range []string{"git", "go"} {
		if _, err := exec.LookPath(p); err != nil {
			t.Skipf("%s not available", p)
		}
	}
}

// toy is a throwaway source repo: a work tree, and a bare repo served by file URL.
type toy struct {
	t    *testing.T
	work string
	bare string
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func newToy(t *testing.T) *toy {
	t.Helper()
	need(t)
	base := t.TempDir()
	y := &toy{t: t, work: filepath.Join(base, "work"), bare: filepath.Join(base, "origin.git")}
	if err := os.MkdirAll(y.work, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, base, "init", "--bare", "--initial-branch=main", y.bare)
	git(t, y.work, "init", "--initial-branch=main")
	git(t, y.work, "remote", "add", "origin", y.bare)
	y.write("go.mod", "module toy\n\ngo 1.22\n")
	y.write("main.go", "package main\n\nfunc main() {}\n")
	y.write("main_test.go", "package main\n\nimport \"testing\"\n\nfunc TestX(t *testing.T) {}\n")
	y.write("testdata/seeds.txt", "# pins\n1 TestX: first\n")
	return y
}

func (y *toy) write(rel, content string) {
	y.t.Helper()
	p := filepath.Join(y.work, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		y.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		y.t.Fatal(err)
	}
}

// push commits everything and pushes main; it returns the commit.
func (y *toy) push(msg string) string {
	y.t.Helper()
	git(y.t, y.work, "add", "-A")
	git(y.t, y.work, "commit", "-q", "-m", msg)
	git(y.t, y.work, "push", "-q", "-f", "origin", "main")
	return git(y.t, y.work, "rev-parse", "HEAD")
}

func (y *toy) def(t *testing.T) labext.Definition {
	t.Helper()
	d, err := labext.ParseDefinition([]byte(fmt.Sprintf(`apiVersion: labext/v1
kind: ArtifactDefinition
contract: 1
name: toy
form: source
source: {repo: "file://%s", ref: main}
entrypoints:
  - name: unit
    argv: ["go", "test", "./...", "-count=1"]
    workdir: "."
    needs: {toolchain: go, network: false, services: []}
    seed: {mode: none}
    config: []
    assertions: {mode: always}
    outputs: {results: go-test-json, diagnostics: null, summary: null}
    stop: {mode: self}
    practices: [pinned-seeds]
`, y.bare)))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func openStore(t *testing.T) *Store {
	t.Helper()
	root := filepath.Join(t.TempDir(), "labext")
	t.Cleanup(func() { _ = RestoreWrite(root) })
	st, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func sync(t *testing.T, st *Store, d labext.Definition, opt SyncOptions) SyncResult {
	t.Helper()
	r, err := st.Sync(context.Background(), d, opt)
	if err != nil {
		t.Fatalf("sync: %v", err)
	}
	return r
}

func TestResolveBeforeAnyBuild(t *testing.T) {
	st := openStore(t)
	if _, err := st.Resolve("toy"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	if names, err := st.Names(); err != nil || names == nil || len(names) != 0 {
		t.Fatalf("names: %v %v", names, err)
	}
}

func TestBuildIdempotentAndImmutable(t *testing.T) {
	y := newToy(t)
	c1 := y.push("one")
	st := openStore(t)
	d := y.def(t)

	r := sync(t, st, d, SyncOptions{})
	if r.Outcome != OutcomeBuilt || r.Commit != c1 {
		t.Fatalf("first sync: %+v", r)
	}
	b, err := st.Resolve("toy")
	if err != nil || b.Commit != c1 || b.Descriptor.Digest != r.Digest {
		t.Fatalf("resolve: %+v %v", b, err)
	}
	if err := labext.VerifyDigest(b.Dir); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(b.Descriptor.Built.Toolchain, "go") || b.Descriptor.Source.Ref != "main" {
		t.Fatalf("descriptor: %+v", b.Descriptor)
	}
	if err := b.Descriptor.AgreesWith(d); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(b.Dir, "toy")); err == nil {
		t.Fatal("go build wrote a binary into the bundle")
	}
	// read-only
	if err := os.WriteFile(filepath.Join(b.Dir, "main.go"), []byte("x"), 0o644); err == nil && os.Geteuid() != 0 {
		t.Fatal("bundle file must be read-only")
	}
	if err := os.WriteFile(filepath.Join(b.Dir, "new.txt"), []byte("x"), 0o644); err == nil && os.Geteuid() != 0 {
		t.Fatal("bundle dir must be read-only")
	}
	// second sync is a no-op
	r2 := sync(t, st, d, SyncOptions{})
	if r2.Outcome != OutcomeUnchanged {
		t.Fatalf("second sync: %+v", r2)
	}
	recs, _ := st.Builds("toy")
	if len(recs) != 1 || recs[0].Status != StatusOK || recs[0].Log == "" {
		t.Fatalf("records: %+v", recs)
	}
	if _, err := os.Stat(filepath.Join(st.Root(), recs[0].Log)); err != nil {
		t.Fatalf("log missing: %v", err)
	}
	// new commit
	y.write("n.txt", "two")
	c2 := y.push("two")
	r3 := sync(t, st, d, SyncOptions{})
	if r3.Outcome != OutcomeBuilt || r3.Commit != c2 {
		t.Fatalf("third sync: %+v", r3)
	}
	if cur, _ := st.Current("toy"); cur.Commit != c2 {
		t.Fatalf("pointer %+v", cur)
	}
	if bs, _ := st.List("toy"); len(bs) != 2 {
		t.Fatalf("list: %d", len(bs))
	}
	// Reverting main to a stored commit repoints without a rebuild.
	git(t, y.work, "reset", "-q", "--hard", c1)
	git(t, y.work, "push", "-q", "-f", "origin", "main")
	r4 := sync(t, st, d, SyncOptions{})
	if r4.Outcome != OutcomeRepointed || r4.Commit != c1 {
		t.Fatalf("revert sync: %+v", r4)
	}
}

func TestOnlyPushedRefCounts(t *testing.T) {
	y := newToy(t)
	c1 := y.push("one")
	y.write("main.go", "package main\n\nfunc main() { /* unpushed */ }\n")
	git(t, y.work, "add", "-A")
	git(t, y.work, "commit", "-q", "-m", "local only")
	st := openStore(t)
	r := sync(t, st, y.def(t), SyncOptions{})
	if r.Commit != c1 {
		t.Fatalf("built %s, want the pushed %s", r.Commit, c1)
	}
}

func TestFailedBuildRecordedNotRetriedPointerUnchanged(t *testing.T) {
	y := newToy(t)
	good := y.push("good")
	st := openStore(t)
	d := y.def(t)
	sync(t, st, d, SyncOptions{})

	y.write("main.go", "package main\n\nfunc main() { undefined() }\n")
	bad := y.push("broken")
	r := sync(t, st, d, SyncOptions{})
	if r.Outcome != OutcomeFailed || r.Commit != bad || r.Log == "" {
		t.Fatalf("want failed: %+v", r)
	}
	if cur, _ := st.Current("toy"); cur.Commit != good {
		t.Fatalf("pointer moved to %s", cur.Commit)
	}
	if _, err := st.Lookup("toy", bad); !errors.Is(err, ErrNotFound) {
		t.Fatalf("failed commit must have no bundle: %v", err)
	}
	logb, _ := os.ReadFile(filepath.Join(st.Root(), r.Log))
	if !strings.Contains(string(logb), "undefined") {
		t.Fatalf("log should show the compiler error:\n%s", logb)
	}
	if ents, _ := os.ReadDir(st.artDir("toy")); func() bool {
		for _, e := range ents {
			if strings.HasPrefix(e.Name(), ".tmp-") {
				return true
			}
		}
		return false
	}() {
		t.Fatal("scratch tree left behind")
	}
	// not retried
	r2 := sync(t, st, d, SyncOptions{})
	if r2.Outcome != OutcomeSkipFailed {
		t.Fatalf("want skipped-failed: %+v", r2)
	}
	recs, _ := st.Builds("toy")
	if len(recs) != 2 {
		t.Fatalf("records after skip: %d", len(recs))
	}
	// retry on request records another attempt
	r3 := sync(t, st, d, SyncOptions{RetryFailed: true})
	if r3.Outcome != OutcomeFailed {
		t.Fatalf("retry: %+v", r3)
	}
	if recs, _ := st.Builds("toy"); len(recs) != 3 {
		t.Fatalf("records after retry: %d", len(recs))
	}
	// vet failure also fails
	y.write("main.go", "package main\n\nimport \"fmt\"\n\nfunc main() { fmt.Printf(\"%d\\n\", \"s\") }\n")
	y.push("vet-bad")
	if r := sync(t, st, d, SyncOptions{}); r.Outcome != OutcomeFailed || !strings.Contains(r.Error, "vet") {
		t.Fatalf("vet failure: %+v", r)
	}
}

func TestBadSeedsFileFailsBuildNamingFileAndLine(t *testing.T) {
	y := newToy(t)
	y.write("pkg/testdata/seeds.txt", "# ok\n7 fine\nnot-a-seed here\n")
	y.write("pkg/p.go", "package pkg\n")
	y.push("bad seeds")
	st := openStore(t)
	r := sync(t, st, y.def(t), SyncOptions{})
	if r.Outcome != OutcomeFailed || !strings.Contains(r.Error, "pkg/testdata/seeds.txt:3") {
		t.Fatalf("want V3 failure naming file:line, got %+v", r)
	}
}

func TestNoGoModFails(t *testing.T) {
	y := newToy(t)
	_ = os.Remove(filepath.Join(y.work, "go.mod"))
	y.push("no go.mod")
	st := openStore(t)
	if r := sync(t, st, y.def(t), SyncOptions{}); r.Outcome != OutcomeFailed {
		t.Fatalf("%+v", r)
	}
}

func TestGC(t *testing.T) {
	y := newToy(t)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "precious"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(y.work, "escape")); err != nil {
		t.Fatal(err)
	}
	st := openStore(t)
	d := y.def(t)
	var commits []string
	for i := 0; i < 4; i++ {
		y.write("n.txt", fmt.Sprint(i))
		commits = append(commits, y.push(fmt.Sprint("c", i)))
		// Built.At has second resolution; keep order unambiguous.
		sync(t, st, d, SyncOptions{})
		time.Sleep(1100 * time.Millisecond)
	}
	// dry run deletes nothing
	res, err := st.GC(GCOptions{Keep: 1, KeepCommits: []CommitRef{{"toy", commits[0][:10]}}, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Artifacts) != 1 || len(res.Artifacts[0].Deleted) != 2 || len(res.Artifacts[0].Kept) != 2 {
		t.Fatalf("dry run: %+v", res)
	}
	if bs, _ := st.List("toy"); len(bs) != 4 {
		t.Fatal("dry run deleted something")
	}
	// real run: keeps newest (current), named oldest; deletes the middle two
	res, err = st.GC(GCOptions{Keep: 1, KeepCommits: []CommitRef{{"toy", commits[0]}}})
	if err != nil {
		t.Fatal(err)
	}
	ga := res.Artifacts[0]
	if len(ga.Problems) != 0 || len(ga.Deleted) != 2 || ga.FreedBytes <= 0 {
		t.Fatalf("gc: %+v", ga)
	}
	for _, c := range []string{commits[0], commits[3]} {
		if _, err := st.Lookup("toy", c); err != nil {
			t.Fatalf("%s should be kept: %v", c, err)
		}
	}
	for _, c := range []string{commits[1], commits[2]} {
		if _, err := st.Lookup("toy", c); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s should be deleted: %v", c, err)
		}
	}
	if cur, _ := st.Current("toy"); cur.Commit != commits[3] {
		t.Fatal("current moved")
	}
	// the symlink target outside the store is untouched
	if _, err := os.Stat(filepath.Join(outside, "precious")); err != nil {
		t.Fatalf("gc followed a symlink out of the store: %v", err)
	}
	if fi, _ := os.Stat(outside); fi.Mode().Perm() != 0o700 && fi.Mode().Perm() != 0o755 && fi.Mode().Perm() != 0o750 {
		t.Logf("outside dir mode %v", fi.Mode().Perm())
	}
	// typo in --keep-commit deletes nothing
	if _, err := st.GC(GCOptions{Keep: 1, KeepCommits: []CommitRef{{"toy", strings.Repeat("e", 40)}}}); err == nil {
		t.Fatal("unknown named commit must be an error")
	}
	if _, err := st.GC(GCOptions{Keep: -1}); err == nil {
		t.Fatal("negative keep must fail")
	}
	// Rebuild a collected commit: same digest, pointer untouched.
	old, _ := os.ReadFile(st.descPath("toy", commits[1]))
	want, err := labext.DecodeDescriptor(old)
	if err != nil {
		t.Fatal(err)
	}
	b, err := st.Rebuild(context.Background(), "toy", commits[1])
	if err != nil {
		t.Fatal(err)
	}
	if b.Descriptor.Digest != want.Digest {
		t.Fatalf("rebuild digest %s != %s", b.Descriptor.Digest, want.Digest)
	}
	if err := labext.VerifyDigest(b.Dir); err != nil {
		t.Fatal(err)
	}
	if cur, _ := st.Current("toy"); cur.Commit != commits[3] {
		t.Fatal("rebuild moved the pointer")
	}
}

func TestRebuildDetectsDifferentDigest(t *testing.T) {
	y := newToy(t)
	c := y.push("one")
	st := openStore(t)
	sync(t, st, y.def(t), SyncOptions{})
	time.Sleep(1100 * time.Millisecond)
	y.write("n.txt", "x")
	y.push("two")
	time.Sleep(1100 * time.Millisecond)
	sync(t, st, y.def(t), SyncOptions{})
	if _, err := st.GC(GCOptions{Keep: 1}); err != nil {
		t.Fatal(err)
	}
	// Corrupt the recorded digest so the rebuild cannot match it.
	dp := st.descPath("toy", c)
	data, _ := os.ReadFile(dp)
	d, _ := labext.DecodeDescriptor(data)
	d.Digest = labext.DigestPrefix + strings.Repeat("0", 64)
	enc, _ := d.Encode()
	if err := os.WriteFile(dp, enc, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Rebuild(context.Background(), "toy", c); !errors.Is(err, labext.ErrDigestMismatch) {
		t.Fatalf("want ErrDigestMismatch, got %v", err)
	}
	if _, err := st.Lookup("toy", c); !errors.Is(err, ErrNotFound) {
		t.Fatal("mismatching rebuild must not leave a bundle")
	}
}

func TestStoreLock(t *testing.T) {
	st := openStore(t)
	un, err := st.lock(nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.lock(nil); !errors.Is(err, ErrBusy) {
		t.Fatalf("want ErrBusy, got %v", err)
	}
	if _, err := st.GC(GCOptions{}); !errors.Is(err, ErrBusy) {
		t.Fatalf("gc should be busy: %v", err)
	}
	un()
	if un2, err := st.lock(nil); err != nil {
		t.Fatal(err)
	} else {
		un2()
	}
}

func tarOf(t *testing.T, build func(w *tar.Writer)) *bytes.Buffer {
	var buf bytes.Buffer
	w := tar.NewWriter(&buf)
	build(w)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return &buf
}

func TestExtractTarCannotEscape(t *testing.T) {
	outside := t.TempDir()
	dir := t.TempDir()
	// a symlink pointing outside, then a file written "through" it
	buf := tarOf(t, func(w *tar.Writer) {
		_ = w.WriteHeader(&tar.Header{Name: "l", Typeflag: tar.TypeSymlink, Linkname: outside})
		_ = w.WriteHeader(&tar.Header{Name: "l/pwned", Typeflag: tar.TypeReg, Mode: 0o644, Size: 1})
		_, _ = w.Write([]byte("x"))
	})
	if err := extractTar(buf, dir); err == nil {
		t.Fatal("writing through an escaping symlink must fail")
	}
	if _, err := os.Stat(filepath.Join(outside, "pwned")); err == nil {
		t.Fatal("file escaped the bundle")
	}
	for _, name := range []string{"../evil", "/abs"} {
		buf := tarOf(t, func(w *tar.Writer) {
			_ = w.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: 1})
			_, _ = w.Write([]byte("x"))
		})
		if err := extractTar(buf, t.TempDir()); err == nil {
			t.Fatalf("%q must be rejected", name)
		}
	}
	// modes normalise
	d2 := t.TempDir()
	buf = tarOf(t, func(w *tar.Writer) {
		_ = w.WriteHeader(&tar.Header{Name: "a/x.sh", Typeflag: tar.TypeReg, Mode: 0o700, Size: 0})
		_ = w.WriteHeader(&tar.Header{Name: "a/y", Typeflag: tar.TypeReg, Mode: 0o600, Size: 0})
	})
	if err := extractTar(buf, d2); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(filepath.Join(d2, "a/x.sh")); fi.Mode().Perm() != 0o755 {
		t.Fatalf("exec mode %v", fi.Mode().Perm())
	}
	if fi, _ := os.Stat(filepath.Join(d2, "a/y")); fi.Mode().Perm() != 0o644 {
		t.Fatalf("plain mode %v", fi.Mode().Perm())
	}
}

func TestRemoveTreeRefusesSymlink(t *testing.T) {
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "f"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	ln := filepath.Join(t.TempDir(), "ln")
	if err := os.Symlink(outside, ln); err != nil {
		t.Fatal(err)
	}
	if err := removeTree(ln); err == nil {
		t.Fatal("must refuse a symlink")
	}
	if _, err := os.Stat(filepath.Join(outside, "f")); err != nil {
		t.Fatal("target was touched")
	}
}

func TestParseCommitRef(t *testing.T) {
	if r, err := ParseCommitRef("toy@abcdef1"); err != nil || r.Name != "toy" || r.Commit != "abcdef1" {
		t.Fatalf("%+v %v", r, err)
	}
	for _, bad := range []string{"toy", "@abc", "toy@", "Bad Name@abc"} {
		if _, err := ParseCommitRef(bad); err == nil {
			t.Fatalf("%q should fail", bad)
		}
	}
}
