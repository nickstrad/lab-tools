package labext

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

// TemplateDir is the wrapper folder that is a copy-me template, never built.
const TemplateDir = "template"

// DefinitionFile is the definition's name inside a wrapper folder.
const DefinitionFile = "artifact.yaml"

// LoadDefinition reads and validates <labextDir>/<name>/artifact.yaml. The
// definition's name must equal its folder name.
func LoadDefinition(labextDir, name string) (Definition, error) {
	if !ValidName(name) {
		return Definition{}, fmt.Errorf("%w: artifact name %q", ErrInvalid, name)
	}
	p := filepath.Join(labextDir, name, DefinitionFile)
	data, err := os.ReadFile(p)
	if err != nil {
		return Definition{}, fmt.Errorf("load definition %s: %w", name, err)
	}
	d, err := ParseDefinition(data)
	if err != nil {
		return Definition{}, fmt.Errorf("%s: %w", p, err)
	}
	if d.Name != name {
		return Definition{}, fmt.Errorf("%w: %s: name %q must equal its folder name %q", ErrInvalid, p, d.Name, name)
	}
	return d, nil
}

// DiscoverNames lists the wrapper folders in labextDir that hold an
// artifact.yaml, sorted, without the template folder.
func DiscoverNames(labextDir string) ([]string, error) {
	ents, err := os.ReadDir(labextDir)
	if err != nil {
		return nil, fmt.Errorf("discover artifacts: %w", err)
	}
	var names []string
	for _, e := range ents {
		if !e.IsDir() || e.Name() == TemplateDir {
			continue
		}
		if _, err := os.Stat(filepath.Join(labextDir, e.Name(), DefinitionFile)); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("discover artifacts: %w", err)
		}
		names = append(names, e.Name())
	}
	sort.Strings(names)
	return names, nil
}
