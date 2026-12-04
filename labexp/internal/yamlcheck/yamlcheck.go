// Package yamlcheck holds YAML hygiene checks shared by every labexp and labext
// document parser. It imports only the standard library and yaml.
package yamlcheck

import (
	"bytes"
	"errors"
	"fmt"

	"gopkg.in/yaml.v3"
)

// ErrAnchor is wrapped by RejectAnchors when a document uses an anchor, an
// alias or a merge key (INTERFACE.md section 8, V8).
var ErrAnchor = errors.New("yaml anchors, aliases and merge keys are not allowed")

// RejectAnchors parses every document in data and returns an error wrapping
// ErrAnchor naming the first anchor (&x), alias (*x) or merge key (<<) and its
// line. It reports nothing for input that does not parse: the strict decoder
// that follows gives that error.
func RejectAnchors(data []byte) error {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	for {
		var n yaml.Node
		if err := dec.Decode(&n); err != nil {
			return nil // io.EOF, or a syntax error the strict decoder reports
		}
		if err := walk(&n); err != nil {
			return err
		}
	}
}

func walk(n *yaml.Node) error {
	switch {
	case n.Kind == yaml.AliasNode:
		return fmt.Errorf("%w: alias *%s at line %d", ErrAnchor, n.Value, n.Line)
	case n.Anchor != "":
		return fmt.Errorf("%w: anchor &%s at line %d", ErrAnchor, n.Anchor, n.Line)
	case n.Kind == yaml.ScalarNode && n.Tag == "!!merge":
		return fmt.Errorf("%w: merge key << at line %d", ErrAnchor, n.Line)
	}
	for _, c := range n.Content {
		if err := walk(c); err != nil {
			return err
		}
	}
	return nil
}
