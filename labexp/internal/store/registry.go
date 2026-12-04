package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
)

// Values of experiments.disabled_by: who last turned an item off.
//
// A sync (plan B1) disables items that left queue.yaml and re-enables them
// when they return, but only items it disabled itself. An item turned off by a
// person (`labexp exp disable`, a manifest `enabled: false` applied by hand, or
// any item disabled before the column existed) stays off until a person
// enables it. An enabled item has the empty string.
const (
	DisabledByOperator     = "operator"
	DisabledByRegistrySync = "registry-sync"
)

// EventRegistrySynced is appended once per sync that changed anything.
const EventRegistrySynced = "registry.synced"

// DisabledByForApply is the disabled_by value for a change made by a person or
// by `exp apply`.
func DisabledByForApply(enabled bool) string {
	if enabled {
		return ""
	}
	return DisabledByOperator
}

// Registry sync actions.
const (
	SyncAdd       = "add"
	SyncUpdate    = "update"
	SyncDisable   = "disable"
	SyncUnchanged = "unchanged"
)

// RegistryItem is one listed experiment with its 1-based queue position.
// Exp.RepoID is ignored; the wrapper's repo is used.
type RegistryItem struct {
	Exp      domain.Experiment
	Position int
}

// RegistryWrapper is one listed wrapper: its repo and only the listed items.
type RegistryWrapper struct {
	Repo  domain.Repo
	Items []RegistryItem
}

// RegistryAction is what a sync did (or, in a dry run, would do) to one item.
type RegistryAction struct {
	Item          string `json:"item"`
	Action        string `json:"action"`
	Reason        string `json:"reason,omitempty"`
	QueuePosition *int   `json:"queue_position,omitempty"`
	Enabled       bool   `json:"enabled"`
}

// RegistryReport is the result of SyncRegistry.
type RegistryReport struct {
	DryRun       bool             `json:"dry_run"`
	Added        int              `json:"added"`
	Updated      int              `json:"updated"`
	Disabled     int              `json:"disabled"`
	Unchanged    int              `json:"unchanged"`
	ReposChanged int              `json:"repos_changed"`
	Actions      []RegistryAction `json:"actions"`
}

// Changed reports whether the sync wrote (or would write) anything that
// matters: an item or a repo changed.
func (r RegistryReport) Changed() bool {
	return r.Added+r.Updated+r.Disabled+r.ReposChanged > 0
}

type existingExp struct {
	id         int64
	repoSlug   string
	slug       string
	kind       string
	backend    string
	seedMode   string
	spec       string
	enabled    bool
	priority   int
	exclusive  bool
	seedTarget int64
	position   sql.NullInt64
	disabledBy string
}

var errDryRun = errors.New("dry run")

// SyncRegistry applies the listed wrappers to the registry in one transaction:
// repos and listed experiments are upserted, every other experiment of any repo
// is disabled (never deleted), and each listed item records its queue position.
// Quarantine columns are never touched. With dryRun the transaction is rolled
// back and the report says what would have happened.
func (s *Store) SyncRegistry(ctx context.Context, wrappers []RegistryWrapper, dryRun bool) (RegistryReport, error) {
	rep := RegistryReport{DryRun: dryRun, Actions: []RegistryAction{}}
	err := s.withWriteTx(ctx, func(tx *sql.Tx) error {
		existing, err := loadExisting(ctx, tx)
		if err != nil {
			return err
		}
		repos, err := loadRepos(ctx, tx)
		if err != nil {
			return err
		}
		listed := map[string]bool{}
		for _, w := range wrappers {
			if err := s.syncWrapper(ctx, tx, w, existing, repos, listed, &rep); err != nil {
				return err
			}
		}
		for _, e := range existing {
			key := e.repoSlug + "/" + e.slug
			if listed[key] {
				continue
			}
			if err := s.unlist(ctx, tx, e, &rep); err != nil {
				return err
			}
		}
		if rep.Changed() {
			_, err = s.appendEventTx(ctx, tx, "registry", nil, EventRegistrySynced, map[string]any{
				"added": rep.Added, "updated": rep.Updated, "disabled": rep.Disabled,
				"unchanged": rep.Unchanged, "repos_changed": rep.ReposChanged,
			})
			if err != nil {
				return err
			}
		}
		if dryRun {
			return errDryRun
		}
		return nil
	})
	if errors.Is(err, errDryRun) {
		err = nil
	}
	return rep, err
}

