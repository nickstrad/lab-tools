// Package domain defines validated, transport-independent Cloud values.
package domain

import (
	"errors"
	"net/url"
	"regexp"
	"strings"
	"time"
)

var uuid = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func ValidID(id string) bool { return uuid.MatchString(id) }

type Task struct {
	text, model string
	timeout     time.Duration
}

func NewTask(text, model string, timeout time.Duration) (Task, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return Task{}, errors.New("a task is required (--task)")
	}
	if model != "bu-ultrafast" && model != "bu-fast" {
		return Task{}, errors.New("model must be bu-ultrafast or bu-fast")
	}
	if timeout < time.Second || timeout > time.Hour {
		return Task{}, errors.New("run timeout must be between 1s and 1h")
	}
	return Task{text, model, timeout}, nil
}
func (t Task) AssertValid() {
	if _, err := NewTask(t.text, t.model, t.timeout); err != nil {
		panic("domain: invalid task")
	}
}
func (t Task) Text() string           { return t.text }
func (t Task) Model() string          { return t.model }
func (t Task) Timeout() time.Duration { return t.timeout }
func ValidStatus(s string) bool {
	switch s {
	case "queued", "dispatching", "running", "completed", "failed", "cancelled":
		return true
	}
	return false
}
func Terminal(s string) bool { return s == "completed" || s == "failed" || s == "cancelled" }

// Result is the supported subset of the vendor's RunSummary, with JSON names preserved.
type Result struct {
	ID        string  `json:"id"`
	SessionID string  `json:"sessionId"`
	Status    string  `json:"status"`
	Model     string  `json:"model"`
	Result    *string `json:"result"`
}

func (r Result) Validate() error {
	if !ValidID(r.ID) || !ValidID(r.SessionID) || !ValidStatus(r.Status) || strings.TrimSpace(r.Model) == "" {
		return errors.New("invalid run API response")
	}
	return nil
}

type Browser struct {
	ID             string  `json:"id"`
	Status         string  `json:"status"`
	CDPURL         *string `json:"cdpUrl"`
	AgentSessionID *string `json:"agentSessionId"`
}

func (b Browser) Validate() error {
	if !ValidID(b.ID) || (b.Status != "active" && b.Status != "stopped") || (b.AgentSessionID != nil && !ValidID(*b.AgentSessionID)) {
		return errors.New("invalid browser API response")
	}
	if b.CDPURL != nil {
		u, err := url.Parse(*b.CDPURL)
		if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "wss" && u.Scheme != "ws" && u.Scheme != "https" && u.Scheme != "http") {
			return errors.New("invalid browser API response")
		}
	}
	return nil
}
