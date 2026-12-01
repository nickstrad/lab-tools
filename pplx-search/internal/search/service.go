// Package search contains the transport-independent search use case.
package search

import (
	"context"
	"github.com/nickstrad/lab-tools/pplx-search/internal/domain"
)

type Client interface {
	Search(context.Context, domain.Query) ([]domain.Hit, error)
}
type Service struct{ client Client }

func New(client Client) *Service {
	if client == nil {
		panic("search: nil client")
	}
	return &Service{client: client}
}
func (s *Service) Search(ctx context.Context, q domain.Query) (domain.Response, error) {
	if ctx == nil || s == nil || s.client == nil {
		panic("search: invalid service call")
	}
	q.AssertValid()
	hits, err := s.client.Search(ctx, q)
	if err != nil {
		return domain.Response{}, err
	}
	response, err := domain.NewResponse(hits, q.Count())
	if err != nil {
		return domain.Response{}, err
	}
	if len(response.Hits()) > q.Count() {
		panic("search: response exceeds requested limit")
	}
	return response, nil
}
