// bu-cloud runs Browser Use Cloud agents and manages cloud browsers.
package main

import (
	"context"
	"github.com/nickstrad/lab-tools/bu-cloud/internal/browseruse"
	"github.com/nickstrad/lab-tools/bu-cloud/internal/cli"
	"github.com/nickstrad/lab-tools/bu-cloud/internal/cloud"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := cli.Run(ctx, os.Args[1:], os.Stdout, os.Stderr, os.Getenv, func(key, base string) (*cloud.Service, error) {
		if base == "" {
			base = browseruse.APIBase
		}
		c, err := browseruse.New(key, base, &http.Client{})
		if err != nil {
			return nil, err
		}
		return cloud.New(c, 2*time.Second, 60*time.Second), nil
	})
	stop()
	os.Exit(code)
}
