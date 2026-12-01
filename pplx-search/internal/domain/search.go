// Package domain defines immutable search values. Constructors validate external
// input; assertions document contracts for already constructed values.
package domain

import (
	"encoding/json"
	"errors"
	"strings"
)

func assert(ok bool) {
	if !ok {
		panic("domain invariant violated")
	}
}

func ClampCount(n int) int {
	if n < 1 {
		n = 1
	}
	if n > 10 {
		n = 10
	}
	assert(n >= 1 && n <= 10)
	return n
}

type Query struct {
	text    string
	count   int
	domains []string
}

func NewQuery(text string, count int, domains []string) (Query, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return Query{}, errors.New("a query is required (arguments or piped stdin)")
	}
	filters := make([]string, len(domains))
	for i, d := range domains {
		filters[i] = strings.TrimSpace(d)
		if filters[i] == "" {
			return Query{}, errors.New("domain must not be empty")
		}
	}
	q := Query{text, ClampCount(count), filters}
	q.AssertValid()
	return q, nil
}

// AssertValid checks the programmer contract when accepting a constructed Query.
func (q Query) AssertValid() {
	assert(q.text != "" && q.text == strings.TrimSpace(q.text))
	assert(q.count >= 1 && q.count <= 10)
	for _, d := range q.domains {
		assert(d != "" && d == strings.TrimSpace(d))
	}
}
func (q Query) Text() string      { return q.text }
func (q Query) Count() int        { return q.count }
func (q Query) Domains() []string { return append([]string(nil), q.domains...) }

type Hit struct{ title, url, snippet string }

func NewHit(title, url, snippet string) (Hit, error) {
	if strings.TrimSpace(url) == "" {
		return Hit{}, errors.New("result URL must not be empty")
	}
	h := Hit{title, url, snippet}
	assert(h.valid())
	return h, nil
}
func (h Hit) valid() bool     { return strings.TrimSpace(h.url) != "" }
func (h Hit) Title() string   { return h.title }
func (h Hit) URL() string     { return h.url }
func (h Hit) Snippet() string { return h.snippet }
func (h Hit) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Title   string `json:"title"`
		URL     string `json:"url"`
		Snippet string `json:"snippet"`
	}{h.title, h.url, h.snippet})
}

type Response struct{ hits []Hit }

// NewResponse validates hits before limiting them, so malformed upstream data
// cannot hide beyond the requested count. The stored slice never aliases input.
func NewResponse(hits []Hit, count int) (Response, error) {
	if count < 1 || count > 10 {
		return Response{}, errors.New("invalid result limit")
	}
	for _, h := range hits {
		if !h.valid() {
			return Response{}, errors.New("invalid result")
		}
	}
	if len(hits) > count {
		hits = hits[:count]
	}
	r := Response{append([]Hit{}, hits...)}
	assert(len(r.hits) <= count && r.hits != nil)
	return r, nil
}
func (r Response) Hits() []Hit { return append([]Hit{}, r.hits...) }
