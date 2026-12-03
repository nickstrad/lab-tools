package domain

import (
	"strings"
	"testing"
)

func FuzzAssetKey(f *testing.F) {
	f.Add("Owner", "Repo", int64(1), int64(2), "artifact.tar")
	f.Add("..", "Repo", int64(0), int64(2), "bad/path")
	f.Add("owner", "Repo", int64(5), int64(2), "bad%2fpath")
	f.Fuzz(func(t *testing.T, owner, name string, release, id int64, file string) {
		r, err := ParseRepository(owner + "/" + name)
		if err != nil {
			return
		}
		asset, err := NewAsset(r, release, id, "v1", file, 0, "")
		if err != nil {
			return
		}
		key := asset.Key()
		parts := strings.Split(key, "/")
		if len(parts) != 6 || parts[0] != "github" || parts[1] != strings.ToLower(owner) ||
			parts[2] != strings.ToLower(name) || parts[5] != file || strings.ContainsAny(key, "\\%\n:") {
			t.Fatalf("unsafe or unstable object key: %q", key)
		}
		for _, p := range parts {
			if !SafeName(p) {
				t.Fatalf("invalid key segment: %q", p)
			}
		}
		sameRepo, err := ParseRepository(strings.ToUpper(owner) + "/" + strings.ToUpper(name))
		if err != nil || sameRepo != r {
			t.Fatal("case normalization changed repository identity")
		}
		if release > 1 {
			other, _ := NewAsset(r, release-1, id, asset.Tag(), file, 0, "")
			if other.Key() == key {
				t.Fatal("distinct release IDs collided")
			}
		}
	})
}

func TestAssetValidation(t *testing.T) {
	r, _ := ParseRepository("owner/repo")
	for _, digest := range []string{"x", "sha256:123", "sha256:" + strings.Repeat("Z", 64)} {
		if _, err := NewAsset(r, 1, 1, "v1", "x", 0, digest); err == nil {
			t.Fatal("accepted bad digest")
		}
	}
	if _, err := NewAsset(r, 1, 1, "v1", "x", -1, ""); err == nil {
		t.Fatal("accepted negative size")
	}
}
