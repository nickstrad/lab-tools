package openrouter

import (
	"math"
	"testing"
)

func TestOpenRouterParser(t *testing.T) {
	for _, tc := range []struct {
		body   string
		used   float64
		capped bool
	}{
		{`{"data":{"usage":228.19,"limit":230,"limit_remaining":218.62,"limit_reset":"monthly"}}`, 11.38, true},
		{`{"data":{"usage":0,"limit":0,"limit_remaining":0,"limit_reset":null}}`, 0, true},
		{`{"data":{"usage":12,"limit":null,"limit_remaining":null,"limit_reset":null}}`, 12, false},
	} {
		rows, e := Parse([]byte(tc.body), "vm-1")
		if e != nil {
			t.Fatal(e)
		}
		d := rows[0].Data()
		if math.Abs(*d.Used-tc.used) > 1e-8 || (d.Limit != nil) != tc.capped || d.Scope != "vm-1" {
			t.Fatal(d)
		}
	}
	for _, body := range []string{`null`, `{}`, `{"data":{}}`, `{"data":{"usage":-1}}`, `{"data":{"usage":1,"limit":4}}`, `{"data":{"usage":1,"limit":4,"limit_remaining":5}}`, `{"data":{"usage":1,"limit":4,"limit_remaining":-1}}`, `{"data":{"usage":1,"limit_reset":"secret"}}`, `{"data":{"usage":"1"}}`, `{"data":{"usage":1}} trailing`} {
		if _, e := Parse([]byte(body), "key"); e == nil {
			t.Errorf("accepted %s", body)
		}
	}
}
