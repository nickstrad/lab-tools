package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProcess(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "guide.md")
	source := filepath.Join(dir, "a.mmd")
	write := func(p, s string) {
		t.Helper()
		if err := os.WriteFile(p, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	marker := "<!-- draw-mermaid: a.mmd -->\r\n```mermaid\r\n"
	block := marker + "```\r\n"
	prefix := "````markdown\r\n" + block + "````\r\n"
	write(path, prefix+block+block)
	write(source, "graph TD\n A --> B\n")
	if process(path, false) == nil {
		t.Fatal("missed stale embed")
	}
	if err := process(path, true); err != nil {
		t.Fatal(err)
	}
	if err := process(path, false); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != prefix+strings.Repeat(marker+"graph TD\r\n A --> B\r\n```\r\n", 2) {
		t.Fatalf("%q %v", got, err)
	}
	for _, bad := range []string{"", marker, marker + "```text\n```", strings.Replace(block, "a.mmd", "missing.mmd", 1)} {
		if _, err := refresh(bad, dir); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	write(source, "```")
	if process(path, true) == nil {
		t.Fatal("accepted fence injection")
	}
}
