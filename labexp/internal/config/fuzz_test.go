package config_test

import (
	"reflect"
	"testing"

	"github.com/nickstrad/lab-tools/labexp/internal/config"
)

func FuzzParseManifest(f *testing.F) {
	f.Add([]byte(planSection5YAML), "")
	f.Add([]byte(planSection5YAML), config.FormatYAML)
	f.Add([]byte(`{"apiVersion":"labexp/v1","repo":{"slug":"demo"},"experiments":[{"slug":"e1","kind":"dst","backend":"local","seedMode":"loop","command":{"argv":["sim","--seed={{.Seed}}"],"parser":"exit-code"},"resources":{"estCpuMillis":500,"estMemoryMb":128,"maxMemoryMb":256,"timeoutSec":60}}]}`), config.FormatJSON)
	f.Add([]byte(`{"apiVersion":"labexp/v1","unknown":1}`), "")
	f.Add([]byte("apiVersion: labexp/v1\nrepo:\n  slug: r\nexperiments:\n  - slug: e\n    kind: dst\n    backend: local\n    seedMode: loop\n    command:\n      argv: ['{{.Seed | printf}}']\n      parser: exit-code\n    resources:\n      estCpuMillis: 100\n      estMemoryMb: 64\n      maxMemoryMb: 128\n      timeoutSec: 60\n"), "")
	f.Add([]byte(interfaceManifestYAML), "")
	f.Add([]byte{}, "")
	f.Add([]byte("\xff\xfe\x00"), "yaml")

	f.Fuzz(func(t *testing.T, data []byte, format string) {
		m, err := config.Parse(data, format)
		if err != nil {
			return
		}

		// Any manifest accepted by Parse must convert cleanly to valid domain
		// types and round-trip through both YAML and JSON without data loss.
		if _, _, err := m.ToDomain(); err != nil {
			t.Fatalf("accepted manifest failed ToDomain(): %v", err)
		}
		if _, _, err := m.ToDomainWithRepoID(1); err != nil {
			t.Fatalf("accepted manifest failed ToDomainWithRepoID(1): %v", err)
		}

		jsonBytes, err := config.EncodeJSON(m)
		if err != nil {
			t.Fatalf("accepted manifest failed EncodeJSON: %v", err)
		}
		fromJSON, err := config.Parse(jsonBytes, config.FormatJSON)
		if err != nil {
			t.Fatalf("re-parse JSON failed: %v\n%s", err, jsonBytes)
		}
		if !reflect.DeepEqual(m, fromJSON) {
			t.Fatalf("JSON round-trip mismatch:\ngot:  %#v\nwant: %#v", fromJSON, m)
		}

		yamlBytes, err := config.EncodeYAML(m)
		if err != nil {
			t.Fatalf("accepted manifest failed EncodeYAML: %v", err)
		}
		fromYAML, err := config.Parse(yamlBytes, config.FormatYAML)
		if err != nil {
			t.Fatalf("re-parse YAML failed: %v\n%s", err, yamlBytes)
		}
		if !reflect.DeepEqual(m, fromYAML) {
			t.Fatalf("YAML round-trip mismatch:\ngot:  %#v\nwant: %#v", fromYAML, m)
		}
	})
}
