//go:build linux

package hostguard

import (
	"context"
	"testing"
)

func TestSystemGuardLinuxSmoke(t *testing.T) {
	g, err := NewSystemGuard(DefaultLimits(), "")
	if err != nil {
		t.Fatalf("NewSystemGuard: %v", err)
	}
	dec, err := g.Check(context.Background())
	if err != nil {
		t.Fatalf("Check on live Linux procfs/statfs: %v", err)
	}
	if dec.Reading.SampledAt.IsZero() {
		t.Fatal("expected non-zero SampledAt")
	}
	if err := dec.Reading.Validate(); err != nil {
		t.Fatalf("system reading invalid: %v", err)
	}
	if dec.Allowed != (len(dec.Reasons) == 0) {
		t.Fatalf("inconsistent Decision: %+v", dec)
	}
}
