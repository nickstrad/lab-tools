package command

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCommandBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name, script string
		fail         bool
	}{
		{"ok", "printf '{\"schemaVersion\":1}'", false},
		{"error", "echo secret >&2; exit 1", true},
		{"oversize", "head -c 1048577 /dev/zero", true},
		{"cancel", "exec sleep 10", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "usage")
			if e := os.WriteFile(p, []byte("#!/bin/sh\n"+tc.script+"\n"), 0700); e != nil {
				t.Fatal(e)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()
			_, e := Run(ctx, p, "usage", "--json")
			if (e != nil) != tc.fail {
				t.Fatal(e)
			}
			if e != nil && strings.Contains(e.Error(), "secret") {
				t.Fatal("stderr leaked")
			}
		})
	}
}

func TestResolveFallsBackToLocalBin(t *testing.T) {
	home := t.TempDir()
	bin := filepath.Join(home, ".local", "bin")
	if e := os.MkdirAll(bin, 0700); e != nil {
		t.Fatal(e)
	}
	p := filepath.Join(bin, "usage-cli")
	if e := os.WriteFile(p, []byte("#!/bin/sh\nprintf ok\n"), 0700); e != nil {
		t.Fatal(e)
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", "/usr/bin:/bin")
	if got := Resolve("usage-cli"); got != p {
		t.Fatalf("Resolve = %q, want %q", got, p)
	}
	out, e := Run(context.Background(), "usage-cli")
	if e != nil || string(out) != "ok" {
		t.Fatalf("Run = %q, %v", out, e)
	}
	if got := Resolve("no-such-usage-cli"); got != "no-such-usage-cli" {
		t.Fatalf("missing command resolved to %q", got)
	}
	if got := Resolve("/abs/usage"); got != "/abs/usage" {
		t.Fatalf("path changed to %q", got)
	}
}

func TestResolvePrefersPath(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "usage-cli")
	if e := os.WriteFile(p, []byte("#!/bin/sh\n"), 0700); e != nil {
		t.Fatal(e)
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", dir)
	if got := Resolve("usage-cli"); got != p {
		t.Fatalf("Resolve = %q, want %q", got, p)
	}
}
