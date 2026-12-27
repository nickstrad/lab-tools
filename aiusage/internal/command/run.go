// Package command adapts read-only installed usage commands. No shell is used.
package command

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const MaxOutput = 1 << 20

type Runner func(context.Context, string, ...string) ([]byte, error)
type boundedBuffer struct{ data bytes.Buffer }

func (b *boundedBuffer) Write(p []byte) (int, error) {
	if len(p) > MaxOutput-b.data.Len() {
		return 0, errors.New("command output exceeds bound")
	}
	return b.data.Write(p)
}

// Resolve finds a bare command name on PATH, then in the user-local bin
// directories where agy and muse install themselves. Scheduled jobs run with a
// minimal PATH that omits ~/.local/bin, so a PATH lookup alone misses them.
func Resolve(name string) string {
	if strings.ContainsRune(name, filepath.Separator) {
		return name
	}
	if p, e := exec.LookPath(name); e == nil {
		return p
	}
	for _, dir := range fallbackDirs() {
		p := filepath.Join(dir, name)
		if fi, e := os.Stat(p); e == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0111 != 0 {
			return p
		}
	}
	return name
}

func fallbackDirs() []string {
	dirs := []string{}
	if home, e := os.UserHomeDir(); e == nil && home != "" {
		dirs = append(dirs, filepath.Join(home, ".local", "bin"))
	}
	if root := "/root/.local/bin"; len(dirs) == 0 || dirs[0] != root {
		dirs = append(dirs, root)
	}
	return dirs
}

func Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	child, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	cmd := exec.CommandContext(child, Resolve(name), args...)
	var out boundedBuffer
	cmd.Stdout = &out // stderr is discarded; it can contain auth URLs or tokens.
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		return nil, errors.New("usage CLI unavailable or failed; check installation, login and timeout")
	}
	return out.data.Bytes(), nil
}
