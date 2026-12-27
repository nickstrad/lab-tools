// Package openai reads organization month-to-date API spend from the Costs API.
//
// Credential: OPENAI_ADMIN_KEY (a read-only organization Admin API key). The
// config package resolves it from the environment, then the explicit
// AIUSAGE_SECRETS_FILE, then the one default file named in config
// (DefaultOpenAISecretsFile). The key is sent only as a bearer header and is
// never printed, logged or included in errors.
package openai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"strings"
	"time"

	"github.com/nickstrad/lab-tools/aiusage/internal/domain"
	"github.com/nickstrad/lab-tools/aiusage/internal/httpfetch"
)

const Endpoint = "https://api.openai.com/v1/organization/costs"

// MonthlyLimitUSD is the owner's organization monthly spend limit, recorded
// from the OpenAI dashboard's limits configuration on 2026-12-26. The Costs API
// returns billed amounts only; no API returns the limit or a balance, so this
// constant must be updated by hand if the owner changes the limit.
const MonthlyLimitUSD = 100.0

// maxPages bounds pagination; a month of daily buckets fits on one page.
const maxPages = 5

// Billing months follow the owner's local calendar.
var billingZone = mustZone("America/Chicago")

func mustZone(name string) *time.Location {
	z, err := time.LoadLocation(name)
	if err != nil {
		return time.FixedZone("CST", -6*3600)
	}
	return z
}

type Client struct {
	HTTP httpfetch.Client
	Now  func() time.Time
}

// MonthStart returns the first instant of now's month in America/Chicago, and the next month's.
func MonthStart(now time.Time) (time.Time, time.Time) {
	local := now.In(billingZone)
	start := time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, billingZone)
	return start, start.AddDate(0, 1, 0)
}

func (c Client) Fetch(ctx context.Context) ([]domain.Row, error) {
	now := time.Now
	if c.Now != nil {
		now = c.Now
	}
	start, next := MonthStart(now())
	base := c.HTTP.URL
	if base == "" {
		base = Endpoint
	}
	total, page := 0.0, ""
	for i := 0; ; i++ {
		if i == maxPages {
			return nil, errors.New("OpenAI costs response exceeded page bound")
		}
		q := url.Values{"start_time": {fmt.Sprint(start.Unix())}, "bucket_width": {"1d"}, "limit": {"31"}}
		if page != "" {
			q.Set("page", page)
		}
		h := c.HTTP
		h.URL = base + "?" + q.Encode()
		b, err := h.Get(ctx)
		if err != nil {
			return nil, err
		}
		sum, more, nextPage, err := ParsePage(b)
		if err != nil {
			return nil, err
		}
		total += sum
		if !more {
			break
		}
		page = nextPage
	}
	return Row(total, next)
}

// ParsePage sums one Costs API page of buckets in USD.
func ParsePage(b []byte) (float64, bool, string, error) {
	var v struct {
		Data *[]struct {
			Results []struct {
				Amount *struct {
					Value    *float64 `json:"value"`
					Currency string   `json:"currency"`
				} `json:"amount"`
			} `json:"results"`
		} `json:"data"`
		HasMore  bool    `json:"has_more"`
		NextPage *string `json:"next_page"`
	}
	invalid := errors.New("invalid OpenAI costs response")
	if json.Unmarshal(b, &v) != nil || v.Data == nil {
		return 0, false, "", invalid
	}
	sum := 0.0
	for _, bucket := range *v.Data {
		for _, r := range bucket.Results {
			if r.Amount == nil || r.Amount.Value == nil || math.IsNaN(*r.Amount.Value) || math.IsInf(*r.Amount.Value, 0) {
				return 0, false, "", invalid
			}
			if strings.ToLower(r.Amount.Currency) != "usd" {
				return 0, false, "", errors.New("OpenAI cost currency is not USD; no currency conversion performed")
			}
			sum += *r.Amount.Value
		}
	}
	if v.HasMore && (v.NextPage == nil || *v.NextPage == "") {
		return 0, false, "", invalid
	}
	next := ""
	if v.HasMore {
		next = *v.NextPage
	}
	return sum, v.HasMore, next, nil
}

// Row builds the month-to-date spend row against the recorded monthly limit.
func Row(total float64, reset time.Time) ([]domain.Row, error) {
	// Credits/refunds can make tiny negative sums; spend is never below zero.
	total = math.Max(0, total)
	r, err := domain.New(domain.Data{
		Provider: "OpenAI", Scope: "API org month-to-date", Unit: "USD",
		Used: domain.Number(total), Limit: domain.Number(MonthlyLimitUSD),
		Remaining: domain.Number(math.Max(0, MonthlyLimitUSD-total)),
		ResetAt:   reset.UTC().Format(time.RFC3339), ResetCadence: "monthly", Status: "available",
		Reason: fmt.Sprintf("%.2f%% of $%.0f org monthly limit (limit recorded, not from API)", 100*total/MonthlyLimitUSD, MonthlyLimitUSD),
	})
	if err != nil {
		return nil, errors.New("invalid OpenAI costs response")
	}
	return []domain.Row{r}, nil
}
