package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/nickstrad/lab-tools/aiusage/internal/domain"
	"github.com/nickstrad/lab-tools/aiusage/internal/httpfetch"
	"time"
)

const Endpoint = "https://chatgpt.com/backend-api/wham/usage"

type Client struct{ HTTP httpfetch.Client }

func (c Client) Fetch(ctx context.Context) ([]domain.Row, error) {
	b, e := c.HTTP.Get(ctx)
	if e != nil {
		return nil, e
	}
	return Parse(b)
}
func Parse(b []byte) ([]domain.Row, error) {
	type window struct {
		Used    *float64 `json:"used_percent"`
		Seconds int64    `json:"limit_window_seconds"`
		Reset   *int64   `json:"reset_at"`
	}
	var v struct {
		Rate *struct {
			Primary   *window `json:"primary_window"`
			Secondary *window `json:"secondary_window"`
		} `json:"rate_limit"`
	}
	invalid := errors.New("invalid Codex usage response")
	if json.Unmarshal(b, &v) != nil || v.Rate == nil {
		return nil, invalid
	}
	rows := []domain.Row{}
	seen := map[string]bool{}
	for _, w := range []*window{v.Rate.Primary, v.Rate.Secondary} {
		if w == nil {
			continue
		}
		if w.Used == nil || w.Seconds <= 0 {
			return nil, invalid
		}
		scope := fmt.Sprintf("%ds", w.Seconds)
		if w.Seconds == 18000 {
			scope = "5h"
		}
		if w.Seconds == 604800 {
			scope = "weekly"
		}
		if seen[scope] {
			return nil, invalid
		}
		seen[scope] = true
		reset := ""
		if w.Reset != nil && *w.Reset > 0 {
			t := time.Unix(*w.Reset, 0).UTC()
			if t.Year() > 9999 {
				return nil, invalid
			}
			reset = t.Format(time.RFC3339)
		}
		r, e := domain.Percent("Codex", scope, *w.Used, reset)
		if e != nil {
			return nil, invalid
		}
		rows = append(rows, r)
	}
	if len(rows) == 0 {
		return nil, errors.New("Codex subscription endpoint returned no usage windows")
	}
	for _, scope := range []string{"5h", "weekly"} {
		if !seen[scope] {
			rows = append(rows, domain.Unavailable("Codex", scope, "subscription endpoint did not expose this window"))
		}
	}
	return rows, nil
}
