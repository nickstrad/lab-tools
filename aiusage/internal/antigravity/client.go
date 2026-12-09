package antigravity

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/nickstrad/lab-tools/aiusage/internal/command"
	"github.com/nickstrad/lab-tools/aiusage/internal/domain"
	"time"
)

type Client struct{ Run command.Runner }

func (c Client) Fetch(ctx context.Context) ([]domain.Row, error) {
	b, e := c.Run(ctx, "agy", "usage", "--json")
	if e != nil {
		return nil, e
	}
	return Parse(b)
}
func Parse(b []byte) ([]domain.Row, error) {
	var v struct {
		Status  string `json:"status"`
		Command struct {
			Name string `json:"name"`
			Data struct {
				Groups []struct {
					Name    string `json:"name"`
					Buckets []struct {
						Window    string   `json:"window"`
						Remaining *float64 `json:"remaining_fraction"`
						Reset     string   `json:"reset_time"`
					} `json:"buckets"`
				} `json:"groups"`
			} `json:"data"`
		} `json:"command"`
	}
	invalid := errors.New("invalid Antigravity usage response")
	if json.Unmarshal(b, &v) != nil || v.Status != "SUCCESS" || v.Command.Name != "usage" || len(v.Command.Data.Groups) == 0 || len(v.Command.Data.Groups) > 32 {
		return nil, invalid
	}
	rows := []domain.Row{}
	seen := map[string]bool{}
	for _, g := range v.Command.Data.Groups {
		if g.Name == "" || len(g.Buckets) == 0 || len(g.Buckets) > 16 {
			return nil, invalid
		}
		for _, w := range g.Buckets {
			if w.Remaining == nil || *w.Remaining < 0 || *w.Remaining > 1 || (w.Window != "weekly" && w.Window != "5h") {
				return nil, invalid
			}
			scope := g.Name + " / " + w.Window
			if seen[scope] {
				return nil, invalid
			}
			seen[scope] = true
			reset := w.Reset
			if reset != "" {
				t, e := time.Parse(time.RFC3339Nano, reset)
				if e != nil {
					return nil, invalid
				}
				if t.Unix() <= 0 {
					reset = ""
				}
			}
			r, e := domain.Percent("Antigravity", scope, 100*(1-*w.Remaining), reset)
			if e != nil {
				return nil, invalid
			}
			rows = append(rows, r)
		}
	}
	return rows, nil
}
