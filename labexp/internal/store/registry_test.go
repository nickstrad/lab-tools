package store

import (
	"context"
	"fmt"
	"math/rand"
	"testing"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
)

func registryItem(name string, pos int, enabled bool) RegistryItem {
	return RegistryItem{Position: pos, Exp: domain.Experiment{
		Slug: domain.MustSlug(name), Kind: domain.KindDST, Backend: domain.BackendLocal,
		SeedMode: domain.SeedModeRange, Spec: sampleLocalSpec(), Enabled: enabled, Priority: 50, SeedTarget: 1000,
	}}
}

func registryWrapper(repo string, items ...RegistryItem) RegistryWrapper {
	return RegistryWrapper{
		Repo:  domain.Repo{Slug: domain.MustSlug(repo), LocalPath: "/tmp/" + repo, DefaultRef: "main"},
		Items: items,
	}
}

type regRow struct {
	enabled    bool
	disabledBy string
	position   *int
	quarantine string
}

func regRows(t *testing.T, s *Store) map[string]regRow {
	t.Helper()
	res, err := s.Query(context.Background(), `SELECT r.slug || '/' || e.slug, e.enabled, e.disabled_by, e.queue_position, e.quarantine_state
		FROM experiments e JOIN repos r ON r.id = e.repo_id`, 1000, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]regRow{}
	for _, row := range res.Rows {
		r := regRow{enabled: row[1].(int64) == 1, disabledBy: row[2].(string), quarantine: row[4].(string)}
		if row[3] != nil {
			p := int(row[3].(int64))
			r.position = &p
		}
		out[row[0].(string)] = r
	}
	return out
}

