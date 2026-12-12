// Command embed synchronizes native Mermaid fences alongside terminal embeds.
package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var marker = regexp.MustCompile("^<!-- draw-mermaid: ([^[:space:]]+[.](mmd|mermaid)) -->$")
var opening = regexp.MustCompile("^[ ]{0,3}(`{3,}|~{3,})")

func refresh(input, dir string) (string, error) {
	newline := "\n"
	if strings.Contains(input, "\r\n") {
		newline = "\r\n"
	}
	lines := strings.Split(strings.ReplaceAll(input, "\r\n", "\n"), "\n")
	var out []string
	fence := ""
	count := 0
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		out = append(out, line)
		if fence != "" {
			s := strings.TrimSpace(line)
			if strings.HasPrefix(s, fence) && strings.Trim(s, fence[:1]) == "" {
				fence = ""
			}
			continue
		}
		if match := opening.FindStringSubmatch(line); match != nil {
			fence = match[1]
			continue
		}
		if !strings.HasPrefix(line, "<!-- draw-mermaid:") {
			continue
		}
		m := marker.FindStringSubmatch(line)
		if m == nil || i+1 >= len(lines) || lines[i+1] != "```mermaid" {
			return "", fmt.Errorf("line %d: expected Mermaid marker and fence", i+1)
		}
		src, err := os.ReadFile(filepath.Join(dir, m[1]))
		if err != nil {
			return "", err
		}
		body := strings.TrimRight(strings.ReplaceAll(string(src), "\r\n", "\n"), "\n")
		if strings.TrimSpace(body) == "" || strings.Contains(body, "```") {
			return "", fmt.Errorf("empty source or embedded fence in %s", m[1])
		}
		i += 2
		for i < len(lines) && lines[i] != "```" {
			if strings.HasPrefix(strings.TrimSpace(lines[i]), "```") || strings.HasPrefix(lines[i], "<!-- draw-mermaid:") {
				return "", errors.New("unexpected nested fence or marker")
			}
			i++
		}
		if i >= len(lines) {
			return "", errors.New("unterminated Mermaid fence")
		}
		out = append(out, "```mermaid", strings.ReplaceAll(body, "\n", newline), "```")
		count++
	}
	if count == 0 {
		return "", errors.New("no draw-mermaid markers")
	}
	return strings.Join(out, newline), nil
}

func process(path string, update bool) error {
	input, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	output, err := refresh(string(input), filepath.Dir(path))
	if err != nil {
		return err
	}
	if bytes.Equal(input, []byte(output)) {
		return nil
	}
	if !update {
		return errors.New("stale Mermaid embed")
	}
	return os.WriteFile(path, []byte(output), 0644)
}

func main() {
	if len(os.Args) < 3 || (os.Args[1] != "--update" && os.Args[1] != "--check") {
		fmt.Fprintln(os.Stderr, "usage: embed.sh --update|--check FILE.md ...")
		os.Exit(2)
	}
	for _, path := range os.Args[2:] {
		if err := process(path, os.Args[1] == "--update"); err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", path, err)
			os.Exit(1)
		}
	}
}
