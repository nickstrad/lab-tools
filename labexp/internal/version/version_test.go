package version

import (
	"runtime/debug"
	"testing"
)

func TestFromBuildInfo(t *testing.T) {
	mk := func(kv ...string) *debug.BuildInfo {
		bi := &debug.BuildInfo{}
		for i := 0; i < len(kv); i += 2 {
			bi.Settings = append(bi.Settings, debug.BuildSetting{Key: kv[i], Value: kv[i+1]})
		}
		return bi
	}
	cases := []struct {
		name string
		bi   *debug.BuildInfo
		want string
	}{
		{"none", mk(), "unknown"},
		{"clean", mk("vcs.revision", "0123456789abcdef0123", "vcs.modified", "false"), "0123456789ab"},
		{"dirty", mk("vcs.revision", "0123456789abcdef0123", "vcs.modified", "true"), "0123456789ab+dirty"},
		{"short", mk("vcs.revision", "abc"), "abc"},
	}
	for _, c := range cases {
		if got := fromBuildInfo(c.bi); got != c.want {
			t.Errorf("%s: got %q want %q", c.name, got, c.want)
		}
	}
}

func TestStringPrefersLinkedVersion(t *testing.T) {
	old := Version
	defer func() { Version = old }()
	Version = "v-test"
	if got := String(); got != "v-test" {
		t.Fatalf("got %q", got)
	}
}
