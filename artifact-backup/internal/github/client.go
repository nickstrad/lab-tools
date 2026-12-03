package github

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"

	"github.com/nickstrad/lab-tools/artifact-backup/internal/domain"
)

type Client struct {
	Base  string
	Token string
	HTTP  *http.Client
}

func (c Client) request(ctx context.Context, path, accept string) (io.ReadCloser, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Base+path, nil)
	if err != nil {
		return nil, fmt.Errorf("invalid GitHub request")
	}
	request.Header.Set("Accept", accept)
	request.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if c.Token != "" {
		request.Header.Set("Authorization", "Bearer "+c.Token)
	}
	response, err := c.HTTP.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("GitHub request failed or timed out")
	}
	if response.StatusCode != http.StatusOK {
		response.Body.Close()
		return nil, fmt.Errorf("GitHub returned HTTP %d", response.StatusCode)
	}
	return response.Body, nil
}

// Redirect permits GitHub asset delivery over HTTPS without forwarding API credentials.
func Redirect(req *http.Request, via []*http.Request) error {
	if req.URL.Scheme != "https" || len(via) >= 5 || req.URL.User != nil {
		return fmt.Errorf("GitHub redirect refused")
	}
	req.Header.Del("Authorization")
	req.Header.Del("X-GitHub-Api-Version")
	req.Header.Del("Referer")
	return nil
}

type release struct {
	ID    int64  `json:"id"`
	Tag   string `json:"tag_name"`
	Draft bool   `json:"draft"`
}

type asset struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Size   *int64 `json:"size"`
	State  string `json:"state"`
	Digest string `json:"digest"`
}

func (c Client) Visit(ctx context.Context, repo domain.Repository, visit func(domain.Asset) error) error {
	path := "/repos/" + repo.String() + "/releases"
	return pages(ctx, c, path, func(r release) error {
		if r.Draft {
			return nil
		}
		if r.ID <= 0 || r.Tag == "" {
			return fmt.Errorf("invalid GitHub release metadata")
		}
		return pages(ctx, c, fmt.Sprintf("%s/%d/assets", path, r.ID), func(a asset) error {
			if a.State != "uploaded" {
				return nil
			}
			if a.Size == nil {
				return fmt.Errorf("GitHub asset %d has no size", a.ID)
			}
			val, err := domain.NewAsset(repo, r.ID, a.ID, r.Tag, a.Name, *a.Size, a.Digest)
			if err != nil {
				return err
			}
			return visit(val)
		})
	})
}

func pages[T any](ctx context.Context, c Client, path string, visit func(T) error) error {
	const pageSize = 100
	const maxPayload = 32 << 20
	for page := 1; ; page++ {
		body, err := c.request(ctx, path+"?per_page=100&page="+strconv.Itoa(page), "application/vnd.github+json")
		if err != nil {
			return err
		}
		data, err := io.ReadAll(io.LimitReader(body, maxPayload+1))
		body.Close()
		if err != nil || len(data) > maxPayload {
			return fmt.Errorf("unable to read GitHub page")
		}
		var rows []T
		if err := json.Unmarshal(data, &rows); err != nil || rows == nil || len(rows) > pageSize {
			return fmt.Errorf("invalid GitHub page")
		}
		for _, row := range rows {
			if err := visit(row); err != nil {
				return err
			}
		}
		if len(rows) < pageSize {
			return nil
		}
	}
}

func (c Client) Open(ctx context.Context, a domain.Asset) (io.ReadCloser, error) {
	return c.request(ctx, fmt.Sprintf("/repos/%s/releases/assets/%d", a.Repo(), a.ID()), "application/octet-stream")
}
