// Package legacy parses a pre-sstate coordination folder
// (chunks/<id>.md with YAML-ish front matter, claims/<id> markers and an
// append-only log.md) into a domain.LegacyPlan. Parsing is tolerant of CRLF
// line endings, missing front matter and quoted values; it never writes.
package legacy

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/nickstrad/lab-tools/sstate/internal/domain"
)

// MaxFileSize bounds each file read from a legacy folder.
const MaxFileSize = 1 << 20

func normalize(s string) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	s = strings.ReplaceAll(s, "\x00", "")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return strings.TrimPrefix(s, "\ufeff")
}

// FrontMatter splits a Markdown file into front-matter key/values and body.
// Without a leading "---" line the whole text is the body. Scalars are
// unquoted; block lists ("key:" followed by "- item" lines) are joined as
// "[a, b]" so ParseList handles both forms.
func FrontMatter(text string) (map[string]string, string) {
	text = normalize(text)
	fields := map[string]string{}
	lines := strings.Split(text, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return fields, strings.TrimSpace(text)
	}
	end := -1
	for i := 1; i < len(lines); i++ {
		if t := strings.TrimSpace(lines[i]); t == "---" || t == "..." {
			end = i
			break
		}
	}
	if end < 0 {
		return fields, strings.TrimSpace(text)
	}
	var lastKey string
	var list []string
	flush := func() {
		if lastKey != "" && list != nil {
			fields[lastKey] = "[" + strings.Join(list, ", ") + "]"
		}
		list = nil
	}
	for _, line := range lines[1:end] {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if strings.HasPrefix(t, "- ") && lastKey != "" && fields[lastKey] == "" {
			list = append(list, unquote(strings.TrimSpace(t[2:])))
			continue
		}
		k, v, ok := strings.Cut(t, ":")
		if !ok {
			continue
		}
		flush()
		k = strings.ToLower(strings.TrimSpace(k))
		fields[k] = unquote(strings.TrimSpace(v))
		lastKey = k
	}
	flush()
	return fields, strings.TrimSpace(strings.Join(lines[end+1:], "\n"))
}

func unquote(v string) string {
	if len(v) >= 2 && (v[0] == '"' && v[len(v)-1] == '"' || v[0] == '\'' && v[len(v)-1] == '\'') {
		inner := v[1 : len(v)-1]
		if v[0] == '"' {
			inner = strings.ReplaceAll(inner, `\"`, `"`)
		} else {
			inner = strings.ReplaceAll(inner, `''`, `'`)
		}
		return inner
	}
	return v
}

// ParseList parses "[a, b]", "a, b", "[]", "-" or "" into items.
func ParseList(v string) []string {
	v = strings.TrimSpace(v)
	v = strings.TrimSuffix(strings.TrimPrefix(v, "["), "]")
	var out []string
	for _, item := range strings.Split(v, ",") {
		item = unquote(strings.TrimSpace(item))
		if !domain.LegacyUnset(item) {
			out = append(out, item)
		}
	}
	return out
}

// ParseChunk parses one chunks/<file> into a LegacyChunk. fileID is the
// file name without ".md", used when front matter has no id.
func ParseChunk(fileID, text string) (domain.LegacyChunk, []string, error) {
	f, body := FrontMatter(text)
	var warns []string
	id := f["id"]
	if id == "" {
		id = fileID
	}
	slug, err := domain.NewSlug(id)
	if err != nil {
		return domain.LegacyChunk{}, nil, fmt.Errorf("chunk file %s: %w", fileID, err)
	}
	if f["id"] != "" && f["id"] != fileID {
		warns = append(warns, fmt.Sprintf("chunk file %s.md declares id %s; using the declared id", fileID, f["id"]))
	}
	c := domain.LegacyChunk{Slug: slug, Title: f["title"], Side: f["side"], Owner: f["owner"], Agent: f["agent"],
		State: f["state"], Heartbeat: f["heartbeat"], Branch: f["branch"], Worktree: f["worktree"], Output: f["output"],
		BlockedOn: f["blocked_on"], Body: body}
	if c.State == "" {
		c.State = "unclaimed"
	}
	st, ok := domain.MapLegacyState(c.State)
	if !ok {
		warns = append(warns, fmt.Sprintf("chunk %s: unknown legacy state %q imported as todo", slug, c.State))
	}
	c.Status = st
	for _, d := range ParseList(f["depends_on"]) {
		ds, err := domain.NewSlug(d)
		if err != nil {
			warns = append(warns, fmt.Sprintf("chunk %s: dependency %q is not a valid id; skipped", slug, d))
			continue
		}
		c.DependsOn = append(c.DependsOn, ds)
	}
	return c, warns, nil
}

