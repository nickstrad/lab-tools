package config

import (
	"errors"
	"strings"
	"testing"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/yamlcheck"
)

const rulesBase = `apiVersion: labexp/v1
repo:
  slug: toy
  localPath: /tmp/toy
experiments:
  - slug: item
    kind: script
    backend: local
    seedMode: none
    command:
      argv: ["/usr/bin/true"]
      env:
        GOMAXPROCS: "1"
      parser: exit-code
    resources: {estCpuMillis: 100, estMemoryMb: 64, maxMemoryMb: 128, timeoutSec: 15}
`

func TestManifestRejectsAnchorsAndReservedEnv(t *testing.T) {
	if _, err := Parse([]byte(rulesBase), FormatYAML); err != nil {
		t.Fatalf("base manifest: %v", err)
	}
	aliased := strings.Replace(rulesBase, "GOMAXPROCS: \"1\"", "GOMAXPROCS: &g \"1\"", 1)
	if _, err := Parse([]byte(aliased), FormatYAML); !errors.Is(err, yamlcheck.ErrAnchor) || !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("anchor: %v", err)
	}
	merged := strings.Replace(rulesBase, "    resources: {", "    resources: &r {", 1)
	if _, err := Parse([]byte(merged), FormatYAML); !errors.Is(err, yamlcheck.ErrAnchor) {
		t.Fatalf("anchor on resources: %v", err)
	}
	reserved := strings.Replace(rulesBase, "GOMAXPROCS", "LABEXP_ARTIFACT_DIR", 1)
	if _, err := Parse([]byte(reserved), FormatYAML); !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "LABEXP_ARTIFACT_DIR") {
		t.Fatalf("LABEXP_ env: %v", err)
	}
	// An env key that merely contains the text is fine.
	ok := strings.Replace(rulesBase, "GOMAXPROCS", "MY_LABEXP_X", 1)
	if _, err := Parse([]byte(ok), FormatYAML); err != nil {
		t.Fatalf("non-prefix key rejected: %v", err)
	}
}
