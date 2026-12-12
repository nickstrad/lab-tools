// Command chart renders bounded, ordered measurements without a browser.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"math/big"
	"os"
	"strconv"
	"strings"

	"github.com/mattn/go-runewidth"
)

func format(x float64) string { return strconv.FormatFloat(x, 'g', -1, 64) }

type chart struct {
	root       *frame
	depth      int
	kind, unit string
	rows       []sample
	scale      float64
}

func histogram(samples []sample, step float64, bins int) ([]sample, error) {
	if step <= 0 || math.IsNaN(step) || bins < 2 || bins > 32 || math.IsInf(step*float64(bins), 0) {
		return nil, errors.New("histogram needs positive -step and 2..32 -bins including overflow")
	}
	rows := make([]sample, bins)
	// Multiply the decimal step before rounding each edge to float64.
	quantum, _ := new(big.Rat).SetString(format(step))
	edges := make([]float64, bins)
	for i := range edges {
		edges[i], _ = new(big.Rat).Mul(quantum, big.NewRat(int64(i), 1)).Float64()
	}
	for i := range rows {
		lower := format(edges[i])
		rows[i].label = ">= " + lower
		if i < bins-1 {
			rows[i].label = "[" + lower + ", " + format(edges[i+1]) + ")"
		}
	}
	for _, s := range samples {
		i := 0
		for i < bins-1 && s.value >= edges[i+1] {
			i++
		}
		rows[i].value++
	}
	return rows, nil
}

func (c *chart) prepare(step float64, bins int) error {
	switch c.kind {
	case "flame":
		root, depth, err := fold(c.rows)
		if err != nil {
			return err
		}
		c.root, c.depth, c.scale = root, depth, root.weight
	case "histogram":
		rows, err := histogram(c.rows, step, bins)
		if err != nil {
			return err
		}
		c.rows = rows
	case "utilization":
		c.unit = "%"
		c.scale = 100
	case "bars", "spark", "timeline":
	default:
		return errors.New("unknown kind, use bars, utilization, histogram, spark, flame or timeline")
	}
	if !validLabel(c.unit) || runewidth.StringWidth(c.unit) > 12 {
		return errors.New("provide -unit with 1..12 printable columns")
	}
	if len(c.rows) > 64 {
		return errors.New("more than 64 marks, aggregate first")
	}
	for _, s := range c.rows {
		if c.kind == "utilization" && s.value > 100 {
			return errors.New("utilization exceeds 100 percent")
		}
		c.scale = math.Max(c.scale, s.start+s.value)
	}
	return nil
}

func (c chart) title() string {
	if c.kind == "flame" {
		return "Stacks | total " + format(c.scale) + " " + c.unit
	}
	if c.kind == "histogram" {
		return "Bins in " + c.unit + " | count, max " + format(c.scale) + " | n=" + format(total(c.rows))
	}
	if c.kind == "timeline" {
		return "Time 0.." + format(c.scale) + " " + c.unit + " | start + duration"
	}
	return c.kind + " | 0.." + format(c.scale) + " " + c.unit
}

func total(rows []sample) float64 {
	var sum float64
	for _, s := range rows {
		sum += s.value
	}
	return sum
}

func (c chart) ratio(n float64) float64 {
	if c.scale == 0 {
		return 0
	}
	return n / c.scale
}

func (c chart) annotation(s sample) string {
	if c.kind == "timeline" {
		return format(s.start) + " + " + format(s.value)
	}
	return format(s.value)
}

func (c chart) text(width int) (string, error) {
	lines := []string{c.title()}
	if c.kind == "spark" {
		var b strings.Builder
		lo := c.scale
		for _, s := range c.rows {
			lo = math.Min(lo, s.value)
			b.WriteRune([]rune("▁▂▃▄▅▆▇█")[int(math.Round(c.ratio(s.value)*7))])
		}
		lines = append(lines, b.String(), c.rows[0].label+" to "+c.rows[len(c.rows)-1].label, "min "+format(lo)+" | max "+format(c.scale))
	} else {
		label, annotation := 0, 0
		for _, s := range c.rows {
			label = max(label, runewidth.StringWidth(s.label))
			annotation = max(annotation, len(c.annotation(s)))
		}
		cells := min(32, width-label-annotation-4)
		if cells < 4 {
			return "", errors.New("increase width or shorten labels")
		}
		for _, s := range c.rows {
			start := int(math.Round(c.ratio(s.start) * float64(cells)))
			end := int(math.Round(c.ratio(s.start+s.value) * float64(cells)))
			bar := strings.Repeat(" ", start) + strings.Repeat("█", end-start) + strings.Repeat(" ", cells-end)
			if s.value > 0 && start == end {
				pos := min(start, cells-1)
				bar = strings.Repeat(" ", pos) + "·" + strings.Repeat(" ", cells-pos-1)
			}
			lines = append(lines, s.label+strings.Repeat(" ", label-runewidth.StringWidth(s.label))+" |"+bar+"| "+c.annotation(s))
		}
	}
	for _, line := range lines {
		if runewidth.StringWidth(line) > width {
			return "", errors.New("chart exceeds requested width")
		}
	}
	return strings.Join(lines, "\n") + "\n", nil
}

func run(args []string, in io.Reader, out io.Writer) error {
	var c chart
	flags := flag.NewFlagSet("chart", flag.ContinueOnError)
	flags.StringVar(&c.kind, "kind", "bars", "bars, utilization, histogram, spark, flame or timeline")
	flags.StringVar(&c.unit, "unit", "", "measurement unit")
	step := flags.Float64("step", 0, "histogram bin width")
	bins := flags.Int("bins", 8, "histogram bins including overflow")
	width := flags.Int("width", 70, "text width (20..200)")
	svg := flags.Bool("svg", false, "emit SVG instead of text")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *width < 20 || *width > 200 {
		return errors.New("read measurements on stdin, width must be 20..200")
	}
	limitLabel := 32
	if c.kind == "flame" && *svg {
		limitLabel = 1024
	}
	rows, err := readSamples(in, c.kind == "timeline", limitLabel)
	if err != nil {
		return err
	}
	c.rows = rows
	if err = c.prepare(*step, *bins); err != nil {
		return err
	}
	var result string
	if *svg {
		if c.kind == "flame" {
			_, err = io.WriteString(out, c.flameSVG())
			return err
		}
		result = c.svg()
	} else if result, err = c.text(*width); err != nil {
		return err
	}
	_, err = io.WriteString(out, result)
	return err
}

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, "chart:", err)
		os.Exit(1)
	}
}
