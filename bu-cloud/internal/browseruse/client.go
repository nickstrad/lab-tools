// Package browseruse implements the Browser Use Cloud v4 REST adapter.
package browseruse

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/nickstrad/lab-tools/bu-cloud/internal/domain"
)

const APIBase = "https://api.browser-use.com/api/v4"
const requestTimeout = 30 * time.Second

type Client struct {
	key, base string
	http      *http.Client
}

// New accepts a full v4 base URL, without query, fragment or userinfo. HTTP is
// allowed only for loopback test servers. No redirects or automatic retries.
func New(key, base string, client *http.Client) (*Client, error) {
	if client == nil {
		panic("browseruse: nil HTTP client")
	}
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || strings.Contains(base, "#") || u.Opaque != "" || (u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1"))) {
		return nil, errors.New("invalid BROWSER_USE_API_BASE (full HTTPS v4 base URL required; HTTP loopback allowed)")
	}
	if strings.TrimSpace(key) == "" || strings.ContainsAny(key, "\r\n") {
		return nil, errors.New("invalid BROWSER_USE_API_KEY")
	}
	copy := *client
	copy.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	copy.Timeout = requestTimeout
	return &Client{key, strings.TrimRight(base, "/"), &copy}, nil
}
func (c *Client) request(ctx context.Context, method, path string, payload any, target any, status int) error {
	var body []byte
	var err error
	if payload != nil {
		body, err = json.Marshal(payload)
		if err != nil {
			return errors.New("could not encode Cloud request")
		}
	}
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, bytes.NewReader(body))
	if err != nil {
		return errors.New("could not create Cloud request")
	}
	req.Header.Set("X-Browser-Use-API-Key", c.key)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return errors.New("Cloud request failed (network error or timeout)")
	}
	defer resp.Body.Close()
	if resp.StatusCode != status {
		return fmt.Errorf("Cloud API returned HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, (8<<20)+1))
	if err != nil || len(data) > 8<<20 || bytes.Contains(data, []byte(c.key)) {
		return errors.New("invalid Cloud API response")
	}
	if json.Unmarshal(data, target) != nil {
		return errors.New("invalid Cloud API response")
	}
	return nil
}
func (c *Client) CreateRun(ctx context.Context, t domain.Task) (domain.Result, error) {
	t.AssertValid()
	var r domain.Result
	// v4 has no maxSteps or timeout field. keepAlive is billed and cannot be zero.
	err := c.request(ctx, "POST", "/runs", struct {
		Task      string `json:"task"`
		Model     string `json:"model"`
		KeepAlive int    `json:"keepAlive"`
		MaxCost   string `json:"maxCostUsd"`
	}{t.Text(), t.Model(), 120, "25"}, &r, 200)
	if err != nil {
		return r, err
	}
	return r, r.Validate()
}
func validID(id string) error {
	if !domain.ValidID(id) {
		return errors.New("invalid resource id (UUID required)")
	}
	return nil
}
func (c *Client) Status(ctx context.Context, id string) (string, error) {
	if err := validID(id); err != nil {
		return "", err
	}
	var r struct {
		Status string `json:"status"`
	}
	if err := c.request(ctx, "GET", "/runs/"+id+"/status", nil, &r, 200); err != nil {
		return "", err
	}
	if !domain.ValidStatus(r.Status) {
		return "", errors.New("invalid run status API response")
	}
	return r.Status, nil
}
func (c *Client) GetRun(ctx context.Context, id string) (domain.Result, error) {
	var r domain.Result
	if err := validID(id); err != nil {
		return r, err
	}
	if err := c.request(ctx, "GET", "/runs/"+id, nil, &r, 200); err != nil {
		return r, err
	}
	if r.ID != id {
		return r, errors.New("run API response id mismatch")
	}
	return r, r.Validate()
}
func (c *Client) CancelRun(ctx context.Context, id string) error {
	if err := validID(id); err != nil {
		return err
	}
	var r domain.Result
	if err := c.request(ctx, "POST", "/runs/"+id+"/cancel", nil, &r, 200); err != nil {
		return err
	}
	if r.ID != id || !domain.Terminal(r.Status) {
		return errors.New("run cancellation not confirmed")
	}
	return r.Validate()
}
func (c *Client) ListBrowsers(ctx context.Context, session string) ([]domain.Browser, error) {
	if session != "" {
		if err := validID(session); err != nil {
			return nil, err
		}
	}
	items := []domain.Browser{}
	seen := map[string]bool{}
	for page := 1; page <= 10000; page++ {
		path := "/browsers?pageSize=100&pageNumber=" + strconv.Itoa(page)
		if session != "" {
			path += "&agentSessionId=" + session
		}
		var r struct {
			Items []domain.Browser `json:"items"`
			Total *int             `json:"totalItems"`
			Page  int              `json:"pageNumber"`
			Size  int              `json:"pageSize"`
		}
		if err := c.request(ctx, "GET", path, nil, &r, 200); err != nil {
			return nil, err
		}
		if r.Items == nil || r.Total == nil || *r.Total < 0 || r.Page != page || r.Size != 100 || len(r.Items) > 100 {
			return nil, errors.New("invalid browser list API response")
		}
		for _, b := range r.Items {
			if err := b.Validate(); err != nil {
				return nil, err
			}
			if seen[b.ID] {
				return nil, errors.New("duplicate browser in API response")
			}
			seen[b.ID] = true
			if session != "" && (b.AgentSessionID == nil || *b.AgentSessionID != session) {
				return nil, errors.New("browser session API response mismatch")
			}
			items = append(items, b)
		}
		if len(items) >= *r.Total {
			return items, nil
		}
		if len(r.Items) == 0 {
			return nil, errors.New("incomplete browser list API response")
		}
	}
	return nil, errors.New("browser list pagination limit exceeded")
}
func (c *Client) StartBrowser(ctx context.Context, minutes int) (domain.Browser, error) {
	var b domain.Browser
	if minutes < 1 || minutes > 240 {
		return b, errors.New("browser timeout must be 1–240 minutes")
	}
	err := c.request(ctx, "POST", "/browsers", struct {
		Timeout int `json:"timeout"`
	}{minutes}, &b, 201)
	if err != nil {
		return b, err
	}
	if err = b.Validate(); err != nil {
		return b, err
	}
	if b.Status != "active" || b.CDPURL == nil {
		return b, errors.New("browser start did not return an active CDP connection")
	}
	return b, nil
}
func (c *Client) StopBrowser(ctx context.Context, id string) (domain.Browser, error) {
	var b domain.Browser
	if err := validID(id); err != nil {
		return b, err
	}
	err := c.request(ctx, "PATCH", "/browsers/"+id, struct {
		Action string `json:"action"`
	}{"stop"}, &b, 200)
	if err != nil {
		return b, err
	}
	if err = b.Validate(); err != nil {
		return b, err
	}
	if b.ID != id || b.Status != "stopped" {
		return b, errors.New("browser stop not confirmed")
	}
	return b, nil
}
