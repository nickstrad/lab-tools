// Package report collects independent providers without failing the whole report.
package report

import (
	"context"
	"github.com/nickstrad/lab-tools/aiusage/internal/domain"
	"time"
)

type Client interface {
	Fetch(context.Context) ([]domain.Row, error)
}
type Provider struct {
	Name, Scope string
	Client      Client
}
type Service struct{ providers []Provider }

func New(providers []Provider) *Service {
	for _, p := range providers {
		if p.Client == nil || p.Name == "" || p.Scope == "" {
			panic("invalid provider registration")
		}
	}
	return &Service{append([]Provider(nil), providers...)}
}
func (s *Service) Collect(ctx context.Context) []domain.Row {
	if ctx == nil {
		panic("nil report context")
	}
	rows := []domain.Row{}
	for _, p := range s.providers {
		child, cancel := context.WithTimeout(ctx, 15*time.Second)
		got, err := p.Client.Fetch(child)
		cancel()
		if err != nil {
			rows = append(rows, domain.Unavailable(p.Name, p.Scope, err.Error()))
			continue
		}
		if len(got) == 0 {
			rows = append(rows, domain.Unavailable(p.Name, p.Scope, "no usage windows returned"))
			continue
		}
		for _, r := range got {
			r.AssertValid()
		}
		rows = append(rows, got...)
	}
	return rows
}
