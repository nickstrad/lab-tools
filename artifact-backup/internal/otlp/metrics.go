package otlp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/nickstrad/lab-tools/artifact-backup/internal/backup"
)

type Client struct{ Endpoint string }

type attribute struct {
	Key   string            `json:"key"`
	Value map[string]string `json:"value"`
}

func attr(key, value string) attribute {
	return attribute{key, map[string]string{"stringValue": value}}
}

type point struct {
	Time       string      `json:"timeUnixNano"`
	Value      float64     `json:"asDouble"`
	Attributes []attribute `json:"attributes"`
}

type metric struct {
	Name  string `json:"name"`
	Gauge gauge  `json:"gauge"`
}

type gauge struct {
	Points []point `json:"dataPoints"`
}

func (c Client) Emit(ctx context.Context, job, command string, start, end time.Time, stats backup.Stats, failed bool) error {
	endpoint, err := url.Parse(c.Endpoint)
	if err != nil || (endpoint.Scheme != "http" && endpoint.Scheme != "https") ||
		endpoint.Hostname() == "" || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" {
		return fmt.Errorf("invalid BACKUP_OTLP_METRICS_URL")
	}
	attrs := []attribute{attr("backup_job", job), attr("command", command)}
	timestamp := strconv.FormatInt(end.UnixNano(), 10)
	pointFor := func(value float64, attributes []attribute) point { return point{timestamp, value, attributes} }
	outcomes := []struct {
		name  string
		count int
	}{
		{"discovered", stats.Discovered}, {"loaded", stats.Loaded}, {"uploaded", stats.Uploaded}, {"skipped", stats.Skipped},
		{"github_failed", stats.GitHubFailed}, {"store_failed", stats.StoreFailed}, {"local_failed", stats.LocalFailed},
	}
	var counts []point
	for _, outcome := range outcomes {
		counts = append(counts, pointFor(float64(outcome.count), append(attrs, attr("stage", outcome.name))))
	}
	status := 0.0
	if failed {
		status = 1
	}
	metrics := []metric{
		{"artifact_backup_run_items", gauge{counts}},
		{"artifact_backup_run_failed", gauge{[]point{pointFor(status, attrs)}}},
		{"artifact_backup_run_duration_seconds", gauge{[]point{pointFor(end.Sub(start).Seconds(), attrs)}}},
		{"artifact_backup_run_timestamp_seconds", gauge{[]point{pointFor(float64(end.UnixNano())/1e9, attrs)}}},
	}
	payload := map[string]any{"resourceMetrics": []any{map[string]any{
		"resource":     map[string]any{"attributes": []attribute{attr("service.name", "artifact-backup"), attr("service.instance.id", job)}},
		"scopeMetrics": []any{map[string]any{"scope": map[string]string{"name": "artifact-backup"}, "metrics": metrics}},
	}}}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("could not encode run metrics")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("invalid metrics request")
	}
	req.Header.Set("Content-Type", "application/json")
	httpClient := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("OTLP request failed or timed out")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("OTLP returned HTTP %d", resp.StatusCode)
	}
	var result struct {
		Partial struct {
			Rejected string `json:"rejectedDataPoints"`
		} `json:"partialSuccess"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&result); err != nil {
		return fmt.Errorf("invalid OTLP response")
	}
	if result.Partial.Rejected != "" && result.Partial.Rejected != "0" {
		return fmt.Errorf("OTLP collector rejected run metrics")
	}
	return nil
}
