package local

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
)

// prepareWorkspace resolves the execution working directory. When
// cmd.WritableWorkspace is true, it creates an isolated temporary directory
// (copying the source workspace when configured, skipping .git) so the user's
// checkout is never mutated directly. The returned cleanup function removes the
// temporary directory when created.
func prepareWorkspace(repo domain.Repo, cmd domain.CommandSpec, tempRoot string) (workDir string, copyRoot string, cleanup func() error, err error) {
	noop := func() error { return nil }

	baseDir := resolveBaseWorkDir(repo.LocalPath, cmd.WorkDir)
	if !cmd.WritableWorkspace {
		if baseDir == "" {
			cwd, err := os.Getwd()
			if err != nil {
				return "", "", noop, fmt.Errorf("resolve working directory: %w", err)
			}
			return cwd, cwd, noop, nil
		}
		return baseDir, baseDir, noop, nil
	}

	if tempRoot != "" {
		if err := os.MkdirAll(tempRoot, 0o750); err != nil {
			return "", "", noop, fmt.Errorf("create workspace temp root %q: %w", tempRoot, err)
		}
	}
	tmpDir, err := os.MkdirTemp(tempRoot, "labexp-work-*")
	if err != nil {
		return "", "", noop, fmt.Errorf("create writable workspace: %w", err)
	}
	cleanupFn := func() error {
		return os.RemoveAll(tmpDir)
	}

	// If neither repo.LocalPath nor cmd.WorkDir is set, run in the clean empty temp dir.
	if repo.LocalPath == "" && cmd.WorkDir == "" {
		return tmpDir, tmpDir, cleanupFn, nil
	}

	srcRoot := baseDir
	relSubdir := ""
	if repo.LocalPath != "" && cmd.WorkDir != "" && !filepath.IsAbs(cmd.WorkDir) {
		srcRoot = repo.LocalPath
		relSubdir = cmd.WorkDir
	}

	if err := copyWorkspace(srcRoot, tmpDir); err != nil {
		_ = cleanupFn()
		return "", "", noop, fmt.Errorf("copy workspace %q -> %q: %w", srcRoot, tmpDir, err)
	}

	effectiveWorkDir := tmpDir
	if relSubdir != "" {
		candidate := filepath.Join(tmpDir, relSubdir)
		resolved, err := filepath.EvalSymlinks(candidate)
		if err != nil {
			_ = cleanupFn()
			return "", "", noop, fmt.Errorf("resolve command.work_dir %q: %w", cmd.WorkDir, err)
		}
		resolvedRoot, err := filepath.EvalSymlinks(tmpDir)
		if err != nil || !isSubpath(resolvedRoot, resolved) {
			_ = cleanupFn()
			return "", "", noop, fmt.Errorf("command.work_dir %q escapes workspace root", cmd.WorkDir)
		}
		effectiveWorkDir = resolved
	}
	return effectiveWorkDir, tmpDir, cleanupFn, nil
}

func resolveBaseWorkDir(repoLocalPath, cmdWorkDir string) string {
	if cmdWorkDir != "" {
		if filepath.IsAbs(cmdWorkDir) || repoLocalPath == "" {
			return cmdWorkDir
		}
		return filepath.Join(repoLocalPath, cmdWorkDir)
	}
	return repoLocalPath
}

// exportArtifacts copies any existing paths listed in exportPaths from workDir
// (or fallbackRoot if workDir is a subdirectory) into <artifactDir>/artifacts/.
// Missing export paths are skipped cleanly.
func exportArtifacts(workDir, fallbackRoot, artifactDir string, exportPaths []string) error {
	if len(exportPaths) == 0 {
		return nil
	}
	dst, err := os.OpenRoot(artifactDir)
	if err != nil {
		return fmt.Errorf("open artifact dir: %w", err)
	}
	defer dst.Close()
	if err := dst.MkdirAll("artifacts", 0o750); err != nil {
		return fmt.Errorf("create exported artifacts dir: %w", err)
	}
	src, err := os.OpenRoot(workDir)
	if err != nil {
		return fmt.Errorf("open export work dir: %w", err)
	}
	defer src.Close()
	var fallback *os.Root
	if fallbackRoot != "" && fallbackRoot != workDir {
		fallback, err = os.OpenRoot(fallbackRoot)
		if err != nil {
			return fmt.Errorf("open export workspace root: %w", err)
		}
		defer fallback.Close()
	}

	var errs []error
	for _, rawRel := range exportPaths {
		rel := filepath.Clean(rawRel)
		if rel == "." || !filepath.IsLocal(rel) {
			return fmt.Errorf("invalid export path %q", rawRel)
		}
		root := src
		info, err := root.Lstat(rel)
		if errors.Is(err, os.ErrNotExist) && fallback != nil {
			root = fallback
			info, err = root.Lstat(rel)
		}
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err == nil && info.Mode()&os.ModeSymlink == 0 {
			err = copyExport(root, dst, filepath.ToSlash(rel))
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("export path %q: %w", rawRel, err))
		}
	}
	return errors.Join(errs...)
}

// Export regular files and directories. Workspace symlinks are intentionally
// omitted so retained artifacts are independent of the source workspace.
func copyExport(src, dst *os.Root, rel string) error {
	return fs.WalkDir(src.FS(), rel, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		target := filepath.Join("artifacts", filepath.FromSlash(name))
		if entry.IsDir() {
			return dst.MkdirAll(target, 0o750)
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		if err := dst.MkdirAll(filepath.Dir(target), 0o750); err != nil {
			return err
		}
		return copyExportFile(src, dst, filepath.FromSlash(name), target)
	})
}

func copyExportFile(src, dst *os.Root, name, target string) error {
	in, err := src.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return nil
	}
	out, err := dst.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, info.Mode().Perm()|0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}

func isSubpath(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return false
	}
	return true
}

func copyWorkspace(srcDir, dstDir string) error {
	srcInfo, err := os.Stat(srcDir)
	if err != nil {
		return err
	}
	if !srcInfo.IsDir() {
		return fmt.Errorf("%q is not a directory", srcDir)
	}

	return filepath.WalkDir(srcDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(srcDir, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		if d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}

		dstPath := filepath.Join(dstDir, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		mode := info.Mode()

		switch {
		case d.IsDir():
			return os.MkdirAll(dstPath, mode.Perm()|0o700)
		case mode&os.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(target, dstPath)
		case mode.IsRegular():
			return copyFile(path, dstPath, mode.Perm()|0o600)
		default:
			// Skip sockets, FIFOs, device nodes.
			return nil
		}
	})
}

func copyFile(src, dst string, perm fs.FileMode) (retErr error) {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := in.Close(); cerr != nil && retErr == nil {
			retErr = cerr
		}
	}()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := out.Close(); cerr != nil && retErr == nil {
			retErr = cerr
		}
	}()

	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return nil
}
