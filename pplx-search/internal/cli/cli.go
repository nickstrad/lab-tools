// Package cli translates flags/stdin into shared search service calls.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/nickstrad/lab-tools/pplx-search/internal/domain"
	"github.com/nickstrad/lab-tools/pplx-search/internal/httpapi"
	"github.com/nickstrad/lab-tools/pplx-search/internal/search"
)

type Factory func(key string) *search.Service
type ServeFunc func(context.Context, string, http.Handler) error

type domains []string

func (d *domains) String() string { return strings.Join(*d, ",") }
func (d *domains) Set(s string) error {
	s = strings.TrimSpace(s)
	if s == "" {
		return errors.New("domain must not be empty")
	}
	*d = append(*d, s)
	return nil
}

func Run(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer, getenv func(string) string, factory Factory, serve ServeFunc) int {
	server := len(args) > 0 && args[0] == "serve"
	if server {
		args = args[1:]
	}
	flags := flag.NewFlagSet("pplx-search", flag.ContinueOnError)
	flags.SetOutput(errOut)
	key, addr := "", "127.0.0.1:8080"
	count := 10
	var filter domains
	var asJSON bool
	flags.StringVar(&key, "api-key", "", "API token (overrides PERPLEXITY_API_KEY)")
	if server {
		flags.StringVar(&addr, "addr", addr, "HTTP listen address")
	} else {
		flags.IntVar(&count, "n", 10, "maximum results (clamped to 1–10)")
		flags.IntVar(&count, "max-results", 10, "maximum results (alias for -n)")
		flags.Var(&filter, "domain", "restrict to a domain (repeatable)")
		flags.BoolVar(&asJSON, "json", false, "print a JSON array")
	}
	flags.Usage = func() {
		if server {
			fmt.Fprintln(errOut, "Usage: pplx-search serve [--addr address] [--api-key token]")
		} else {
			fmt.Fprintln(errOut, "Usage: pplx-search [flags] <query words...>\nWith no query arguments, read the query from piped stdin.\nUse pplx-search serve --help for HTTP server mode.")
		}
		fmt.Fprintln(errOut, "API key: --api-key overrides PERPLEXITY_API_KEY. A flag value is visible in shell history and the process list, so env is the better default on a shared machine.")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	fail := func(err error) int { fmt.Fprintln(errOut, "pplx-search:", err); return 1 }
	flagKey := false
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "api-key" {
			flagKey = true
		}
	})
	if !flagKey {
		key = getenv("PERPLEXITY_API_KEY")
	}
	if strings.TrimSpace(key) == "" {
		return fail(errors.New("an API key is required (--api-key or PERPLEXITY_API_KEY)"))
	}
	if server {
		if len(flags.Args()) != 0 {
			return fail(errors.New("serve does not accept query arguments"))
		}
		if err := serve(ctx, addr, httpapi.Handler(factory(key))); err != nil {
			return fail(errors.New("HTTP server failed (check listen address)"))
		}
		return 0
	}
	text := strings.Join(flags.Args(), " ")
	if len(flags.Args()) == 0 && in != nil {
		data, err := io.ReadAll(in)
		if err != nil {
			return fail(errors.New("could not read query from stdin"))
		}
		text = string(data)
	}
	q, err := domain.NewQuery(text, count, filter)
	if err != nil {
		return fail(err)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	response, err := factory(key).Search(ctx, q)
	if err != nil {
		return fail(err)
	}
	if asJSON {
		err = json.NewEncoder(out).Encode(response.Hits())
	} else {
		for i, h := range response.Hits() {
			if _, err = fmt.Fprintf(out, "%d. %s\n   %s\n   %s\n\n", i+1, h.Title(), h.URL(), h.Snippet()); err != nil {
				break
			}
		}
	}
	if err != nil {
		return fail(errors.New("could not write results"))
	}
	return 0
}
