package labext

import (
	"errors"
	"strings"
	"testing"
)

const goodQueue = `apiVersion: labext/v1
kind: Queue
queue:
  - wrapper: a
    artifact: a/artifact.yaml
    manifest: a/labexp.yaml
    items:
      - {name: x, state: live}
      - {name: y}
  - wrapper: b
    artifact: b/artifact.yaml
    manifest: b/labexp.yaml
    items: [{name: z}]
`

func TestParseQueuePositions(t *testing.T) {
	q, err := ParseQueue([]byte(goodQueue))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range q.Positions() {
		got = append(got, p.Wrapper+"/"+p.Item)
		if p.N != len(got) {
			t.Fatalf("position %d for item %d", p.N, len(got))
		}
	}
	if strings.Join(got, ",") != "a/x,a/y,b/z" {
		t.Fatal(got)
	}
}

func TestParseQueueRejects(t *testing.T) {
	bad := map[string]string{
		"unknown field": strings.Replace(goodQueue, "kind: Queue", "kind: Queue\nzzz: 1", 1),
		"wrong kind":    strings.Replace(goodQueue, "kind: Queue", "kind: Other", 1),
		"wrong version": strings.Replace(goodQueue, "labext/v1", "labext/v2", 1),
		"anchor":        strings.Replace(goodQueue, "items:\n      - {name: x", "items: &i\n      - {name: x", 1),
		"dup item":      strings.Replace(goodQueue, "{name: y}", "{name: x}", 1),
		"dup wrapper":   strings.Replace(goodQueue, "wrapper: b", "wrapper: a", 1),
		"escaping path": strings.Replace(goodQueue, "a/labexp.yaml", "../labexp.yaml", 1),
		"abs path":      strings.Replace(goodQueue, "a/artifact.yaml", "/etc/passwd", 1),
		"no items":      strings.Replace(goodQueue, "items: [{name: z}]", "items: []", 1),
		"empty":         "",
		"two docs":      goodQueue + "---\n" + goodQueue,
	}
	for name, doc := range bad {
		if _, err := ParseQueue([]byte(doc)); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: want ErrInvalid, got %v", name, err)
		}
	}
}
