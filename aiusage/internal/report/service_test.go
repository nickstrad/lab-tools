package report

import (
	"context"
	"errors"
	"github.com/nickstrad/lab-tools/aiusage/internal/domain"
	"testing"
)

type fake struct{ fail bool }

func (f fake) Fetch(context.Context) ([]domain.Row, error) {
	if f.fail {
		return nil, errors.New("HTTP 401")
	}
	r, _ := domain.Percent("working", "weekly", 10, "")
	return []domain.Row{r}, nil
}
func TestIsolation(t *testing.T) {
	s := New([]Provider{{"broken", "subscription", fake{true}}, {"working", "subscription", fake{false}}})
	rows := s.Collect(context.Background())
	if len(rows) != 2 || rows[0].Data().Status != "unavailable" || *rows[1].Data().Remaining != 90 {
		t.Fatal(rows)
	}
}
