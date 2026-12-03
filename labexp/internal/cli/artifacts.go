package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Read at most the last MiB per stream so large logs stay bounded.
const maxLogTailBytes = 1 << 20

func readRunLogs(artifactRoot, runDir string, lines int, jsonMode bool) (any, error) {
	path, err := filepath.Rel(artifactRoot, runDir)
	if err != nil || path == "." || !filepath.IsLocal(path) {
		return nil, fmt.Errorf("run directory is outside the artifact root")
	}
	root, err := os.OpenRoot(artifactRoot)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	result := map[string]string{"stdout": "", "stderr": ""}
	found := false
	for _, stream := range []string{"stdout", "stderr"} {
		text, err := readLogTail(root, filepath.Join(path, stream+".log"), lines)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		found = true
		result[stream] = text
	}
	if !found {
		return nil, fmt.Errorf("no logs in %s", runDir)
	}
	if jsonMode {
		return result, nil
	}
	stdout, stderr := result["stdout"], result["stderr"]
	if stdout != "" && stderr != "" && !strings.HasSuffix(stdout, "\n") {
		stdout += "\n"
	}
	return strings.TrimSuffix(stdout+stderr, "\n"), nil
}

func readLogTail(root *os.Root, path string, lines int) (string, error) {
	info, err := root.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("log is not a regular file: %s", path)
	}
	file, err := root.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	start := max(info.Size()-maxLogTailBytes, 0)
	data, err := io.ReadAll(io.NewSectionReader(file, start, maxLogTailBytes))
	if err != nil {
		return "", err
	}
	end := len(bytes.TrimSuffix(data, []byte("\n")))
	for range lines {
		index := bytes.LastIndexByte(data[:end], '\n')
		if index < 0 {
			return string(data), nil
		}
		end = index
	}
	return string(data[end+1:]), nil
}

func (c *command) backupFailure(ctx context.Context, artifactDir string) error {
	dir, err := os.MkdirTemp("", "labexp-backup-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	archive := filepath.Join(dir, "labexp-run-"+filepath.Base(artifactDir)+".tar.gz")
	tar := exec.CommandContext(ctx, "tar", "-czf", archive, "-C", artifactDir, ".")
	tar.Stderr = c.stderr
	if err := tar.Run(); err != nil {
		return fmt.Errorf("archive failure artifacts: %w", err)
	}
	backup := exec.CommandContext(ctx, "artifact-backup", "backup", archive)
	backup.Stdout, backup.Stderr = c.stderr, c.stderr
	if err := backup.Run(); err != nil {
		return fmt.Errorf("back up failure artifacts: %w", err)
	}
	return nil
}