func loadExisting(ctx context.Context, tx *sql.Tx) (map[string]existingExp, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT e.id, r.slug, e.slug, e.kind, e.backend, e.seed_mode, e.spec_json, e.enabled,
		       e.priority, e.exclusive, e.seed_target, e.queue_position, e.disabled_by
		FROM experiments e JOIN repos r ON r.id = e.repo_id ORDER BY r.slug, e.slug`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]existingExp{}
	for rows.Next() {
		var e existingExp
		var en, ex int
		if err := rows.Scan(&e.id, &e.repoSlug, &e.slug, &e.kind, &e.backend, &e.seedMode, &e.spec,
			&en, &e.priority, &ex, &e.seedTarget, &e.position, &e.disabledBy); err != nil {
			return nil, err
		}
		e.enabled, e.exclusive = intToBool(en), intToBool(ex)
		out[e.repoSlug+"/"+e.slug] = e
	}
	return out, rows.Err()
}

func loadRepos(ctx context.Context, tx *sql.Tx) (map[string]domain.Repo, error) {
	rows, err := tx.QueryContext(ctx, `SELECT `+repoCols+` FROM repos`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]domain.Repo{}
	for rows.Next() {
		r, err := scanRepo(rows)
		if err != nil {
			return nil, err
		}
		out[r.Slug.String()] = r
	}
	return out, rows.Err()
}

func (s *Store) syncWrapper(ctx context.Context, tx *sql.Tx, w RegistryWrapper, existing map[string]existingExp,
	repos map[string]domain.Repo, listed map[string]bool, rep *RegistryReport) error {
	repo := w.Repo
	if repo.DefaultRef == "" {
		repo.DefaultRef = "main"
	}
	if len(repo.MetadataJSON) == 0 {
		repo.MetadataJSON = json.RawMessage(`{}`)
	}
	if err := repo.Validate(); err != nil {
		return err
	}
	cur, have := repos[repo.Slug.String()]
	if !have || cur.GitURL != repo.GitURL || cur.LocalPath != repo.LocalPath || cur.DefaultRef != repo.DefaultRef {
		saved, err := s.upsertRepoTx(ctx, tx, repo)
		if err != nil {
			return fmt.Errorf("upsert repo %s: %w", repo.Slug, err)
		}
		repo = saved
		rep.ReposChanged++
	} else {
		repo = cur
	}
	for _, it := range w.Items {
		exp := it.Exp
		exp.RepoID = repo.ID
		if exp.SeedCursor == 0 {
			exp.SeedCursor = 1
		}
		if err := exp.Validate(); err != nil {
			return fmt.Errorf("experiment %s/%s: %w", repo.Slug, exp.Slug, err)
		}
		spec, err := json.Marshal(exp.Spec)
		if err != nil {
			return fmt.Errorf("marshal experiment spec: %w", err)
		}
		key := repo.Slug.String() + "/" + exp.Slug.String()
		if listed[key] {
			return fmt.Errorf("%w: %s listed twice", domain.ErrInvalid, key)
		}
		listed[key] = true
		cur, have := existing[key]

		manifestEnabled := exp.Enabled
		disabledBy := ""
		reason := ""
		switch {
		case have && !cur.enabled && cur.disabledBy != DisabledByRegistrySync:
			exp.Enabled, disabledBy = false, DisabledByOperator
			reason = "disabled by operator, stays disabled"
		case !manifestEnabled:
			exp.Enabled, disabledBy = false, DisabledByRegistrySync
			reason = "manifest says enabled: false"
		default:
			exp.Enabled = true
			if have && !cur.enabled {
				reason = "re-enabled (was disabled by registry-sync)"
			}
		}
		pos := it.Position
		act := RegistryAction{Item: key, QueuePosition: &pos, Enabled: exp.Enabled, Reason: reason}

		if have && cur.kind == string(exp.Kind) && cur.backend == string(exp.Backend) && cur.seedMode == string(exp.SeedMode) &&
			sameJSON(cur.spec, spec) && cur.enabled == exp.Enabled && cur.disabledBy == disabledBy &&
			cur.priority == exp.Priority && cur.exclusive == exp.Exclusive && cur.seedTarget == exp.SeedTarget &&
			cur.position.Valid && cur.position.Int64 == int64(pos) {
			act.Action = SyncUnchanged
			rep.Unchanged++
			rep.Actions = append(rep.Actions, act)
			continue
		}
		if _, err := s.upsertExperimentTx(ctx, tx, exp, spec, disabledBy); err != nil {
			return fmt.Errorf("upsert experiment %s: %w", key, err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE experiments SET queue_position = ? WHERE repo_id = ? AND slug = ?`,
			pos, repo.ID, exp.Slug.String()); err != nil {
			return err
		}
		if have {
			act.Action = SyncUpdate
			rep.Updated++
		} else {
			act.Action = SyncAdd
			rep.Added++
		}
		rep.Actions = append(rep.Actions, act)
	}
	return nil
}

// unlist handles a registered experiment that queue.yaml does not list.
func (s *Store) unlist(ctx context.Context, tx *sql.Tx, e existingExp, rep *RegistryReport) error {
	key := e.repoSlug + "/" + e.slug
	if !e.enabled {
		// Already off (by whoever). Only the queue position is stale.
		if e.position.Valid {
			if _, err := tx.ExecContext(ctx, `UPDATE experiments SET queue_position = NULL WHERE id = ?`, e.id); err != nil {
				return err
			}
		}
		rep.Unchanged++
		rep.Actions = append(rep.Actions, RegistryAction{Item: key, Action: SyncUnchanged, Reason: "not listed, already disabled"})
		return nil
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE experiments SET enabled = 0, disabled_by = ?, queue_position = NULL, updated_at = ? WHERE id = ?`,
		DisabledByRegistrySync, domain.FormatTime(s.now()), e.id); err != nil {
		return err
	}
	id := e.id
	if _, err := s.appendEventTx(ctx, tx, "experiment", &id, "experiment.enabled_changed", map[string]any{
		"enabled": false, "by": DisabledByRegistrySync, "reason": "not listed in queue.yaml",
	}); err != nil {
		return err
	}
	rep.Disabled++
	rep.Actions = append(rep.Actions, RegistryAction{Item: key, Action: SyncDisable, Reason: "not listed in queue.yaml"})
	return nil
}

// sameJSON compares two JSON documents by value, tolerating key order and
// whitespace.
func sameJSON(stored string, current []byte) bool {
	if stored == string(current) {
		return true
	}
	var a, b any
	if json.Unmarshal([]byte(stored), &a) != nil || json.Unmarshal(current, &b) != nil {
		return false
	}
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}
