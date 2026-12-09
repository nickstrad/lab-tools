// Package elevenlabs reads quota and billing amounts without generating audio.
package elevenlabs

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/nickstrad/lab-tools/aiusage/internal/domain"
	"github.com/nickstrad/lab-tools/aiusage/internal/httpfetch"
)

const Endpoint = "https://api.elevenlabs.io/v1/user/subscription"

type Client struct{ HTTP httpfetch.Client }

func (c Client) Fetch(ctx context.Context) ([]domain.Row, error) {
	b, err := c.HTTP.Get(ctx)
	if err != nil {
		return nil, err
	}
	return Parse(b)
}

func Parse(b []byte) ([]domain.Row, error) {
	var v struct {
		Used    *int64 `json:"character_count"`
		Limit   *int64 `json:"character_limit"`
		Reset   *int64 `json:"next_character_count_reset_unix"`
		Overage *struct {
			Amount   string `json:"amount"`
			Currency string `json:"currency"`
		} `json:"current_overage"`
		Invoice *struct {
			Cents *int64 `json:"amount_due_cents"`
		} `json:"next_invoice"`
		Currency string `json:"currency"`
	}
	invalid := errors.New("invalid ElevenLabs subscription response")
	if json.Unmarshal(b, &v) != nil || v.Used == nil || v.Limit == nil || *v.Used < 0 || *v.Limit < 0 || *v.Used > 1<<53 || *v.Limit > 1<<53 {
		return nil, invalid
	}
	d := domain.Data{Provider: "ElevenLabs", Scope: "subscription credits", Unit: "credits", Used: domain.Number(float64(*v.Used)), Limit: domain.Number(float64(*v.Limit)), Remaining: domain.Number(math.Max(0, float64(*v.Limit-*v.Used))), Status: "available"}
	if v.Reset != nil && *v.Reset != 0 {
		if *v.Reset < 0 || *v.Reset > 253402300799 {
			return nil, invalid
		}
		d.ResetAt = time.Unix(*v.Reset, 0).UTC().Format(time.RFC3339)
	}
	quota, err := domain.New(d)
	if err != nil {
		return nil, invalid
	}
	rows := []domain.Row{quota}
	if v.Overage == nil {
		rows = append(rows, domain.Unavailable("ElevenLabs", "current overage", "billing amount absent from subscription response"))
	} else if strings.ToLower(v.Overage.Currency) != "usd" {
		rows = append(rows, domain.Unavailable("ElevenLabs", "current overage", "billing currency is not USD; no currency conversion performed"))
	} else {
		amount, err := strconv.ParseFloat(v.Overage.Amount, 64)
		if err != nil {
			return nil, invalid
		}
		r, err := domain.New(domain.Data{Provider: "ElevenLabs", Scope: "current overage", Unit: "USD", Used: domain.Number(amount), Status: "available", Reason: "overage only; excludes subscription fee"})
		if err != nil {
			return nil, invalid
		}
		rows = append(rows, r)
	}
	if v.Invoice != nil {
		if v.Invoice.Cents == nil || *v.Invoice.Cents < 0 || *v.Invoice.Cents > 1<<53 {
			return nil, invalid
		}
		if strings.ToLower(v.Currency) != "usd" {
			rows = append(rows, domain.Unavailable("ElevenLabs", "next invoice due", "billing currency is not USD; no currency conversion performed"))
		} else {
			r, err := domain.New(domain.Data{Provider: "ElevenLabs", Scope: "next invoice due", Unit: "USD", Used: domain.Number(float64(*v.Invoice.Cents) / 100), Status: "available", Reason: "upcoming invoice amount, not current-period spend"})
			if err != nil {
				return nil, invalid
			}
			rows = append(rows, r)
		}
	}
	return rows, nil
}
