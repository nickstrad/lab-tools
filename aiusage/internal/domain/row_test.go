package domain

import (
	"math"
	"testing"
	"testing/quick"
)

func TestPercentConservation(t *testing.T) {
	if e := quick.Check(func(n uint16) bool {
		used := float64(n) / 655.35
		r, e := Percent("p", "window", used, "")
		if e != nil {
			return false
		}
		d := r.Data()
		return math.Abs(*d.Used+*d.Remaining-100) < 1e-9
	}, nil); e != nil {
		t.Fatal(e)
	}
	for _, v := range []float64{-1, 101, math.Inf(1), math.NaN()} {
		if _, e := Percent("p", "s", v, ""); e == nil {
			t.Fatal("accepted invalid percent")
		}
	}
	r, _ := Percent("p", "s", 5, "")
	d := r.Data()
	*d.Used = 100
	if *r.Data().Used != 5 {
		t.Fatal("aliased output")
	}
	if _, e := Percent("p", "bad\nscope", 0, ""); e == nil {
		t.Fatal("accepted control characters")
	}
}
