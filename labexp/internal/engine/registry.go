package engine

import (
	"context"
	"fmt"

	"github.com/nickstrad/lab-tools/labexp/internal/config"
	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/labext"
	"github.com/nickstrad/lab-tools/labexp/internal/store"
)

// RegistrySyncActor is the event actor of a registry sync.
const RegistrySyncActor = "registry-sync"

// RegistrySyncResult is what `labexp registry sync` reports.
type RegistrySyncResult struct {
	LabextDir string `json:"labext_dir"`
	store.RegistryReport
}

// PlanRegistry reads <labextDir>/queue.yaml and every wrapper manifest it
// lists, validates them exactly as `exp apply` does, and returns the listed
// wrappers with only their listed experiments, each carrying its 1-based
// queue position. It writes nothing and reads no target repository.
func PlanRegistry(labextDir string) ([]store.RegistryWrapper, error) {
	q, err := labext.LoadQueue(labextDir)
	if err != nil {
		return nil, err
	}
	var out []store.RegistryWrapper
	pos := 0
	for _, w := range q.Queue {
		mpath := labext.ResolvePath(labextDir, w.Manifest)
		m, err := config.LoadFile(mpath)
		if err != nil {
			return nil, fmt.Errorf("wrapper %s: %w", w.Wrapper, err)
		}
		repo, exps, err := m.ToDomain()
		if err != nil {
			return nil, fmt.Errorf("wrapper %s: %w", w.Wrapper, err)
		}
		byName := make(map[string]domain.Experiment, len(exps))
		for _, exp := range exps {
			if err := config.ValidateTemplates(exp.Spec, exp.SeedMode); err != nil {
				return nil, fmt.Errorf("wrapper %s: experiment %s templates: %w", w.Wrapper, exp.Slug, err)
			}
			byName[exp.Slug.String()] = exp
		}
		rw := store.RegistryWrapper{Repo: repo}
		for _, it := range w.Items {
			exp, ok := byName[it.Name]
			if !ok {
				return nil, fmt.Errorf("%w: queue item %s/%s is not an experiment in %s", domain.ErrInvalid, w.Wrapper, it.Name, w.Manifest)
			}
			pos++
			rw.Items = append(rw.Items, store.RegistryItem{Exp: exp, Position: pos})
		}
		out = append(out, rw)
	}
	return out, nil
}

// SyncRegistry applies the labext queue to the registry in one transaction
// (plan B1). Listed items are upserted and given their queue position, every
// other registered experiment is disabled (never deleted), quarantine state is
// never touched, and an item an operator disabled is not re-enabled. With
// dryRun nothing is written.
func (e *Engine) SyncRegistry(ctx context.Context, labextDir string, dryRun bool) (RegistrySyncResult, error) {
	wrappers, err := PlanRegistry(labextDir)
	if err != nil {
		return RegistrySyncResult{}, err
	}
	rep, err := e.st.SyncRegistry(store.WithActor(ctx, RegistrySyncActor), wrappers, dryRun)
	if err != nil {
		return RegistrySyncResult{}, err
	}
	if !dryRun {
		e.refreshCachedCounts(ctx)
	}
	return RegistrySyncResult{LabextDir: labextDir, RegistryReport: rep}, nil
}
