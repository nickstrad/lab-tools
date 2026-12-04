package store

import (
	"context"
	"slices"
	"testing"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
)

func TestKeptArtifactCommits(t *testing.T) {
	s, _ := openTestStore(t)
	_, exp := seedRepoAndExp(t, s)
	ctx := context.Background()

	refs, ok, err := s.KeptArtifactCommits(ctx)
	if err != nil || ok || len(refs) != 0 {
		t.Fatalf("without B13 columns: refs=%v ok=%v err=%v", refs, ok, err)
	}

	// Simulate B13's columns (that item owns the real migration).
	for _, q := range []string{
		`ALTER TABLE runs ADD COLUMN artifact_name TEXT`,
		`ALTER TABLE runs ADD COLUMN artifact_commit TEXT`,
	} {
		if _, err := s.write.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	old := finishWith(t, s, exp, "c1", "fp-a", domain.ClassTest, domain.RunFailed, nil)
	newest := finishWith(t, s, exp, "c2", "fp-a", domain.ClassTest, domain.RunFailed, nil)
	other := finishWith(t, s, exp, "c3", "fp-b", domain.ClassPanic, domain.RunFailed, nil)
	pass := finishWith(t, s, exp, "c4", "", "", domain.RunPassed, nil)
	for id, c := range map[int64]string{old.ID: "a1", newest.ID: "a2", other.ID: "a3", pass.ID: "a4"} {
		if _, err := s.write.ExecContext(ctx, `UPDATE runs SET artifact_name = 'svc', artifact_commit = ? WHERE id = ?`, c, id); err != nil {
			t.Fatal(err)
		}
	}
	refs, ok, err = s.KeptArtifactCommits(ctx)
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	want := []string{"svc@a2", "svc@a3"} // newest run per fingerprint only; passes and superseded runs are not referenced
	if !slices.Equal(refs, want) {
		t.Fatalf("refs = %v, want %v", refs, want)
	}
}
