// Package cloud owns use cases and billing-resource cleanup, independent of HTTP.
package cloud

import (
	"context"
	"errors"
	"fmt"
	"github.com/nickstrad/lab-tools/bu-cloud/internal/domain"
	"time"
)

type Client interface {
	CreateRun(context.Context, domain.Task) (domain.Result, error)
	Status(context.Context, string) (string, error)
	GetRun(context.Context, string) (domain.Result, error)
	CancelRun(context.Context, string) error
	ListBrowsers(context.Context, string) ([]domain.Browser, error)
	StartBrowser(context.Context, int) (domain.Browser, error)
	StopBrowser(context.Context, string) (domain.Browser, error)
}
type Service struct {
	client        Client
	poll, cleanup time.Duration
}

func New(client Client, poll, cleanup time.Duration) *Service {
	if client == nil || poll <= 0 || cleanup <= 0 {
		panic("cloud: invalid dependencies")
	}
	return &Service{client, poll, cleanup}
}
func (s *Service) Run(ctx context.Context, t domain.Task) (result domain.Result, err error) {
	if ctx == nil {
		panic("cloud: nil context")
	}
	t.AssertValid()
	ctx, cancel := context.WithTimeout(ctx, t.Timeout())
	defer cancel()
	owned, createErr := s.client.CreateRun(ctx, t)
	// Even a malformed create response may contain valid IDs needed for cleanup.
	// No caller can supply a sessionId: this POST always creates our own session.
	knownTerminal := createErr == nil && owned.Validate() == nil && domain.Terminal(owned.Status)
	defer func() {
		if e := s.cleanupRun(owned, knownTerminal); e != nil {
			err = errors.Join(err, errors.New("billing cleanup failed; check the identified resources"), e)
		}
	}()
	if createErr != nil {
		return domain.Result{}, errors.New("run creation failed; provider may have accepted it; check browsers before retrying")
	}
	if e := owned.Validate(); e != nil {
		return domain.Result{}, e
	}
	for {
		status, e := s.client.Status(ctx, owned.ID)
		if e != nil {
			return domain.Result{}, e
		}
		if !domain.ValidStatus(status) {
			return domain.Result{}, errors.New("invalid run status")
		}
		if domain.Terminal(status) {
			knownTerminal = true
			result, e = s.client.GetRun(ctx, owned.ID)
			if e != nil {
				return domain.Result{}, e
			}
			if result.Validate() != nil || result.ID != owned.ID || result.SessionID != owned.SessionID || !domain.Terminal(result.Status) {
				return domain.Result{}, errors.New("invalid final run response")
			}
			return result, nil
		}
		timer := time.NewTimer(s.poll)
		select {
		case <-ctx.Done():
			timer.Stop()
			return domain.Result{}, errors.New("run canceled or timed out")
		case <-timer.C:
		}
	}
}

// cleanupRun gives cancellation/provisioning a bounded settling window. Two
// inactive observations separated by poll are evidence of settling, not a
// guarantee against arbitrarily delayed provider provisioning.
func (s *Service) cleanupRun(owned domain.Result, knownTerminal bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), s.cleanup)
	defer cancel()
	var cleanupErr error
	terminal := knownTerminal
	if !knownTerminal && domain.ValidID(owned.ID) {
		if e := s.client.CancelRun(ctx, owned.ID); e != nil {
			cleanupErr = fmt.Errorf("could not confirm run cancellation (run %s)", owned.ID)
		} else {
			// The client requires a validated terminal cancellation response.
			terminal = true
		}
	}
	if !domain.ValidID(owned.SessionID) {
		return cleanupErr
	}
	quiet := 0
	for {
		if ctx.Err() != nil {
			return errors.Join(cleanupErr, fmt.Errorf("cleanup settling expired (run %s, session %s)", owned.ID, owned.SessionID))
		}
		if !terminal && domain.ValidID(owned.ID) {
			status, e := s.client.Status(ctx, owned.ID)
			terminal = e == nil && domain.Terminal(status)
		}
		browsers, e := s.client.ListBrowsers(ctx, owned.SessionID)
		if e != nil {
			if ctx.Err() != nil {
				return errors.Join(cleanupErr, fmt.Errorf("cleanup settling expired (run %s, session %s)", owned.ID, owned.SessionID))
			}
			return errors.Join(cleanupErr, fmt.Errorf("could not list owned browsers (session %s)", owned.SessionID))
		}
		inactive := true
		for _, b := range browsers {
			if b.Validate() != nil || b.AgentSessionID == nil || *b.AgentSessionID != owned.SessionID {
				cleanupErr = errors.Join(cleanupErr, fmt.Errorf("invalid owned browser response (session %s)", owned.SessionID))
				inactive = false
				continue
			}
			if b.Status == "active" {
				inactive = false
				stopped, e := s.client.StopBrowser(ctx, b.ID)
				if e != nil || stopped.Validate() != nil || stopped.ID != b.ID || stopped.Status != "stopped" {
					cleanupErr = errors.Join(cleanupErr, fmt.Errorf("could not confirm browser stop (browser %s)", b.ID))
				}
			}
		}
		if knownTerminal {
			return cleanupErr
		}
		if inactive && terminal {
			quiet++
		} else {
			quiet = 0
		}
		if quiet >= 2 {
			return cleanupErr
		}
		timer := time.NewTimer(s.poll)
		select {
		case <-ctx.Done():
			timer.Stop()
			return errors.Join(cleanupErr, fmt.Errorf("cleanup settling expired (run %s, session %s)", owned.ID, owned.SessionID))
		case <-timer.C:
		}
	}
}

func (s *Service) List(ctx context.Context) ([]domain.Browser, error) {
	return s.client.ListBrowsers(ctx, "")
}
func (s *Service) Start(ctx context.Context, minutes int) (b domain.Browser, err error) {
	b, err = s.client.StartBrowser(ctx, minutes)
	if err != nil {
		err = errors.New("browser creation failed; provider may have accepted it; check browsers before retrying")
		if domain.ValidID(b.ID) {
			if e := s.CleanupBrowser(b.ID); e != nil {
				err = errors.Join(err, e)
			}
		}
	}
	return b, err
}
func (s *Service) Stop(ctx context.Context, id string) (domain.Browser, error) {
	return s.client.StopBrowser(ctx, id)
}
func (s *Service) CleanupBrowser(id string) error {
	ctx, cancel := context.WithTimeout(context.Background(), s.cleanup)
	defer cancel()
	if _, err := s.client.StopBrowser(ctx, id); err != nil {
		return fmt.Errorf("could not confirm browser stop (browser %s)", id)
	}
	return nil
}
