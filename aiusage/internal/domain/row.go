// Package domain defines immutable usage rows, independent of I/O.
package domain

import (
	"errors"
	"math"
	"strings"
	"time"
	"unicode"
)

type Data struct {
	Provider     string   `json:"provider"`
	Scope        string   `json:"scope"`
	Unit         string   `json:"unit"`
	Used         *float64 `json:"used"`
	Limit        *float64 `json:"limit"`
	Remaining    *float64 `json:"remaining"`
	ResetAt      string   `json:"reset_at"`
	ResetCadence string   `json:"reset_cadence"`
	Status       string   `json:"status"`
	Reason       string   `json:"reason"`
}

type Row struct{ data Data }

func Number(v float64) *float64 { return &v }
func textOK(s string) bool {
	return len(s) <= 200 && strings.TrimSpace(s) == s && !strings.ContainsFunc(s, unicode.IsControl)
}
func New(d Data) (Row, error) {
	invalid := errors.New("invalid usage row")
	for _, s := range []string{d.Provider, d.Scope, d.Reason, d.ResetCadence} {
		if !textOK(s) {
			return Row{}, invalid
		}
	}
	if d.Provider == "" || d.Scope == "" || (d.Status != "available" && d.Status != "unavailable") {
		return Row{}, invalid
	}
	if d.Unit != "percent" && d.Unit != "USD" && d.Unit != "credits" && d.Unit != "" {
		return Row{}, invalid
	}
	if d.ResetAt != "" {
		reset, err := time.Parse(time.RFC3339Nano, d.ResetAt)
		if err != nil {
			return Row{}, invalid
		}
		// Epoch sentinel dates do not identify a real quota reset.
		if !reset.After(time.Unix(0, 0)) {
			d.ResetAt = ""
		}
	}
	for _, p := range []*float64{d.Used, d.Limit, d.Remaining} {
		if p != nil && (math.IsNaN(*p) || math.IsInf(*p, 0) || *p < 0 || (d.Unit == "percent" && *p > 100)) {
			return Row{}, invalid
		}
	}
	if d.Status == "unavailable" && (d.Reason == "" || d.Used != nil || d.Limit != nil || d.Remaining != nil) {
		return Row{}, invalid
	}
	if d.Status == "available" && (d.Unit == "" || (d.Used == nil && d.Remaining == nil)) {
		return Row{}, invalid
	}
	if d.Unit == "percent" && d.Status == "available" && (d.Used == nil || d.Limit == nil || *d.Limit != 100 || d.Remaining == nil || math.Abs(*d.Used+*d.Remaining-100) > 1e-7) {
		return Row{}, invalid
	}
	d.Used = copyNumber(d.Used)
	d.Limit = copyNumber(d.Limit)
	d.Remaining = copyNumber(d.Remaining)
	return Row{d}, nil
}
func copyNumber(p *float64) *float64 {
	if p == nil {
		return nil
	}
	return Number(*p)
}
func (r Row) Data() Data {
	d := r.data
	d.Used = copyNumber(d.Used)
	d.Limit = copyNumber(d.Limit)
	d.Remaining = copyNumber(d.Remaining)
	return d
}
func (r Row) AssertValid() {
	if _, err := New(r.data); err != nil {
		panic("invalid internal usage row")
	}
}
func Unavailable(provider, scope, reason string) Row {
	r, err := New(Data{Provider: provider, Scope: scope, Status: "unavailable", Reason: reason})
	if err != nil {
		panic("invalid unavailable row metadata")
	}
	return r
}
func Percent(provider, scope string, used float64, reset string) (Row, error) {
	return New(Data{Provider: provider, Scope: scope, Unit: "percent", Used: Number(used), Limit: Number(100), Remaining: Number(100 - used), ResetAt: reset, Status: "available"})
}
