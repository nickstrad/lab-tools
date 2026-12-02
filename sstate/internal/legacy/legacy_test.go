package legacy

import (
	"fmt"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/nickstrad/lab-tools/sstate/internal/domain"
)

const chunkFile = `---
id: c03-otel-collector
title: OpenTelemetry Collector packaging
side: astra
owner: astra
agent: sol-2
state: in-progress
depends_on: [c01-namespace-layout, "c02-x"]
heartbeat: 2026-12-02T03:10:00Z
branch: astra/c03-otel-collector
worktree: /home/nick/Software/lab-tools-c03-otel-collector
output: see #12
blocked_on: "-"
---

## Notes
- drafted
`

func TestParseChunk(t *testing.T) {
	for _, text := range []string{chunkFile, strings.ReplaceAll(chunkFile, "\n", "\r\n"), "\ufeff" + chunkFile} {
		c, warns, err := ParseChunk("c03-otel-collector", text)
		if err != nil || len(warns) != 0 {
			t.Fatal(err, warns)
		}
		if c.Slug.String() != "c03-otel-collector" || c.Title != "OpenTelemetry Collector packaging" || c.Side != "astra" || c.Owner != "astra" ||
			c.Status != domain.StatusInProgress || c.BlockedOn != "-" || c.Output != "see #12" || fmt.Sprint(c.DependsOn) != "[c01-namespace-layout c02-x]" ||
			c.Body != "## Notes\n- drafted" || c.Worktree != "/home/nick/Software/lab-tools-c03-otel-collector" {
			t.Fatalf("%+v", c)
		}
	}
}

func TestParseChunkVariants(t *testing.T) {
	// No front matter: id from file name, unclaimed.
	c, _, err := ParseChunk("c09", "just notes\r\n")
	if err != nil || c.Slug.String() != "c09" || c.Status != domain.StatusTodo || c.State != "unclaimed" || c.Body != "just notes" {
		t.Fatalf("%+v %v", c, err)
	}
	// Unterminated front matter is treated as body.
	c, _, err = ParseChunk("c10", "---\nid: zz\n")
	if err != nil || c.Slug.String() != "c10" {
		t.Fatal(c, err)
	}
	// Block-list deps, single quotes, unknown state, bad dep, id mismatch.
	text := "---\nid: 'c11'\nstate: weird\ndepends_on:\n  - c01\n  - 'Bad Dep'\ntitle: 'It''s'\n---\n"
	c, warns, err := ParseChunk("c11-file", text)
	if err != nil || c.Title != "It's" || c.Status != domain.StatusTodo || fmt.Sprint(c.DependsOn) != "[c01]" || len(warns) != 3 {
		t.Fatalf("%+v %v %v", c, warns, err)
	}
	if _, _, err := ParseChunk("Bad Name", "x"); err == nil {
		t.Fatal("invalid id accepted")
	}
	for in, want := range map[string]string{"[]": "[]", "-": "[]", "": "[]", "a, b": "[a b]", "[a,-, 'b']": "[a b]"} {
		got := ParseList(in)
		if fmt.Sprint(nonNil(got)) != want {
			t.Errorf("ParseList(%q) = %v", in, got)
		}
	}
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

const logFile = `# home-lab-platform — coordination log

Preamble line.

### 2026-12-02T02:13:58Z opus — init shared_state
Opus started first.
### not a timestamp heading stays in body

## 2026-12-02T02:13:59.114036+00:00 — Astra

Astra body.

### 2026-12-02T03:10Z ??? — note odd actor
body3
`

func TestParseLog(t *testing.T) {
	pre, notes := ParseLog(strings.ReplaceAll(logFile, "\n", "\r\n"))
	if pre != "# home-lab-platform — coordination log\n\nPreamble line." || len(notes) != 3 {
		t.Fatalf("%q %d", pre, len(notes))
	}
	if notes[0].Actor.String() != "opus" || notes[0].TS != "2026-12-02T02:13:58Z" || notes[0].Body != "Opus started first.\n### not a timestamp heading stays in body" {
		t.Fatalf("%+v", notes[0])
	}
	if notes[1].Actor.String() != "astra" || notes[1].Body != "Astra body." || notes[1].Time.Format("15:04:05.000000") != "02:13:59.114036" {
		t.Fatalf("%+v", notes[1])
	}
	if !notes[2].Actor.IsZero() || notes[2].RawActor != "???" || notes[2].Body != "body3" {
		t.Fatalf("%+v", notes[2])
	}
}

func TestRead(t *testing.T) {
	fsys := fstest.MapFS{
		"chunks/c03-otel-collector.md": {Data: []byte(chunkFile)},
		"chunks/c01.md":                {Data: []byte("---\nid: c01\nstate: unclaimed\nowner: -\n---\n")},
		"chunks/.c01.md.tmp":           {Data: []byte("partial")},
		"chunks/README.txt":            {Data: []byte("ignored")},
		"claims/c01":                   {Data: []byte("opus 2026-12-02T00:00:00Z\n")},
		"claims/c99":                   {Data: []byte("astra x")},
		"log.md":                       {Data: []byte(logFile)},
	}
	lp, err := Read(fsys, domain.MustSlug("hlp"))
	if err != nil {
		t.Fatal(err)
	}
	if len(lp.Chunks) != 2 || lp.Chunks[0].Slug.String() != "c01" || lp.Chunks[0].Owner != "opus" || lp.Chunks[0].Claim != "opus 2026-12-02T00:00:00Z" {
		t.Fatalf("%+v", lp.Chunks)
	}
	if len(lp.Notes) != 3 || len(lp.Warnings) != 1 || !strings.Contains(lp.Warnings[0], "c99") {
		t.Fatalf("%v", lp.Warnings)
	}
	// Empty folder is fine; a missing folder or oversized file is not.
	if lp, err := Read(fstest.MapFS{"x": {Data: nil}}, domain.MustSlug("e")); err != nil || len(lp.Chunks) != 0 {
		t.Fatal(err)
	}
	if _, err := Read(fstest.MapFS{"chunks/a.md": {Data: make([]byte, MaxFileSize+1)}}, domain.MustSlug("e")); err == nil {
		t.Fatal("oversized file accepted")
	}
}

func FuzzFrontMatter(f *testing.F) {
	for _, s := range []string{chunkFile, "", "---", "---\n---", "---\nid: x\r\n---\r\nbody", "---\ndepends_on:\n- a\n- b\n---", "a: b", "\x00\xff"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, text string) {
		fields, _ := FrontMatter(text)
		for k := range fields {
			if strings.Contains(k, ":") {
				t.Fatalf("key %q contains ':'", k)
			}
		}
		c, _, err := ParseChunk("fuzz", text)
		if err == nil {
			c.Slug.AssertValid()
			if !c.Status.Valid() {
				t.Fatal("invalid status")
			}
			for _, d := range c.DependsOn {
				d.AssertValid()
			}
		}
		_ = ParseList(text)
	})
}

func FuzzParseLog(f *testing.F) {
	for _, s := range []string{logFile, "", "### ", "## 2026-12-02T02:13:58Z", "### 2026-12-02T02:13:58Z — — —", "## 2026-12-02T02:13:58Z X - y"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, text string) {
		_, notes := ParseLog(text)
		for _, n := range notes {
			if n.Time == nil {
				t.Fatal("entry without time")
			}
			if !n.Actor.IsZero() {
				n.Actor.AssertValid()
			}
		}
	})
}
