package cli

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/engine"
	"github.com/nickstrad/lab-tools/labexp/internal/store"
)

// quarantineRow is one line of `labexp exp quarantine list`.
type quarantineRow struct {
	Item           string     `json:"item"`
	State          string     `json:"state"`
	Reason         string     `json:"reason"`
	Fingerprint    string     `json:"fingerprint"`
	Note           string     `json:"note,omitempty"`
	Count          int        `json:"count"`
	Commit         string     `json:"commit"`
	SinceRunID     int64      `json:"since_run_id"`
	QuarantinedAt  *time.Time `json:"quarantined_at"`
	ProbationDueAt *time.Time `json:"probation_due_at"`
	Enabled        bool       `json:"enabled"`
}

func quarantineRows(exps []domain.Experiment) []quarantineRow {
	rows := make([]quarantineRow, 0, len(exps))
	for _, x := range exps {
		q := x.Quarantine
		rows = append(rows, quarantineRow{
			Item: x.RepoSlug.String() + "/" + x.Slug.String(), State: string(q.State.Normalized()),
			Reason: string(q.Reason), Fingerprint: q.Fingerprint, Note: q.Note, Count: q.Count, Commit: q.Commit,
			SinceRunID: q.SinceRunID, QuarantinedAt: q.QuarantinedAt, ProbationDueAt: q.ProbationDueAt, Enabled: x.Enabled,
		})
	}
	return rows
}

// defaultActor names the operator for event attribution.
func defaultActor() string {
	for _, k := range []string{"LABEXP_ACTOR", "USER", "LOGNAME"} {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return "cli:" + v
		}
	}
	return "cli"
}

// prepareQuarantine handles `exp quarantine list`, `exp quarantine <repo/slug>
// --reason TEXT` and `exp release <repo/slug>`.
func (c *command) prepareQuarantine(name string, args []string) (action, error) {
	actor := c.flags.String("actor", defaultActor(), "operator name recorded in the event")
	reason := c.flags.String("reason", "", "why the item is quarantined (exp quarantine)")
	if err := c.parse(args, 1, 1); err != nil {
		return nil, err
	}
	if name == "exp quarantine" && c.positions[0] == "list" {
		return func(ctx context.Context, e *engine.Engine) (any, error) {
			exps, err := e.ListQuarantined(ctx)
			return quarantineRows(exps), err
		}, nil
	}
	repo, exp, err := pair(c.positions[0])
	if err != nil {
		return nil, err
	}
	if name == "exp release" {
		if *reason != "" {
			return nil, fmt.Errorf("exp release does not take --reason")
		}
		return func(ctx context.Context, e *engine.Engine) (any, error) {
			return e.ReleaseExperiment(store.WithActor(ctx, *actor), repo, exp, *actor)
		}, nil
	}
	if strings.TrimSpace(*reason) == "" {
		return nil, fmt.Errorf("exp quarantine requires --reason TEXT")
	}
	return func(ctx context.Context, e *engine.Engine) (any, error) {
		return e.QuarantineExperiment(store.WithActor(ctx, *actor), repo, exp, *reason)
	}, nil
}
