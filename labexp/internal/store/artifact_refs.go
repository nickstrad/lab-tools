package store

import (
	"context"
	"fmt"
)

// KeptArtifactCommits returns "name@commit" for the artifact build that the
// newest run of each non-empty failure fingerprint executed from, so artifact
// GC can keep the bundles a still-kept failure needs for replay. ok is false
// when the runs table has no artifact_name/artifact_commit columns yet
// (build item B13 not applied); the result is then empty by design.
func (s *Store) KeptArtifactCommits(ctx context.Context) (refs []string, ok bool, err error) {
	cols := map[string]bool{}
	rows, err := s.read.QueryContext(ctx, `SELECT name FROM pragma_table_info('runs')`)
	if err != nil {
		return nil, false, err
	}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return nil, false, err
		}
		cols[n] = true
	}
	if err := rows.Close(); err != nil {
		return nil, false, err
	}
	if !cols["artifact_name"] || !cols["artifact_commit"] {
		return []string{}, false, nil
	}
	out, err := s.read.QueryContext(ctx, `SELECT DISTINCT COALESCE(r.artifact_name, ''), COALESCE(r.artifact_commit, '') FROM runs r
		WHERE r.id IN (SELECT MAX(id) FROM runs WHERE failure_fingerprint <> '' GROUP BY experiment_id, failure_fingerprint)
		  AND COALESCE(r.artifact_name, '') <> '' AND COALESCE(r.artifact_commit, '') <> ''
		ORDER BY 1, 2`)
	if err != nil {
		return nil, true, err
	}
	defer out.Close()
	refs = []string{}
	for out.Next() {
		var n, c string
		if err := out.Scan(&n, &c); err != nil {
			return nil, true, err
		}
		refs = append(refs, fmt.Sprintf("%s@%s", n, c))
	}
	return refs, true, out.Err()
}
