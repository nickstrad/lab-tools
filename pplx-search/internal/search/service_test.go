package search

import (
	"context"
	"errors"
	"github.com/nickstrad/lab-tools/pplx-search/internal/domain"
	"testing"
)

type fake func(context.Context, domain.Query) ([]domain.Hit, error)

func (f fake) Search(ctx context.Context, q domain.Query) ([]domain.Hit, error) { return f(ctx, q) }
func TestService(t *testing.T) {
	q, _ := domain.NewQuery("query", 1, []string{"go.dev"})
	h, _ := domain.NewHit("title", "url", "")
	ctx := context.WithValue(context.Background(), struct{}{}, "sentinel")
	s := New(fake(func(got context.Context, query domain.Query) ([]domain.Hit, error) {
		if got != ctx || query.Text() != q.Text() || query.Count() != 1 || query.Domains()[0] != "go.dev" {
			t.Error("service changed request")
		}
		return []domain.Hit{h, h}, nil
	}))
	r, err := s.Search(ctx, q)
	if err != nil || len(r.Hits()) != 1 {
		t.Fatal(r, err)
	}
	sentinel := errors.New("upstream error")
	s = New(fake(func(context.Context, domain.Query) ([]domain.Hit, error) { return nil, sentinel }))
	if _, err = s.Search(ctx, q); !errors.Is(err, sentinel) {
		t.Fatal(err)
	}
	s = New(fake(func(context.Context, domain.Query) ([]domain.Hit, error) { return []domain.Hit{{}}, nil }))
	if _, err = s.Search(ctx, q); err == nil {
		t.Fatal("invalid client output accepted")
	}
}
func TestProgrammerContracts(t *testing.T) {
	for _, f := range []func(){func() { New(nil) }, func() { New(fake(nil)).Search(context.Background(), domain.Query{}) }, func() { New(fake(nil)).Search(nil, domain.Query{}) }} {
		func() {
			defer func() {
				if recover() == nil {
					t.Error("expected assertion")
				}
			}()
			f()
		}()
	}
}
