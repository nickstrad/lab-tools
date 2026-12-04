package labext

import (
	"bufio"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

const maxSeedsFile = 4 << 20

// ParseSeeds checks one pinned-seed file (V3). Each line is blank, a "#"
// comment, or "<int64> [note]". The note is optional: mini-gateway pins bare
// seeds. The error names name:line.
func ParseSeeds(name string, r io.Reader) error {
	sc := bufio.NewScanner(io.LimitReader(r, maxSeedsFile))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	line := 0
	for sc.Scan() {
		line++
		t := strings.TrimSpace(sc.Text())
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		first, _, _ := strings.Cut(t, " ")
		first, _, _ = strings.Cut(first, "\t")
		if _, err := strconv.ParseInt(first, 10, 64); err != nil {
			return fmt.Errorf("%s:%d: seed %q is not a base-10 int64 (want \"<int64> <note>\")", name, line, first)
		}
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("%s:%d: %w", name, line+1, err)
	}
	return nil
}

// CheckSeeds walks the tree at root and checks every testdata/seeds.txt. It
// returns the paths checked, or the first failure naming file:line. Symlinks
// are not followed.
func CheckSeeds(root string) ([]string, error) {
	var checked []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if path.Base(rel) != "seeds.txt" || path.Base(path.Dir(rel)) != "testdata" {
			return nil
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		perr := ParseSeeds(rel, f)
		cerr := f.Close()
		if perr != nil {
			return perr
		}
		if cerr != nil {
			return cerr
		}
		checked = append(checked, rel)
		return nil
	})
	return checked, err
}
