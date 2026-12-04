package yamlcheck

import (
	"errors"
	"testing"
)

func TestRejectAnchors(t *testing.T) {
	bad := map[string]string{
		"anchor":      "a: &x 1\n",
		"alias":       "a: &x 1\nb: *x\n",
		"merge":       "a: &x {k: 1}\nb:\n  <<: *x\n",
		"second doc":  "a: 1\n---\nb: &y 2\n",
		"nested seq":  "l:\n  - &z [1]\n",
		"anchor map":  "m: &m\n  k: v\n",
		"alias value": "k: &a v\nl: [*a]\n",
	}
	for name, doc := range bad {
		if err := RejectAnchors([]byte(doc)); !errors.Is(err, ErrAnchor) {
			t.Errorf("%s: want ErrAnchor, got %v", name, err)
		}
	}
	good := []string{"", "a: 1\n", "a: '&x *y <<'\nb: [1, 2]\n", "# &c *d\nk: v # &e\n", "k: {a: 1}\n", "{"}
	for _, doc := range good {
		if err := RejectAnchors([]byte(doc)); err != nil {
			t.Errorf("%q: unexpected %v", doc, err)
		}
	}
}

func FuzzRejectAnchors(f *testing.F) {
	for _, s := range []string{"a: &x 1\nb: *x", "k: v", "<<: *a", "---\n- &a x\n"} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, b []byte) { _ = RejectAnchors(b) })
}
