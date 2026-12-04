package report

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	lstore "github.com/nickstrad/lab-tools/labexp/internal/labext/store"
)

// openLabext opens the labext store read-only in effect (the store's read
// calls never write). It returns nil when there is no store yet.
func openLabext(root string) *lstore.Store {
	if strings.TrimSpace(root) == "" {
		return nil
	}
	if fi, err := os.Stat(filepath.Join(root, "artifacts")); err != nil || !fi.IsDir() {
		return nil
	}
	st, err := lstore.Open(root)
	if err != nil {
		return nil
	}
	return st
}

// artifactStatus summarizes each artifact: current commit, build age and the
// last build failure. "Source moved" means the builder has attempted a commit
// other than the current one (it records every attempt, good or failed).
// TODO(orchestrator): this does not probe the bare clone for an origin/main
// that the builder never attempted; labext-build.timer keeps that window short.
func artifactStatus(root string, now time.Time) ([]ArtifactInfo, string) {
	out := []ArtifactInfo{}
	st := openLabext(root)
	if st == nil {
		return out, "absent"
	}
	names, err := st.Names()
	if err != nil {
		return out, "present"
	}
	for _, name := range names {
		a := ArtifactInfo{Name: name, BuildAgeSec: -1}
		if p, err := st.Current(name); err == nil {
			a.CurrentCommit = p.Commit
			a.BuiltAt = domain.FormatTime(p.BuiltAt)
			a.BuildAgeSec = int64(max(now.Sub(p.BuiltAt), 0) / time.Second)
		}
		if recs, err := st.Builds(name); err == nil && len(recs) > 0 {
			newest := recs[len(recs)-1]
			a.NewestCommit = newest.Commit
			a.SourceMoved = newest.Commit != a.CurrentCommit
			for i := len(recs) - 1; i >= 0; i-- {
				if recs[i].Status == lstore.StatusFailed {
					a.LastFailure = recs[i].Commit
					a.LastFailureAt = domain.FormatTime(recs[i].StartedAt)
					a.LastFailureErr = recs[i].Error
					break
				}
			}
		}
		a.Stale = a.SourceMoved && (a.BuildAgeSec < 0 || time.Duration(a.BuildAgeSec)*time.Second > artifactStaleAfter)
		out = append(out, a)
	}
	return out, "present"
}

// BuildCount is one artifact's build attempts in a window.
type BuildCount struct {
	Name     string   `json:"name"`
	OK       int      `json:"ok"`
	Failed   int      `json:"failed"`
	Failures []string `json:"failures"` // "commit: first error line"
}

func buildCounts(root string, from, to time.Time) []BuildCount {
	out := []BuildCount{}
	st := openLabext(root)
	if st == nil {
		return out
	}
	names, _ := st.Names()
	for _, name := range names {
		recs, err := st.Builds(name)
		if err != nil {
			continue
		}
		c := BuildCount{Name: name, Failures: []string{}}
		for _, r := range recs {
			if r.StartedAt.Before(from) || !r.StartedAt.Before(to) {
				continue
			}
			if r.Status == lstore.StatusOK {
				c.OK++
			} else {
				c.Failed++
				c.Failures = append(c.Failures, short(r.Commit)+": "+r.Error)
			}
		}
		if c.OK+c.Failed > 0 {
			out = append(out, c)
		}
	}
	return out
}
