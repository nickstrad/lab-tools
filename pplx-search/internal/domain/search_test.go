package domain

import (
	"reflect"
	"strings"
	"testing"
	"testing/quick"
)

func TestQueryProperties(t *testing.T) {
	err := quick.Check(func(text string, n int, ds []string) bool {
		original := append([]string(nil), ds...)
		q, err := NewQuery(text, n, ds)
		valid := strings.TrimSpace(text) != ""
		for _, d := range ds {
			valid = valid && strings.TrimSpace(d) != ""
		}
		if !valid {
			return err != nil
		}
		if err != nil {
			return false
		}
		q.AssertValid()
		if q.Text() != strings.TrimSpace(text) || q.Count() != ClampCount(n) {
			return false
		}
		got := q.Domains()
		for i, d := range original {
			if got[i] != strings.TrimSpace(d) {
				return false
			}
		}
		if len(ds) > 0 {
			ds[0] = "changed"
			got[0] = "changed again"
			if q.Domains()[0] != strings.TrimSpace(original[0]) {
				return false
			}
		}
		return true
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
}
func TestClampProperties(t *testing.T) {
	if err := quick.Check(func(n int) bool {
		c := ClampCount(n)
		return c >= 1 && c <= 10 && (n < 1 && c == 1 || n > 10 && c == 10 || n >= 1 && n <= 10 && c == n) && ClampCount(c) == c
	}, nil); err != nil {
		t.Fatal(err)
	}
}
func TestResponseAndHit(t *testing.T) {
	for _, url := range []string{"", " \n"} {
		if _, err := NewHit("title", url, ""); err == nil {
			t.Fatal("accepted blank URL")
		}
	}
	h, err := NewHit("title", "https://example.com", "snippet")
	if err != nil {
		t.Fatal(err)
	}
	if h.Title() != "title" || h.URL() != "https://example.com" || h.Snippet() != "snippet" {
		t.Fatal("hit accessors")
	}
	hits := []Hit{h, h, h}
	r, err := NewResponse(hits, 2)
	if err != nil || len(r.Hits()) != 2 {
		t.Fatal(r, err)
	}
	hits[0] = Hit{}
	copy := r.Hits()
	copy[0] = Hit{}
	if !reflect.DeepEqual(r.Hits(), []Hit{h, h}) {
		t.Fatal("response aliases mutable slice")
	}
	for _, n := range []int{0, 11} {
		if _, err := NewResponse(nil, n); err == nil {
			t.Fatal("invalid count accepted")
		}
	}
	if _, err := NewResponse([]Hit{h, {}}, 1); err == nil {
		t.Fatal("invalid excess hit accepted")
	}
	r, err = NewResponse(nil, 10)
	if err != nil || r.Hits() == nil {
		t.Fatal("empty must be array")
	}
}
func TestZeroQueryAsserts(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("zero query did not assert")
		}
	}()
	Query{}.AssertValid()
}
