package labext

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
)

// DescriptorFile is the descriptor's name at the bundle root.
const DescriptorFile = "artifact.json"

// DescSource is the source block of a built descriptor: the definition's
// repo and ref plus the one commit the bundle was built from.
type DescSource struct {
	Repo   string `json:"repo"`
	Ref    string `json:"ref"`
	Commit string `json:"commit"`
}

// Built records who built the bundle, when and with what.
type Built struct {
	At        time.Time `json:"at"`
	By        string    `json:"by"`
	Toolchain string    `json:"toolchain"`
}

// Descriptor is artifact.json: the artifact contract's descriptor (section 2).
type Descriptor struct {
	Contract    int          `json:"contract"`
	Name        string       `json:"name"`
	Form        string       `json:"form"`
	Source      DescSource   `json:"source"`
	Built       Built        `json:"built"`
	Digest      string       `json:"digest"`
	Entrypoints []Entrypoint `json:"entrypoints"`
}

// NewDescriptor combines a validated definition with the per-build fields.
func NewDescriptor(def Definition, commit string, built Built, digest string) Descriptor {
	eps := make([]Entrypoint, len(def.Entrypoints))
	copy(eps, def.Entrypoints)
	for i := range eps {
		eps[i].normalize()
	}
	return Descriptor{
		Contract:    def.Contract,
		Name:        def.Name,
		Form:        def.Form,
		Source:      DescSource{Repo: def.Source.Repo, Ref: def.Source.Ref, Commit: commit},
		Built:       built,
		Digest:      digest,
		Entrypoints: eps,
	}
}

// Validate checks the descriptor against the contract.
func (d *Descriptor) Validate() error {
	var p problems
	if d.Contract != ContractV1 {
		p.addf("contract must be %d (got %d)", ContractV1, d.Contract)
	}
	if !nameRE.MatchString(d.Name) {
		p.addf("name %q must match %s", d.Name, nameRE)
	}
	switch d.Form {
	case FormSource, FormBinary, FormImage:
	default:
		p.addf("form %q must be source, binary or image", d.Form)
	}
	validateSource(&p, Source{Repo: d.Source.Repo, Ref: d.Source.Ref})
	if !commitRE.MatchString(d.Source.Commit) {
		p.addf("source.commit %q must be 40 lowercase hex digits", d.Source.Commit)
	}
	if d.Built.At.IsZero() || d.Built.By == "" || d.Built.Toolchain == "" {
		p.addf("built.at, built.by and built.toolchain are required")
	}
	if !digestRE.MatchString(d.Digest) {
		p.addf("digest %q must be sha256:<64 hex>", d.Digest)
	}
	if len(d.Entrypoints) == 0 {
		p.addf("entrypoints: at least one is required")
	}
	seen := map[string]bool{}
	for i := range d.Entrypoints {
		e := &d.Entrypoints[i]
		if seen[e.Name] {
			p.addf("entrypoints[%d]: duplicate entrypoint name %q", i, e.Name)
		}
		seen[e.Name] = true
		e.validate(&p, fmt.Sprintf("entrypoints[%d] (%s)", i, e.Name))
	}
	return p.err("artifact descriptor")
}

// AgreesWith reports (V12) whether the descriptor matches the definition it
// was built from: name, form, source repo and ref, and identical entrypoints.
func (d *Descriptor) AgreesWith(def Definition) error {
	var p problems
	if d.Name != def.Name {
		p.addf("name %q differs from artifact.yaml %q", d.Name, def.Name)
	}
	if d.Form != def.Form {
		p.addf("form %q differs from artifact.yaml %q", d.Form, def.Form)
	}
	if d.Contract != def.Contract {
		p.addf("contract %d differs from artifact.yaml %d", d.Contract, def.Contract)
	}
	if d.Source.Repo != def.Source.Repo || d.Source.Ref != def.Source.Ref {
		p.addf("source %s@%s differs from artifact.yaml %s@%s", d.Source.Repo, d.Source.Ref, def.Source.Repo, def.Source.Ref)
	}
	a, errA := canonicalEntrypoints(d.Entrypoints)
	b, errB := canonicalEntrypoints(def.Entrypoints)
	if errA != nil || errB != nil || !bytes.Equal(a, b) {
		p.addf("entrypoints differ from artifact.yaml")
	}
	return p.err("artifact descriptor disagrees with definition")
}

// DecodeDescriptor parses artifact.json strictly (unknown fields rejected) and
// validates it.
func DecodeDescriptor(data []byte) (Descriptor, error) {
	var d Descriptor
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&d); err != nil {
		return Descriptor{}, fmt.Errorf("%w: descriptor json: %v", ErrInvalid, err)
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return Descriptor{}, fmt.Errorf("%w: descriptor must be a single JSON object", ErrInvalid)
	}
	for i := range d.Entrypoints {
		d.Entrypoints[i].normalize()
	}
	if err := d.Validate(); err != nil {
		return Descriptor{}, err
	}
	return d, nil
}

// Encode renders the descriptor as indented JSON with a trailing newline.
func (d Descriptor) Encode() ([]byte, error) {
	b, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode descriptor: %w", err)
	}
	return append(b, '\n'), nil
}

// Definition rebuilds the definition a descriptor was built from.
func (d Descriptor) Definition() Definition {
	eps := make([]Entrypoint, len(d.Entrypoints))
	copy(eps, d.Entrypoints)
	return Definition{
		APIVersion: APIVersion, Kind: KindDefinition, Contract: d.Contract, Name: d.Name, Form: d.Form,
		Source:      Source{Repo: d.Source.Repo, Ref: d.Source.Ref},
		Entrypoints: eps,
	}
}
