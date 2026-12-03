package objectstore

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBucketStatDistinguishesMissingObjectFromDirectory(t *testing.T) {
	bin := t.TempDir()
	const script = `#!/bin/sh
case "$1 $2" in
  "lsjson --stat") echo '{"Size":-1,"IsDir":true}' ;;
  "lsjson --include")
    [ "$3" = "/bundle.tar" ] && [ "$4" = "--include" ] && [ "$5" = "/bundle.tar/" ] &&
      [ "$6" = "test:bucket/prefix/github/owner/repo/1/2/" ] || exit 1
    echo "$LIST_RESPONSE" ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "rclone"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	store, err := New("test:bucket/prefix")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		response       string
		exists, failed bool
	}{
		{`[]`, false, false},
		{`[{"Name":"bundle.tar","IsDir":true,"Size":-1}]`, false, true},
		{`[{"Name":"bundle.tar","Size":3}]`, true, false},
		{`null`, false, true},
	} {
		t.Setenv("LIST_RESPONSE", tc.response)
		size, exists, err := store.Size(t.Context(), "github/owner/repo/1/2/bundle.tar")
		if (err != nil) != tc.failed || exists != tc.exists || (exists && size != 3) {
			t.Fatalf("list %s: size=%d exists=%t error=%v", tc.response, size, exists, err)
		}
	}
}
