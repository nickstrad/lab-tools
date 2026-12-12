package main

import (
	"errors"
	"fmt"
	"html"
	"math"
	"sort"
	"strings"
)

type frame struct {
	name     string
	weight   float64
	children map[string]*frame
}

// Fold exclusive stack weights into inclusive frame widths.
func fold(rows []sample) (*frame, int, error) {
	root := &frame{name: "all"}
	depth := 0
	for _, row := range rows {
		stack := strings.Split(row.label, ";")
		if len(stack) > 24 {
			return nil, 0, errors.New("more than 24 frames in stack")
		}
		depth = max(depth, len(stack))
		parent := root
		root.weight += row.value
		for _, name := range stack {
			if strings.TrimSpace(name) == "" {
				return nil, 0, errors.New("empty frame in stack")
			}
			if parent.children == nil {
				parent.children = make(map[string]*frame)
			}
			child := parent.children[name]
			if child == nil {
				child = &frame{name: name}
				parent.children[name] = child
			}
			child.weight += row.value
			parent = child
		}
	}
	if root.weight == 0 || math.IsInf(root.weight, 0) {
		return nil, 0, errors.New("expected a positive finite total profile weight")
	}
	return root, depth, nil
}

func (f *frame) draw(b *strings.Builder, x float64, y int, total float64) {
	width := 960 * (f.weight / total)
	color := []string{"#ffce72", "#ffac79", "#ff997e"}[(y/30)%3]
	name := html.EscapeString(f.name)
	fmt.Fprintf(b, `<g><title>%s = %s</title><rect x="%.3f" y="%d" width="%.3f" height="29" fill="%s" stroke="white"/>`, name, format(f.weight), x, y, width, color)
	if float64(len(f.name)*10+12) < width {
		fmt.Fprintf(b, `<text x="%.3f" y="%d">%s</text>`, x+6, y+19, name)
	}
	b.WriteString("</g>\n")
	names := make([]string, 0, len(f.children))
	for name := range f.children {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		child := f.children[name]
		child.draw(b, x, y-30, total)
		x += 960 * (child.weight / total)
	}
}

func (c chart) flameSVG() string {
	var b strings.Builder
	y := 48 + 30*c.depth
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 992 %d" font-family="monospace" font-size="15" fill="#241a14"><title>Stack weights</title><rect width="100%%" height="100%%" fill="white"/><text x="16" y="28">Width = %s | total %s | callers below</text>`, y+45, html.EscapeString(c.unit), format(c.root.weight))
	c.root.draw(&b, 16, y, c.root.weight)
	b.WriteString("</svg>\n")
	return b.String()
}
