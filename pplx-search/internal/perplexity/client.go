// Package perplexity adapts the Perplexity HTTP search API.
package perplexity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/nickstrad/lab-tools/pplx-search/internal/domain"
)

const Endpoint = "https://api.perplexity.ai/search"

func New(key string, client *http.Client, endpoint string, backoff time.Duration) *Client {
	if client == nil {
		panic("perplexity: nil HTTP client")
	}
	return &Client{http: client, key: key, endpoint: endpoint, backoff: backoff}
}

type Client struct {
	http     *http.Client
	key      string
	endpoint string
	backoff  time.Duration
}

func (c *Client) Search(ctx context.Context, q domain.Query) ([]domain.Hit, error) {
	q.AssertValid()
	payload, err := json.Marshal(struct {
		Query      string   `json:"query"`
		MaxResults int      `json:"max_results"`
		Domains    []string `json:"search_domain_filter,omitempty"`
	}{q.Text(), q.Count(), q.Domains()})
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
		req.Header.Set("Authorization", "Bearer "+c.key)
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
		body, err := io.ReadAll(io.LimitReader(resp.Body, (8<<20)+1))
		resp.Body.Close()
		if err != nil || len(body) > 8<<20 {
			return nil, errors.New("invalid search API response")
		}
		return ParseResults(body)
	}
	return nil, errors.New("search request failed")
}

// ParseResults treats all upstream data as untrusted and returns only validated hits.
func ParseResults(body []byte) ([]domain.Hit, error) {
	var response struct {
		Results []struct {
			Title   string `json:"title"`
			URL     string `json:"url"`
			Snippet string `json:"snippet"`
		} `json:"results"`
	}
	invalid := errors.New("invalid search API response")
	if json.Unmarshal(body, &response) != nil || response.Results == nil {
		return nil, invalid
	}
	hits := make([]domain.Hit, 0, len(response.Results))
	for _, r := range response.Results {
		h, err := domain.NewHit(r.Title, r.URL, r.Snippet)
		if err != nil {
			return nil, invalid
		}
		hits = append(hits, h)
	}
	return hits, nil
}
