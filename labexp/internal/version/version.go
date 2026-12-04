// Package version reports which labexp build is running (plan B7).
//
// The Makefile sets Version with -ldflags. A plain `go build` leaves it empty
// and String falls back to the VCS revision the Go toolchain embedded.
package version

import "runtime/debug"

// Version is set at link time:
//
//	-ldflags "-X github.com/nickstrad/lab-tools/labexp/internal/version.Version=<v>"
var Version string

// String returns the build's version: the linked Version, else the embedded
// vcs.revision (first 12 hex digits, with "+dirty" when the tree had local
// edits), else "unknown".
func String() string {
	if Version != "" {
		return Version
	}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "unknown"
	}
	return fromBuildInfo(info)
}

func fromBuildInfo(info *debug.BuildInfo) string {
	rev, dirty := "", false
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.modified":
			dirty = s.Value == "true"
		}
	}
	if rev == "" {
		return "unknown"
	}
	if len(rev) > 12 {
		rev = rev[:12]
	}
	if dirty {
		rev += "+dirty"
	}
	return rev
}
