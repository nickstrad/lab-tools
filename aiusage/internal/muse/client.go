package muse

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/nickstrad/lab-tools/aiusage/internal/command"
	"github.com/nickstrad/lab-tools/aiusage/internal/domain"
)

type Client struct{ Run command.Runner }

func (c Client) Fetch(ctx context.Context) ([]domain.Row, error) {
	b, e := c.Run(ctx, "muse", "usage", "--json")
	if e != nil {
		return nil, e
	}
	return Parse(b)
}
func Parse(b []byte) ([]domain.Row, error) {
	var v struct {
		Version   int             `json:"schemaVersion"`
		Allowance json.RawMessage `json:"allowance"`
		Reason    string          `json:"reason"`
	}
	if json.Unmarshal(b, &v) != nil || v.Version != 1 || len(v.Allowance) == 0 {
		return nil, errors.New("invalid Muse usage response")
	}
	if bytes.Equal(bytes.TrimSpace(v.Allowance), []byte("null")) && v.Reason == "server_sent_no_usage" {
		return []domain.Row{domain.Unavailable("Muse", "subscription", "server_sent_no_usage: server supplied no allowance data")}, nil
	}
	return []domain.Row{domain.Unavailable("Muse", "subscription", "gap: numeric allowance schema needs verification; see README")}, nil
}
