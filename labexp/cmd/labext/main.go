package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/nickstrad/lab-tools/labexp/internal/labext/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := cli.Run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}
