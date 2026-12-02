// sstate owns shared_state coordination data in SQLite: plans of chunks,
// leases on chunks, and an append-only event log.
package main

import (
	"context"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/nickstrad/lab-tools/sstate/internal/cli"
	"github.com/nickstrad/lab-tools/sstate/internal/coord"
	"github.com/nickstrad/lab-tools/sstate/internal/sqlite"
)

func open(ctx context.Context, dir string, create bool) (cli.Backend, error) {
	if create {
		return sqlite.Init(ctx, dir)
	}
	return sqlite.Open(ctx, dir)
}

func main() {
	var in io.Reader
	if info, err := os.Stdin.Stat(); err == nil && info.Mode()&os.ModeCharDevice == 0 {
		in = os.Stdin
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := cli.Run(ctx, os.Args[1:], cli.Deps{
		Open:         open,
		Query:        sqlite.Query,
		Clock:        coord.SystemClock{},
		Getenv:       os.Getenv,
		Stdin:        in,
		Stdout:       os.Stdout,
		Stderr:       os.Stderr,
		DirFS:        os.DirFS,
		ReadFile:     os.ReadFile,
		WriteFile:    cli.AtomicWriteFile,
		PollInterval: 2 * time.Second,
	})
	stop()
	os.Exit(code)
}
