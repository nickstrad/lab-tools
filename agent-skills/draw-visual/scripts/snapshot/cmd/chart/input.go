package main

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/mattn/go-runewidth"
)

type sample struct {
	label        string
	start, value float64
}

func validLabel(s string) bool {
	return utf8.ValidString(s) && strings.TrimSpace(s) != "" && strings.IndexFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) < 0
}

func number(s string) (float64, error) {
	n, err := strconv.ParseFloat(s, 64)
	if err != nil || n < 0 || math.IsInf(n, 0) || math.IsNaN(n) {
		return 0, fmt.Errorf("expected a finite nonnegative number, got %q", s)
	}
	return n, nil
}

// CSV and DuckDB JSON share the same column names. Preserve input order.
func readSamples(r io.Reader, timeline bool, limitLabel int) ([]sample, error) {
	const limit = 4 << 20
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if len(data) > limit {
		return nil, errors.New("input exceeds 4 MiB, aggregate first")
	}
	data = bytes.TrimSpace(data)
	if len(data) == 0 || !utf8.Valid(data) {
		return nil, errors.New("expected UTF-8 CSV or JSON rows")
	}
	var rows [][]string
	if data[0] == '[' {
		var items []struct {
			Label string   `json:"label"`
			Value *float64 `json:"value"`
			Start *float64 `json:"start"`
		}
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&items); err != nil {
			return nil, err
		}
		if err := decoder.Decode(new(any)); err != io.EOF {
			return nil, errors.New("unexpected trailing JSON")
		}
		for i, item := range items {
			if item.Value == nil || timeline != (item.Start != nil) {
				return nil, fmt.Errorf("row %d: require value and start only for timelines", i+1)
			}
			row := []string{item.Label, format(*item.Value)}
			if timeline {
				row = append(row, format(*item.Start))
			}
			rows = append(rows, row)
		}
	} else {
		records, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
		if err != nil {
			return nil, err
		}
		header := "label,value"
		if timeline {
			header += ",start"
		}
		if len(records) == 0 || strings.Join(records[0], ",") != header || len(records[0]) != strings.Count(header, ",")+1 {
			return nil, fmt.Errorf("expected CSV header %s", header)
		}
		rows = records[1:]
	}
	if len(rows) == 0 {
		return nil, errors.New("no observations")
	}
	result := make([]sample, 0, len(rows))
	for i, row := range rows {
		s := sample{label: row[0]}
		if !validLabel(s.label) || runewidth.StringWidth(s.label) > limitLabel {
			return nil, fmt.Errorf("row %d: expected a printable label up to %d columns", i+1, limitLabel)
		}
		s.value, err = number(row[1])
		if err == nil && timeline {
			s.start, err = number(row[2])
		}
		if err != nil {
			return nil, fmt.Errorf("row %d: %w", i+1, err)
		}
		if math.IsInf(s.start+s.value, 0) {
			return nil, fmt.Errorf("row %d: end overflows", i+1)
		}
		result = append(result, s)
	}
	return result, nil
}
