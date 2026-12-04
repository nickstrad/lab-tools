package labext

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// ErrDigestMismatch is wrapped when a bundle's bytes do not match its digest.
var ErrDigestMismatch = errors.New("bundle digest mismatch")

// DigestPrefix starts every digest string.
const DigestPrefix = "sha256:"

// TreeDigest computes the bundle digest of dir.
//
// The digest is sha256 over a canonical listing of every entry of the tree
// except the root artifact.json, one line per entry, sorted by slash-separated
// relative path (byte order):
//
//	file <mode> <sha256 of contents> <quoted path>
//	symlink <quoted target> <quoted path>
//
// <mode> is the permission bits with all write bits cleared, as four octal
// digits, so a read-only bundle and a freshly extracted tree digest the same.
// Symlinks are never followed. Directories are implied by the paths of their
// files; empty directories do not count. Any other file type (device, socket,
// pipe) is an error. Paths and targets are Go-quoted (strconv.Quote).
func TreeDigest(dir string) (string, error) {
	type entry struct{ path, line string }
	var entries []entry
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		if rel == "." || d.IsDir() {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if rel == DescriptorFile {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			entries = append(entries, entry{rel, fmt.Sprintf("symlink %s %s\n", strconv.Quote(target), strconv.Quote(rel))})
		case info.Mode().IsRegular():
			sum, err := fileSum(p)
			if err != nil {
				return err
			}
			entries = append(entries, entry{rel, fmt.Sprintf("file %04o %s %s\n", info.Mode().Perm()&^0o222, sum, strconv.Quote(rel))})
		default:
			return fmt.Errorf("%s: unsupported file type %s", rel, info.Mode().Type())
		}
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("digest %s: %w", dir, err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].path < entries[j].path })
	h := sha256.New()
	for _, e := range entries {
		_, _ = io.WriteString(h, e.line)
	}
	return DigestPrefix + hex.EncodeToString(h.Sum(nil)), nil
}

func fileSum(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	_, copyErr := io.Copy(h, f)
	closeErr := f.Close()
	if copyErr != nil {
		return "", copyErr
	}
	if closeErr != nil {
		return "", closeErr
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// VerifyDigest recomputes the digest of the bundle at dir and compares it
// with the one in its artifact.json. A mismatch wraps ErrDigestMismatch.
func VerifyDigest(dir string) error {
	data, err := os.ReadFile(filepath.Join(dir, DescriptorFile))
	if err != nil {
		return fmt.Errorf("verify digest: %w", err)
	}
	desc, err := DecodeDescriptor(data)
	if err != nil {
		return fmt.Errorf("verify digest %s: %w", dir, err)
	}
	got, err := TreeDigest(dir)
	if err != nil {
		return err
	}
	if got != desc.Digest {
		return fmt.Errorf("%w: %s records %s but the tree digests to %s", ErrDigestMismatch, dir, desc.Digest, got)
	}
	return nil
}

// ParseDigest returns the hex part of a digest string.
func ParseDigest(s string) (string, bool) {
	if !digestRE.MatchString(s) {
		return "", false
	}
	return strings.TrimPrefix(s, DigestPrefix), true
}
