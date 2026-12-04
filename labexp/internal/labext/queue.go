package labext

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"

	"gopkg.in/yaml.v3"

	"github.com/nickstrad/lab-tools/labexp/internal/yamlcheck"
)

// QueueFile is the queue's name inside the labext directory.
const QueueFile = "queue.yaml"

// KindQueue is the kind of queue.yaml.
const KindQueue = "Queue"

// MaxQueueBytes bounds queue.yaml.
const MaxQueueBytes = 1 << 20

// QueueItem is one listed item. State is a note for readers, not a switch.
type QueueItem struct {
	Name  string `yaml:"name"`
	State string `yaml:"state,omitempty"`
}

// QueueWrapper lists one wrapper folder and the items of it in the queue.
// Artifact and Manifest are paths relative to the labext directory.
type QueueWrapper struct {
	Wrapper  string      `yaml:"wrapper"`
	Artifact string      `yaml:"artifact"`
	Manifest string      `yaml:"manifest"`
	Items    []QueueItem `yaml:"items"`
}

// Queue is a labext/v1 Queue: the wrappers and items labexp consumes, in
// cycle order.
type Queue struct {
	APIVersion string         `yaml:"apiVersion"`
	Kind       string         `yaml:"kind"`
	Queue      []QueueWrapper `yaml:"queue"`
}

// ParseQueue decodes queue.yaml strictly (unknown fields, anchors, aliases and
// extra documents are rejected) and validates it.
func ParseQueue(data []byte) (Queue, error) {
	if len(data) > MaxQueueBytes {
		return Queue{}, fmt.Errorf("%w: queue.yaml exceeds %d bytes", ErrInvalid, MaxQueueBytes)
	}
	if err := yamlcheck.RejectAnchors(data); err != nil {
		return Queue{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	var q Queue
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&q); err != nil {
		if errors.Is(err, io.EOF) {
			return Queue{}, fmt.Errorf("%w: queue.yaml is empty", ErrInvalid)
		}
		return Queue{}, fmt.Errorf("%w: yaml decode: %v", ErrInvalid, err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return Queue{}, fmt.Errorf("%w: queue.yaml must contain a single document", ErrInvalid)
	}
	if err := q.Validate(); err != nil {
		return Queue{}, err
	}
	return q, nil
}

// Validate checks the queue document. It does not open any other file.
func (q *Queue) Validate() error {
	var p problems
	if q.APIVersion != APIVersion {
		p.addf("apiVersion must be %q", APIVersion)
	}
	if q.Kind != KindQueue {
		p.addf("kind must be %q", KindQueue)
	}
	wrappers := map[string]bool{}
	for i, w := range q.Queue {
		where := fmt.Sprintf("queue[%d] (%s)", i, w.Wrapper)
		if !nameRE.MatchString(w.Wrapper) {
			p.addf("%s: wrapper %q must match %s", where, w.Wrapper, nameRE)
		}
		if wrappers[w.Wrapper] {
			p.addf("%s: duplicate wrapper", where)
		}
		wrappers[w.Wrapper] = true
		if !cleanRelative(w.Artifact) {
			p.addf("%s: artifact %q must be a clean relative path inside the labext directory", where, w.Artifact)
		}
		if !cleanRelative(w.Manifest) {
			p.addf("%s: manifest %q must be a clean relative path inside the labext directory", where, w.Manifest)
		}
		if len(w.Items) == 0 {
			p.addf("%s: items must list at least one item", where)
		}
		seen := map[string]bool{}
		for _, it := range w.Items {
			switch {
			case !nameRE.MatchString(it.Name):
				p.addf("%s: item name %q must match %s", where, it.Name, nameRE)
			case seen[it.Name]:
				p.addf("%s: duplicate item %q", where, it.Name)
			}
			seen[it.Name] = true
		}
	}
	if len(q.Queue) == 0 {
		p.addf("queue: at least one wrapper is required")
	}
	return p.err("queue.yaml")
}

// LoadQueue reads and validates <labextDir>/queue.yaml.
func LoadQueue(labextDir string) (Queue, error) {
	p := filepath.Join(labextDir, QueueFile)
	data, err := os.ReadFile(p)
	if err != nil {
		return Queue{}, fmt.Errorf("load queue: %w", err)
	}
	q, err := ParseQueue(data)
	if err != nil {
		return Queue{}, fmt.Errorf("%s: %w", p, err)
	}
	return q, nil
}

// ResolvePath joins a queue-relative path onto labextDir. Both paths were
// validated as clean relative paths.
func ResolvePath(labextDir, rel string) string {
	return filepath.Join(labextDir, filepath.FromSlash(path.Clean(rel)))
}

// Position is the 1-based cycle position of a listed item.
type Position struct {
	Wrapper string
	Item    string
	N       int
}

// Positions returns every listed item with its 1-based position in file order.
func (q *Queue) Positions() []Position {
	var out []Position
	for _, w := range q.Queue {
		for _, it := range w.Items {
			out = append(out, Position{Wrapper: w.Wrapper, Item: it.Name, N: len(out) + 1})
		}
	}
	return out
}
