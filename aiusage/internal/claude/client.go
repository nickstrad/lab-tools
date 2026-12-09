package claude

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/nickstrad/lab-tools/aiusage/internal/domain"
	"github.com/nickstrad/lab-tools/aiusage/internal/httpfetch"
)

const Endpoint = "https://api.anthropic.com/api/oauth/usage"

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
		Used  *float64 `json:"utilization"`
		Reset string   `json:"resets_at"`
	}
	var v map[string]json.RawMessage
	invalid := errors.New("invalid Claude usage response")
	if json.Unmarshal(b, &v) != nil || v == nil {
		return nil, invalid
	}
	// Only decode known quota keys: unrelated new fields need not match window shape.
	rows := []domain.Row{}
	for _, key := range []string{"five_hour", "seven_day", "seven_day_sonnet", "seven_day_opus"} {
		raw, exists := v[key]
		if !exists && (key == "five_hour" || key == "seven_day") {
			return nil, invalid
		}
		var w *window
		if exists && json.Unmarshal(raw, &w) != nil {
			return nil, invalid
		}
		if w == nil {
			if key == "five_hour" || key == "seven_day" {
				rows = append(rows, domain.Unavailable("Claude", key, "subscription endpoint did not expose this window"))
			}
			continue
		}
		if w.Used == nil {
			return nil, invalid
		}
		r, e := domain.Percent("Claude", key, *w.Used, w.Reset)
		if e != nil {
			return nil, invalid
		}
		rows = append(rows, r)
	}
	return rows, nil
}