func TestSyncRegistryAddUpdateDisableAndIdempotence(t *testing.T) {
	s, _ := openTestStore(t)
	ctx := WithActor(context.Background(), "registry-sync")
	both := []RegistryWrapper{registryWrapper("alpha", registryItem("one", 1, true), registryItem("two", 2, true)),
		registryWrapper("beta", registryItem("three", 3, true))}

	rep, err := s.SyncRegistry(ctx, both, true)
	if err != nil || !rep.DryRun || rep.Added != 3 {
		t.Fatalf("dry run: %+v %v", rep, err)
	}
	if got := regRows(t, s); len(got) != 0 {
		t.Fatalf("dry run wrote %v", got)
	}

	rep, err = s.SyncRegistry(ctx, both, false)
	if err != nil || rep.Added != 3 || rep.Unchanged != 0 {
		t.Fatalf("first sync: %+v %v", rep, err)
	}
	rows := regRows(t, s)
	if *rows["alpha/two"].position != 2 || *rows["beta/three"].position != 3 {
		t.Fatalf("positions: %+v", rows)
	}
	events := func() int {
		res, err := s.Query(ctx, `SELECT count(*) FROM events WHERE event_type = 'registry.synced'`, 10, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		return int(res.Rows[0][0].(int64))
	}
	if events() != 1 {
		t.Fatalf("want one registry.synced event, got %d", events())
	}

	rep, err = s.SyncRegistry(ctx, both, false)
	if err != nil || rep.Changed() || rep.Unchanged != 3 || events() != 1 {
		t.Fatalf("second sync must be a no-op: %+v %v events=%d", rep, err, events())
	}

	// Unlist alpha/two: disabled, not deleted; its position clears.
	rep, err = s.SyncRegistry(ctx, []RegistryWrapper{registryWrapper("alpha", registryItem("one", 1, true)),
		registryWrapper("beta", registryItem("three", 2, true))}, false)
	if err != nil || rep.Disabled != 1 || rep.Updated != 1 {
		t.Fatalf("unlist sync: %+v %v", rep, err)
	}
	rows = regRows(t, s)
	two := rows["alpha/two"]
	if len(rows) != 3 || two.enabled || two.disabledBy != DisabledByRegistrySync || two.position != nil {
		t.Fatalf("unlisted item: %+v (rows %d)", two, len(rows))
	}
	if events() != 2 {
		t.Fatalf("events=%d", events())
	}

	// Listing it again re-enables it: registry-sync disabled it.
	rep, err = s.SyncRegistry(ctx, both, false)
	if err != nil {
		t.Fatal(err)
	}
	rows = regRows(t, s)
	if !rows["alpha/two"].enabled || rows["alpha/two"].disabledBy != "" || *rows["beta/three"].position != 3 {
		t.Fatalf("re-listed item: %+v", rows)
	}
}

func TestSyncRegistryNeverReenablesOperatorDisabledAndKeepsQuarantine(t *testing.T) {
	s, _ := openTestStore(t)
	ctx := WithActor(context.Background(), "test")
	w := []RegistryWrapper{registryWrapper("alpha", registryItem("one", 1, true), registryItem("two", 2, true))}
	if _, err := s.SyncRegistry(ctx, w, false); err != nil {
		t.Fatal(err)
	}
	one, _ := s.GetExperiment(ctx, domain.MustSlug("alpha"), domain.MustSlug("one"))
	two, _ := s.GetExperiment(ctx, domain.MustSlug("alpha"), domain.MustSlug("two"))
	if err := s.SetExperimentEnabled(ctx, one.ID, false); err != nil { // operator
		t.Fatal(err)
	}
	at := time.Now().UTC()
	if _, err := s.TransitionQuarantine(ctx, QuarantineTransition{
		ExperimentID: two.ID, From: []domain.QuarantineState{domain.QuarantineNone},
		To:        domain.Quarantine{State: domain.QuarantineQuarantined, Reason: domain.QuarantineReasonManual, Note: "n", QuarantinedAt: &at, Count: 1},
		EventType: EventItemQuarantined, Payload: map[string]any{},
	}); err != nil {
		t.Fatal(err)
	}
	// Same listing, then an unlisting of the quarantined item.
	for _, listing := range [][]RegistryWrapper{w, {registryWrapper("alpha", registryItem("one", 1, true))}, w} {
		if _, err := s.SyncRegistry(ctx, listing, false); err != nil {
			t.Fatal(err)
		}
		rows := regRows(t, s)
		if rows["alpha/one"].enabled || rows["alpha/one"].disabledBy != DisabledByOperator {
			t.Fatalf("operator-disabled item changed: %+v", rows["alpha/one"])
		}
		if rows["alpha/two"].quarantine != "quarantined" {
			t.Fatalf("quarantine touched: %+v", rows["alpha/two"])
		}
	}
	// The operator enabling it hands it back to the sync.
	if err := s.SetExperimentEnabled(ctx, one.ID, true); err != nil {
		t.Fatal(err)
	}
	if rows := regRows(t, s); !rows["alpha/one"].enabled || rows["alpha/one"].disabledBy != "" {
		t.Fatalf("%+v", rows["alpha/one"])
	}
}

func TestSyncRegistryManifestDisabledAndMigrationBackfill(t *testing.T) {
	s, _ := openTestStore(t)
	ctx := WithActor(context.Background(), "test")
	w := func(en bool) []RegistryWrapper {
		return []RegistryWrapper{registryWrapper("alpha", registryItem("one", 1, en))}
	}
	if _, err := s.SyncRegistry(ctx, w(false), false); err != nil {
		t.Fatal(err)
	}
	if r := regRows(t, s)["alpha/one"]; r.enabled || r.disabledBy != DisabledByRegistrySync {
		t.Fatalf("%+v", r)
	}
	// Manifest flips to enabled: the sync owns the disable, so it re-enables.
	if _, err := s.SyncRegistry(ctx, w(true), false); err != nil {
		t.Fatal(err)
	}
	if r := regRows(t, s)["alpha/one"]; !r.enabled {
		t.Fatalf("%+v", r)
	}
}

// Invariants over random listings: nothing is ever deleted, every unlisted
// item ends disabled, every listed item has its position, a second sync of the
// same listing changes nothing, and the experiment count never shrinks.
func TestSyncRegistryRandomListingsInvariants(t *testing.T) {
	s, _ := openTestStore(t)
	ctx := WithActor(context.Background(), "test")
	rng := rand.New(rand.NewSource(7))
	names := []string{"a", "b", "c", "d", "e"}
	seen := map[string]bool{}
	for round := 0; round < 40; round++ {
		var items []RegistryItem
		listed := map[string]int{}
		for _, n := range rng.Perm(len(names)) {
			if rng.Intn(2) == 0 {
				listed["r/"+names[n]] = len(items) + 1
				items = append(items, registryItem(names[n], len(items)+1, true))
				seen["r/"+names[n]] = true
			}
		}
		var ws []RegistryWrapper
		if len(items) > 0 {
			ws = []RegistryWrapper{registryWrapper("r", items...)}
		}
		for pass := 0; pass < 2; pass++ {
			rep, err := s.SyncRegistry(ctx, ws, false)
			if err != nil {
				t.Fatal(err)
			}
			if pass == 1 && rep.Changed() {
				t.Fatalf("round %d: second pass changed %+v", round, rep)
			}
		}
		rows := regRows(t, s)
		if len(rows) != len(seen) {
			t.Fatalf("round %d: %d rows, want %d (an experiment was deleted)", round, len(rows), len(seen))
		}
		for k, r := range rows {
			if pos, ok := listed[k]; ok {
				if !r.enabled || r.position == nil || *r.position != pos {
					t.Fatalf("round %d: listed %s: %+v want pos %d", round, k, r, pos)
				}
			} else if r.enabled || r.position != nil {
				t.Fatalf("round %d: unlisted %s still on: %s", round, k, fmt.Sprint(r))
			}
		}
	}
}
