package domain

import (
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
)

var segment = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

func SafeName(value string) bool {
	return segment.MatchString(value) && value != "." && value != ".."
}

type Repository struct{ owner, name string }

func ParseRepository(value string) (Repository, error) {
	owner, name, ok := strings.Cut(value, "/")
	if !ok || !SafeName(owner) || !SafeName(name) {
		return Repository{}, fmt.Errorf("repository must be owner/name")
	}
	return Repository{strings.ToLower(owner), strings.ToLower(name)}, nil
}

func (r Repository) String() string { return r.owner + "/" + r.name }

type Asset struct {
	repo              Repository
	release, id, size int64
	tag, name, digest string
}

func NewAsset(repo Repository, release, id int64, tag, name string, size int64, digest string) (Asset, error) {
	if release <= 0 || id <= 0 || size < 0 || size == int64(^uint64(0)>>1) || tag == "" || !SafeName(name) {
		return Asset{}, fmt.Errorf("invalid release asset metadata (asset ID %d)", id)
	}
	if digest != "" {
		hash, ok := strings.CutPrefix(digest, "sha256:")
		decoded, err := hex.DecodeString(hash)
		if !ok || err != nil || len(decoded) != 32 {
			return Asset{}, fmt.Errorf("invalid GitHub SHA-256 (asset ID %d)", id)
		}
		digest = strings.ToLower(hash)
	}
	return Asset{repo: repo, release: release, id: id, size: size, tag: tag, name: name, digest: digest}, nil
}

func (a Asset) Repo() Repository { return a.repo }
func (a Asset) ID() int64        { return a.id }
func (a Asset) Size() int64      { return a.size }
func (a Asset) Tag() string      { return a.tag }
func (a Asset) Digest() string   { return a.digest }

func (a Asset) Key() string {
	return fmt.Sprintf("github/%s/%d/%d/%s", a.repo, a.release, a.id, a.name)
}
