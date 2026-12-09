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
