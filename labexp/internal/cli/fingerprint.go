package cli

import (
	"context"
	"fmt"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/engine"
)

func (c *command) prepareFingerprint(name string, args []string) (action, error) {
	if name == "fingerprint note" {
		return c.prepareFingerprintNote(args)
	}
	experiment := c.flags.String("experiment", "", "only this experiment, repo/slug")
	sinceRaw := c.flags.String("since", "", "only runs started at or after this RFC3339 time")
	if err := c.parse(args, 0, 0); err != nil {
		return nil, err
	}
	var repo, exp domain.Slug
	var since time.Time
	var err error
	if *experiment != "" {
		if repo, exp, err = pair(*experiment); err != nil {
			return nil, err
		}
	}
	if *sinceRaw != "" {
		if since, err = time.Parse(time.RFC3339, *sinceRaw); err != nil {
			return nil, fmt.Errorf("%w: --since must be RFC3339, such as 2026-12-04T00:00:00Z", domain.ErrInvalid)
		}
	}
	return func(ctx context.Context, e *engine.Engine) (any, error) {
		rows, err := e.ListFingerprints(ctx, repo, exp, since)
		return list(rows), err
	}, nil
}

func (c *command) prepareFingerprintNote(args []string) (action, error) {
	state := c.flags.String("state", "", "open, triaging, fixed-in, wontfix or dup-of")
	ref := c.flags.String("ref", "", "commit or PR for fixed-in, fingerprint for dup-of")
	note := c.flags.String("note", "", "free-text note")
	if err := c.parse(args, 2, 2); err != nil {
		return nil, err
	}
	repo, exp, err := pair(c.positions[0])
	if err != nil {
		return nil, err
	}
	if *state == "" {
		return nil, fmt.Errorf("%w: fingerprint note requires --state", domain.ErrInvalid)
	}
	fingerprint, noteState := c.positions[1], domain.NoteState(*state)
	// ExperimentID 1 is a placeholder: this only checks the user's input; the
	// engine resolves the real experiment.
	check := domain.FingerprintNote{ExperimentID: 1, Fingerprint: fingerprint, State: noteState, Ref: *ref, Note: *note}
	if err := check.Validate(); err != nil {
		return nil, err
	}
	return func(ctx context.Context, e *engine.Engine) (any, error) {
		return e.NoteFingerprint(ctx, repo, exp, fingerprint, noteState, *ref, *note)
	}, nil
}
