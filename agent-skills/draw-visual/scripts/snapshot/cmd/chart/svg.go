package main

import (
	"fmt"
	"html"
	"strings"

	"github.com/mattn/go-runewidth"
)

// SVG is standalone and contains no external resources or active content.
func (c chart) svg() string {
	var b strings.Builder
	height := 64 + len(c.rows)*32
	left, right := 24, 60
	for _, s := range c.rows {
		left = max(left, 36+10*runewidth.StringWidth(s.label))
		right = max(right, 36+10*len(c.annotation(s)))
	}
	width := max(700, left+400+right)
	if c.kind == "spark" {
		height = 256
		width = 850
	}
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" role="img"><title>%s</title>
<rect width="100%%" height="100%%" fill="#f8fafc"/>
<g font-family="monospace" font-size="15" fill="#183348">
<text x="16" y="28" font-weight="bold">%s</text>
`, width, height, html.EscapeString(c.title()), html.EscapeString(c.title()))
	if c.kind == "spark" {
		var points strings.Builder
		for i, s := range c.rows {
			x := 24 + 802*float64(i)/float64(max(1, len(c.rows)-1))
			y := 204 - 150*c.ratio(s.value)
			fmt.Fprintf(&points, "%.2f,%.2f ", x, y)
			fmt.Fprintf(&b, `<circle cx="%.2f" cy="%.2f" r="4" fill="#006961"><title>%s = %s</title></circle>`, x, y, html.EscapeString(s.label), format(s.value))
		}
		fmt.Fprintf(&b, `<polyline fill="none" stroke="#006961" stroke-width="2" points="%s"/><text x="24" y="236">%s to %s</text>`, points.String(), html.EscapeString(c.rows[0].label), html.EscapeString(c.rows[len(c.rows)-1].label))
	} else {
		span := width - left - right
		for i, s := range c.rows {
			y := 48 + i*32
			fmt.Fprintf(&b, `<text x="16" y="%d">%s</text><rect x="%d" y="%d" width="%d" height="18" fill="#dce8ed"/><rect x="%.3f" y="%d" width="%.3f" height="18" fill="#006961"/><text x="%d" y="%d">%s</text>
`, y+14, html.EscapeString(s.label), left, y, span, float64(left)+float64(span)*c.ratio(s.start), y, float64(span)*c.ratio(s.value), width-right+12, y+14, c.annotation(s))
		}
	}
	b.WriteString("</g></svg>\n")
	return b.String()
}
