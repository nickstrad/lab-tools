// Package httpfetch performs bounded, redacted read-only requests.
package httpfetch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

const MaxBody = 1 << 20

type Client struct {
	HTTP                *http.Client
	URL, Token, Account string
	Claude              bool
	TokenHeader         string
}

func (c Client) Get(ctx context.Context) ([]byte, error) {
	if c.Token == "" {
		return nil, errors.New("credential unavailable; sign in with the owning CLI or supply the documented environment variable")
	}
	client := http.Client{Timeout: 12 * time.Second}
	if c.HTTP != nil {
		client = *c.HTTP
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.URL, nil)
	if err != nil {
		return nil, errors.New("could not construct usage request")
	}
	switch c.TokenHeader {
	case "":
		req.Header.Set("Authorization", "Bearer "+c.Token)
	case "X-Browser-Use-API-Key", "xi-api-key":
		req.Header.Set(c.TokenHeader, c.Token)
	default:
		return nil, errors.New("unsupported credential header")
	}
	req.Header.Set("Accept", "application/json")
	if c.Account != "" {
		req.Header.Set("ChatGPT-Account-Id", c.Account)
	}
	if c.Claude {
		req.Header.Set("anthropic-beta", "oauth-2025-04-20")
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("usage request failed (network, cancellation or timeout)")
	}
	if resp.StatusCode != http.StatusOK {
		if err := resp.Body.Close(); err != nil {
			return nil, errors.New("could not close usage response")
		}
		return nil, fmt.Errorf("usage endpoint returned HTTP %d", resp.StatusCode)
	}
	b, readErr := io.ReadAll(io.LimitReader(resp.Body, MaxBody+1))
	closeErr := resp.Body.Close()
	if readErr != nil || closeErr != nil || len(b) > MaxBody {
		return nil, errors.New("invalid or oversized usage response")
	}
	return b, nil
}
