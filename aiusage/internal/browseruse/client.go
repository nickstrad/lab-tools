// Package browseruse reads project balances from the official Cloud billing API.
package browseruse

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/nickstrad/lab-tools/aiusage/internal/domain"
	"github.com/nickstrad/lab-tools/aiusage/internal/httpfetch"
)

// Billing remains documented on v2; v4 is the agent/browser API, not billing.
const Endpoint = "https://api.browser-use.com/api/v2/billing/account"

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
		Total      *float64 `json:"totalCreditsBalanceUsd"`
		Monthly    *float64 `json:"monthlyCreditsBalanceUsd"`
		Additional *float64 `json:"additionalCreditsBalanceUsd"`
		Plan       struct {
			PeriodEnd string `json:"subscriptionCurrentPeriodEnd"`
		} `json:"planInfo"`
	}
	invalid := errors.New("invalid Browser Use billing response")
	if json.Unmarshal(b, &v) != nil || v.Total == nil || v.Monthly == nil || v.Additional == nil {
		return nil, invalid
	}
	rows := make([]domain.Row, 0, 3)
	for _, balance := range []struct {
		scope, reset string
		value        *float64
	}{
		{"total credit balance", "", v.Total},
		{"monthly credit balance", v.Plan.PeriodEnd, v.Monthly},
		{"top-up credit balance", "", v.Additional},
	} {
		// A balance does not reveal original allocation or consumption. Leave both unknown.
		r, err := domain.New(domain.Data{Provider: "Browser Use", Scope: balance.scope, Unit: "USD", Remaining: balance.value, ResetAt: balance.reset, Status: "available"})
		if err != nil {
			return nil, invalid
		}
		rows = append(rows, r)
	}
	return rows, nil
}