// ParseLog splits log.md into its preamble and entries. An entry starts at a
// "## " or "### " heading whose first word is a timestamp, in either form:
//
//	### 2026-12-02T02:13:58Z opus — init shared_state
//	## 2026-12-02T02:13:59.114036+00:00 — Astra
//
// The actor is the word before the dash, or else the first word after it,
// lowercased. Headings without a timestamp stay in the current entry.
func ParseLog(text string) (string, []domain.LegacyNote) {
	lines := strings.Split(normalize(text), "\n")
	var pre []string
	var notes []domain.LegacyNote
	var cur *domain.LegacyNote
	var body []string
	finish := func() {
		if cur != nil {
			cur.Body = strings.TrimSpace(strings.Join(body, "\n"))
			notes = append(notes, *cur)
		}
		body = nil
	}
	for _, line := range lines {
		if n, ok := parseHeading(line); ok {
			finish()
			cur = &n
			continue
		}
		if cur == nil {
			pre = append(pre, line)
		} else {
			body = append(body, line)
		}
	}
	finish()
	return strings.TrimSpace(strings.Join(pre, "\n")), notes
}

func parseHeading(line string) (domain.LegacyNote, bool) {
	var rest string
	switch {
	case strings.HasPrefix(line, "### "):
		rest = line[4:]
	case strings.HasPrefix(line, "## "):
		rest = line[3:]
	default:
		return domain.LegacyNote{}, false
	}
	rest = strings.TrimSpace(rest)
	ts, after, _ := strings.Cut(rest, " ")
	t, err := parseLegacyTime(ts)
	if err != nil {
		return domain.LegacyNote{}, false
	}
	n := domain.LegacyNote{TS: ts, Time: &t, Heading: strings.TrimSpace(line)}
	after = strings.TrimSpace(after)
	before, tail, found := cutDash(after)
	raw := strings.TrimSpace(before)
	if !found || raw == "" {
		raw = strings.TrimSpace(tail)
		if !found {
			raw = after
		}
	}
	if fields := strings.Fields(raw); len(fields) > 0 {
		raw = fields[0]
	}
	n.RawActor = raw
	if a, err := domain.NewActor(strings.ToLower(strings.Trim(raw, ",:;"))); err == nil {
		n.Actor = a
	}
	return n, true
}

func cutDash(s string) (string, string, bool) {
	for _, sep := range []string{"—", "–", " - "} {
		if b, a, ok := strings.Cut(s, sep); ok {
			return b, a, true
		}
	}
	return s, "", false
}

func parseLegacyTime(s string) (time.Time, error) {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04Z07:00", "2006-01-02T15:04:05.999999999-07:00"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, errors.New("not a timestamp")
}

func readBounded(fsys fs.FS, name string) (string, error) {
	info, err := fs.Stat(fsys, name)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", name)
	}
	if info.Size() > MaxFileSize {
		return "", fmt.Errorf("%s is larger than %d bytes", name, MaxFileSize)
	}
	b, err := fs.ReadFile(fsys, name)
	return string(b), err
}

// Read parses a legacy folder. slug names the plan (normally the folder
// name). Missing chunks/, claims/ or log.md are tolerated.
func Read(fsys fs.FS, slug domain.Slug) (domain.LegacyPlan, error) {
	slug.AssertValid()
	lp := domain.LegacyPlan{Slug: slug}
	if info, err := fs.Stat(fsys, "."); err != nil {
		return lp, err
	} else if !info.IsDir() {
		return lp, errors.New("not a directory")
	}
	claims := map[string]string{}
	if entries, err := fs.ReadDir(fsys, "claims"); err == nil {
		for _, e := range entries {
			if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			text, err := readBounded(fsys, path.Join("claims", e.Name()))
			if err != nil {
				return lp, err
			}
			claims[e.Name()] = strings.TrimSpace(normalize(text))
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return lp, err
	}
	entries, err := fs.ReadDir(fsys, "chunks")
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return lp, err
	}
	used := map[string]bool{}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".md") {
			continue
		}
		text, err := readBounded(fsys, path.Join("chunks", name))
		if err != nil {
			return lp, err
		}
		c, warns, err := ParseChunk(strings.TrimSuffix(name, ".md"), text)
		if err != nil {
			return lp, err
		}
		lp.Warnings = append(lp.Warnings, warns...)
		if claim, ok := claims[c.Slug.String()]; ok {
			used[c.Slug.String()] = true
			c.Claim = claim
			if domain.LegacyUnset(c.Owner) {
				if f := strings.Fields(claim); len(f) > 0 {
					c.Owner = f[0]
				}
			}
		}
		lp.Chunks = append(lp.Chunks, c)
	}
	sort.Slice(lp.Chunks, func(i, j int) bool { return lp.Chunks[i].Slug.String() < lp.Chunks[j].Slug.String() })
	for id := range claims {
		if !used[id] {
			lp.Warnings = append(lp.Warnings, fmt.Sprintf("claim marker claims/%s has no chunk file; ignored", id))
		}
	}
	if text, err := readBounded(fsys, "log.md"); err == nil {
		lp.Description, lp.Notes = ParseLog(text)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return lp, err
	}
	sort.Strings(lp.Warnings)
	return lp, nil
}
