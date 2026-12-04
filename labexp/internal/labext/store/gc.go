package store

import (
	"fmt"
	"sort"
	"strings"

	"github.com/nickstrad/lab-tools/labexp/internal/labext"
)

// DefaultKeep is how many good commits per artifact GC keeps by default.
const DefaultKeep = 5

// CommitRef names one commit of one artifact.
type CommitRef struct {
	Name   string `json:"name"`
	Commit string `json:"commit"` // full commit or unique prefix of 7+ hex digits
}

// ParseCommitRef parses "name@commit".
func ParseCommitRef(s string) (CommitRef, error) {
	n, c, ok := strings.Cut(s, "@")
	if !ok || !labext.ValidName(n) || c == "" {
		return CommitRef{}, fmt.Errorf("%w: %q must be name@commit", labext.ErrInvalid, s)
	}
	return CommitRef{Name: n, Commit: c}, nil
}

// GCOptions control one collection.
type GCOptions struct {
	Keep        int         // newest good commits kept per artifact (default DefaultKeep)
	KeepCommits []CommitRef // commits kept regardless
	DryRun      bool
}

// GCKept is a commit GC keeps and why.
type GCKept struct {
	Commit string   `json:"commit"`
	Why    []string `json:"why"` // current, newest, named
}

// GCArtifact is the outcome for one artifact.
type GCArtifact struct {
	Name       string   `json:"name"`
	Kept       []GCKept `json:"kept"`
	Deleted    []string `json:"deleted"`
	FreedBytes int64    `json:"freed_bytes"`
	Problems   []string `json:"problems"`
}

// GCResult is the outcome of GC.
type GCResult struct {
	DryRun    bool         `json:"dry_run"`
	Keep      int          `json:"keep"`
	Artifacts []GCArtifact `json:"artifacts"`
}

// GC keeps, per artifact, the newest Keep good commits, the current commit
// and every named commit, and deletes the other bundles. Write permission is
// restored inside a bundle before it is removed, and symlinks are never
// followed. Logs, build records and descriptor copies are kept, so a deleted
// bundle can be rebuilt (Rebuild). Stale scratch trees are removed too.
func (s *Store) GC(opt GCOptions) (GCResult, error) {
	if opt.Keep == 0 {
		opt.Keep = DefaultKeep
	}
	if opt.Keep < 1 {
		return GCResult{}, fmt.Errorf("%w: keep must be at least 1", labext.ErrInvalid)
	}
	unlock, err := s.lock(nil)
	if err != nil {
		return GCResult{}, err
	}
	defer unlock()

	names, err := s.Names()
	if err != nil {
		return GCResult{}, err
	}
	// Resolve named commits first: a typo must not delete anything.
	named := map[string]map[string]bool{}
	for _, ref := range opt.KeepCommits {
		if err := checkName(ref.Name); err != nil {
			return GCResult{}, err
		}
		full, err := s.ExpandCommit(ref.Name, ref.Commit)
		if err != nil {
			return GCResult{}, fmt.Errorf("--keep-commit %s@%s: %w", ref.Name, ref.Commit, err)
		}
		if _, err := s.Lookup(ref.Name, full); err != nil {
			return GCResult{}, fmt.Errorf("--keep-commit %s@%s: %w", ref.Name, ref.Commit, err)
		}
		if named[ref.Name] == nil {
			named[ref.Name] = map[string]bool{}
		}
		named[ref.Name][full] = true
	}

	res := GCResult{DryRun: opt.DryRun, Keep: opt.Keep, Artifacts: []GCArtifact{}}
	for _, name := range names {
		ga := GCArtifact{Name: name, Kept: []GCKept{}, Deleted: []string{}, Problems: []string{}}
		bundles, err := s.List(name) // newest first
		if err != nil {
			return res, err
		}
		why := map[string][]string{}
		if cur, err := s.Current(name); err == nil {
			why[cur.Commit] = append(why[cur.Commit], "current")
		}
		for i, b := range bundles {
			if i < opt.Keep {
				why[b.Commit] = append(why[b.Commit], "newest")
			}
		}
		for c := range named[name] {
			why[c] = append(why[c], "named")
		}
		known := map[string]bool{}
		for _, b := range bundles {
			known[b.Commit] = true
		}
		// Commit directories List could not read are reported, never deleted.
		all, err := s.commits(name)
		if err != nil {
			return res, err
		}
		for _, c := range all {
			if !known[c] {
				ga.Problems = append(ga.Problems, fmt.Sprintf("%s: unreadable bundle left alone", c))
			}
		}
		for _, b := range bundles {
			if w := why[b.Commit]; len(w) > 0 {
				ga.Kept = append(ga.Kept, GCKept{Commit: b.Commit, Why: w})
				continue
			}
			ga.Deleted = append(ga.Deleted, b.Commit)
			ga.FreedBytes += treeSize(b.Dir)
		}
		sort.Strings(ga.Deleted)
		if !opt.DryRun {
			for _, c := range ga.Deleted {
				if err := removeTree(s.bundleDir(name, c)); err != nil {
					ga.Problems = append(ga.Problems, fmt.Sprintf("%s: %v", c, err))
				}
			}
			if err := s.sweepTemp(name); err != nil {
				ga.Problems = append(ga.Problems, err.Error())
			}
		}
		res.Artifacts = append(res.Artifacts, ga)
	}
	return res, nil
}
