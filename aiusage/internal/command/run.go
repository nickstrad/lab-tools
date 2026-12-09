// Package command adapts read-only installed usage commands. No shell is used.
package command

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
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
func Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	child, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	cmd := exec.CommandContext(child, name, args...)
	var out boundedBuffer
	cmd.Stdout = &out // stderr is discarded; it can contain auth URLs or tokens.
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		return nil, errors.New("usage CLI unavailable or failed; check installation, login and timeout")
	}
	return out.data.Bytes(), nil
}
