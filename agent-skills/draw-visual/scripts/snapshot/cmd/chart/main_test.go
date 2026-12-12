package main

import (
	"encoding/xml"
	"strings"
	"testing"
)

func TestCharts(t *testing.T) {
	for _, tt := range []struct{ kind, input, want string }{
		{"bars", "label,value\nx,0\n", "| 0"},
		{"flame", "label,value\nroot;read,2\nroot;write,3\n", "total 5"},
		{"utilization", `[{"label":"cpu","value":50}]`, strings.Repeat("█", 16) + " "},
		{"spark", "label,value\nx,0\ny,4\nz,8\n", "▁▅█"},
		{"timeline", "label,value,start\nwork,3,2\n", "2 + 3"},
		{"histogram", "label,value\na,0\nb,10\nc,10\nd,100\n", "count, max 2 | n=4"},
	} {
		args := []string{"-kind", tt.kind, "-unit", "ms", "-step", "10", "-bins", "3"}
		var out strings.Builder
		if err := run(args, strings.NewReader(tt.input), &out); err != nil || !strings.Contains(out.String(), tt.want) {
			t.Errorf("%s: %v %q", tt.kind, err, out.String())
		}
		out.Reset()
		if err := run(append(args, "-svg"), strings.NewReader(tt.input), &out); err != nil {
			t.Fatal(err)
		}
		if err := xml.Unmarshal([]byte(out.String()), new(any)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBadInput(t *testing.T) {
	for _, s := range []string{"", "label,value\na,NaN", "label,value\na,101", "label,value\na,-1", "label,value\na,", "label,value\n\x1b,5", `[{"label":"a","value":null}]`, `[{"label":"a","value":4}]true`, "wrong,value\na,1"} {
		var out strings.Builder
		if err := run([]string{"-kind", "utilization"}, strings.NewReader(s), &out); err == nil || out.Len() > 0 {
			t.Errorf("accepted %q", s)
		}
	}
}

func TestEscaping(t *testing.T) {
	var out strings.Builder
	if err := run([]string{"-unit", "<s>", "-svg"}, strings.NewReader("label,value\n<script>,1"), &out); err != nil || strings.Contains(out.String(), "<script>") || !strings.Contains(out.String(), "&lt;s&gt;") {
		t.Fatalf("%v %s", err, out.String())
	}
}

func TestFold(t *testing.T) {
	f, d, err := fold([]sample{{label: "serve;read", value: 2}, {label: "serve;write", value: 5}, {label: "serve", value: 1}})
	if err != nil || d != 2 || f.weight != 8 || f.children["serve"].weight != 8 || f.children["serve"].children["read"].weight != 2 {
		t.Fatalf("%v %v %v", f, d, err)
	}
}

func TestDecimalBoundary(t *testing.T) {
	rows, err := histogram([]sample{{value: 0.3}, {value: 0.299}}, 0.1, 5)
	if err != nil || rows[3].value != 1 || rows[2].value != 1 || rows[3].label != "[0.3, 0.4)" {
		t.Fatalf("%v %v", rows, err)
	}
}

func TestLongStack(t *testing.T) {
	input := "label,value\nmain;handler;" + strings.Repeat("x", 40) + ",1\n"
	var output strings.Builder
	if err := run([]string{"-kind", "flame", "-unit", "samples", "-svg"}, strings.NewReader(input), &output); err != nil {
		t.Fatal(err)
	}
}
