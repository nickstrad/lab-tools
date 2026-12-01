// pplx-search queries the Perplexity search API or serves it over HTTP.
package main

import (
	"context"
	"io"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/nickstrad/lab-tools/pplx-search/internal/cli"
	"github.com/nickstrad/lab-tools/pplx-search/internal/httpapi"
	"github.com/nickstrad/lab-tools/pplx-search/internal/perplexity"
	"github.com/nickstrad/lab-tools/pplx-search/internal/search"
)

func main() {
	var in io.Reader
	if info, err := os.Stdin.Stat(); err == nil && info.Mode()&os.ModeCharDevice == 0 {
		in = os.Stdin
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := cli.Run(ctx, os.Args[1:], in, os.Stdout, os.Stderr, os.Getenv, func(key string) *search.Service {
		return search.New(perplexity.New(key, &http.Client{Timeout: 30 * time.Second}, perplexity.Endpoint, 250*time.Millisecond))
	}, httpapi.Serve)
	stop()
	os.Exit(code)
}
