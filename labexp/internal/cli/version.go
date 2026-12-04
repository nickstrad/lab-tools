package cli

import (
	"fmt"
	"runtime"

	"github.com/nickstrad/lab-tools/labexp/internal/version"
)

// versionOutput is what `labexp version` prints: one text line, or the fields
// with --json.
type versionOutput struct {
	Version string `json:"version"`
	Go      string `json:"go"`
	OS      string `json:"os"`
	Arch    string `json:"arch"`
}

func (v versionOutput) String() string {
	return fmt.Sprintf("labexp %s (%s %s/%s)", v.Version, v.Go, v.OS, v.Arch)
}

func versionInfo() versionOutput {
	return versionOutput{Version: version.String(), Go: runtime.Version(), OS: runtime.GOOS, Arch: runtime.GOARCH}
}
