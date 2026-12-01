// pplx-search queries the Perplexity search API.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

const endpoint = "https://api.perplexity.ai/search"

type result struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet"`
}

type domains []string

func (d *domains) String() string { return strings.Join(*d, ",") }
func (d *domains) Set(value string) error {
	value = strings.TrimSpace(value)
	if value == "" {
		return errors.New("domain must not be empty")
	}
	*d = append(*d, value)
	return nil
}

type apiClient struct {
	http     *http.Client
	endpoint string
	backoff  time.Duration
}

func (c apiClient) search(ctx context.Context, key, query string, count int, filter []string) ([]result, error) {
	payload, err := json.Marshal(struct {
		Query      string   `json:"query"`
		MaxResults int      `json:"max_results"`
		Domains    []string `json:"search_domain_filter,omitempty"`
	}{query, count, filter})
	if err != nil {
		return nil, errors.New("could not encode search request")
	}
	// Reject redirects even when the destination shares the original host: neither
	// the bearer token nor a query should be forwarded to another endpoint.
	client := *c.http
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	for attempt := 0; attempt < 2; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(payload))
		if err != nil {
			return nil, errors.New("could not create search request")
		}
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			// Transport errors can include URLs or credentials; do not echo them.
			return nil, errors.New("search request failed (network error or timeout)")
		}
		retry := resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 && resp.StatusCode <= 599
		if retry && attempt == 0 {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
			timer := time.NewTimer(c.backoff)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, errors.New("search request canceled")
			case <-timer.C:
			}
			continue
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			// Do not echo response bodies, status text, or redirect locations.
			return nil, fmt.Errorf("search API returned HTTP %d", resp.StatusCode)
		}
		var response struct {
			Results []result `json:"results"`
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, (8<<20)+1))
		resp.Body.Close()
		if err != nil || len(body) > 8<<20 || json.Unmarshal(body, &response) != nil {
			return nil, errors.New("invalid search API response")
		}
		if response.Results == nil {
			return nil, errors.New("invalid search API response")
		}
		for _, r := range response.Results {
			if strings.TrimSpace(r.URL) == "" {
				return nil, errors.New("invalid search API response")
			}
		}
		return response.Results, nil
	}
	return nil, errors.New("search request failed")
}

func run(args []string, in io.Reader, out, errOut io.Writer, getenv func(string) string, client apiClient) int {
	flags := flag.NewFlagSet("pplx-search", flag.ContinueOnError)
	flags.SetOutput(errOut)
	count := 10
	var filter domains
	var asJSON bool
	flags.IntVar(&count, "n", 10, "maximum results (clamped to 1–10)")
	flags.IntVar(&count, "max-results", 10, "maximum results (alias for -n)")
	flags.Var(&filter, "domain", "restrict to a domain (repeatable)")
	flags.BoolVar(&asJSON, "json", false, "print a JSON array")
	flags.Usage = func() {
		fmt.Fprintln(errOut, "Usage: pplx-search [flags] <query words...>\nWith no query arguments, read the query from piped stdin.")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	fail := func(err error) int { fmt.Fprintln(errOut, "pplx-search:", err); return 1 }
	key := getenv("PERPLEXITY_API_KEY")
	if strings.TrimSpace(key) == "" {
		return fail(errors.New("PERPLEXITY_API_KEY is required"))
	}
	query := strings.TrimSpace(strings.Join(flags.Args(), " "))
	if len(flags.Args()) == 0 && in != nil {
		data, err := io.ReadAll(in)
		if err != nil {
			return fail(errors.New("could not read query from stdin"))
		}
		query = strings.TrimSpace(string(data))
	}
	if query == "" {
		return fail(errors.New("a query is required (arguments or piped stdin)"))
	}
	if count < 1 {
		count = 1
	}
	if count > 10 {
		count = 10
	}
	// Bound the entire operation, including the retry and its backoff.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	results, err := client.search(ctx, key, query, count, filter)
	if err != nil {
		return fail(err)
	}
	if asJSON {
		err = json.NewEncoder(out).Encode(results)
	} else {
		for i, r := range results {
			if _, err = fmt.Fprintf(out, "%d. %s\n   %s\n   %s\n\n", i+1, r.Title, r.URL, r.Snippet); err != nil {
				break
			}
		}
	}
	if err != nil {
		return fail(errors.New("could not write results"))
	}
	return 0
}

func main() {
	var in io.Reader
	if info, err := os.Stdin.Stat(); err == nil && info.Mode()&os.ModeCharDevice == 0 {
		in = os.Stdin
	}
	os.Exit(run(os.Args[1:], in, os.Stdout, os.Stderr, os.Getenv, apiClient{
		http: &http.Client{Timeout: 30 * time.Second}, endpoint: endpoint, backoff: 250 * time.Millisecond,
	}))
}
