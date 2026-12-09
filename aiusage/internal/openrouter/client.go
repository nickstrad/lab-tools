package openrouter

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/nickstrad/lab-tools/aiusage/internal/domain"
	"github.com/nickstrad/lab-tools/aiusage/internal/httpfetch"
	"math"
)

const Endpoint = "https://openrouter.ai/api/v1/key"

type Client struct {
	HTTP  httpfetch.Client
	Scope string
}

func (c Client) Fetch(ctx context.Context) ([]domain.Row, error) {
	b, e := c.HTTP.Get(ctx)
	if e != nil {
		return nil, e
	}
	return Parse(b, c.Scope)
}
func Parse(b []byte, scope string) ([]domain.Row, error) {
	var v struct {
		Data *struct {
			Usage     *float64 `json:"usage"`
			Limit     *float64 `json:"limit"`
			Remaining *float64 `json:"limit_remaining"`
			Reset     *string  `json:"limit_reset"`
		} `json:"data"`
	}
	invalid := errors.New("invalid OpenRouter usage response")
	if json.Unmarshal(b, &v) != nil || v.Data == nil || v.Data.Usage == nil {
		return nil, invalid
	}
	if *v.Data.Usage < 0 || math.IsInf(*v.Data.Usage, 0) || math.IsNaN(*v.Data.Usage) {
		return nil, invalid
	}
	d := domain.Data{Provider: "OpenRouter", Scope: scope, Unit: "USD", Used: v.Data.Usage, Limit: v.Data.Limit, Remaining: v.Data.Remaining, Status: "available"}
	if d.Limit != nil {
		if d.Remaining == nil || *d.Remaining > *d.Limit {
			return nil, invalid
		}
		d.Used = domain.Number(*d.Limit - *d.Remaining)
	} else if d.Remaining != nil {
		return nil, invalid
	}
	if v.Data.Reset != nil {
		switch *v.Data.Reset {
		case "daily", "weekly", "monthly":
			d.ResetCadence = *v.Data.Reset
		case "":
		default:
			return nil, invalid
		}
	}
	r, e := domain.New(d)
	if e != nil {
		return nil, invalid
	}
	return []domain.Row{r}, nil
}
