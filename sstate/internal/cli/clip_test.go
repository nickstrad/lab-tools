package cli

import (
	"strings"
	"testing"
)

func TestClipBoundsBlockedReason(t *testing.T) {
	long := strings.Repeat("ü", 60)
	got := clip(long, statusReasonWidth)
	if n := len([]rune(got)); n != statusReasonWidth {
		t.Fatalf("clip kept %d runes, want %d", n, statusReasonWidth)
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("clipped text %q lacks an ellipsis", got)
	}
	if got := clip("sudo: Nick", statusReasonWidth); got != "sudo: Nick" {
		t.Fatalf("short reason changed: %q", got)
	}
}
