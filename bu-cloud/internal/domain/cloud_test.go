package domain

import (
	"testing"
	"testing/quick"
	"time"
)

func TestTask(t *testing.T) {
	for _, tc := range []struct {
		text, model string
		timeout     time.Duration
		ok          bool
	}{
		{" goal ", "bu-fast", time.Minute, true}, {"", "bu-fast", time.Minute, false}, {"x", "guessed", time.Minute, false}, {"x", "bu-fast", 0, false}, {"x", "bu-fast", 2 * time.Hour, false},
	} {
		v, err := NewTask(tc.text, tc.model, tc.timeout)
		if (err == nil) != tc.ok {
			t.Fatal(tc, err)
		}
		if err == nil {
			v.AssertValid()
			if v.Text() != "goal" || v.Model() != tc.model || v.Timeout() != tc.timeout {
				t.Fatal(v)
			}
		}
	}
	defer func() {
		if recover() == nil {
			t.Fatal("zero task accepted")
		}
	}()
	Task{}.AssertValid()
}
func TestIDProperties(t *testing.T) {
	if err := quick.Check(func(s string) bool {
		if !ValidID(s) {
			return true
		}
		return len(s) == 36
	}, nil); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"../x", "x/y", "?secret", "", "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaa/"} {
		if ValidID(s) {
			t.Fatal(s)
		}
	}
	for _, s := range []string{"queued", "dispatching", "running", "completed", "failed", "cancelled"} {
		if !ValidStatus(s) {
			t.Fatal(s)
		}
	}
	if Terminal("running") || ValidStatus("stopped") {
		t.Fatal("status")
	}
}
func TestResponseValidation(t *testing.T) {
	id := "11111111-1111-1111-1111-111111111111"
	if (Result{ID: id, SessionID: id, Status: "completed", Model: "bu-fast"}).Validate() != nil {
		t.Fatal("valid result")
	}
	if (Result{}).Validate() == nil {
		t.Fatal("zero result")
	}
	url := "wss://example.com/cdp"
	b := Browser{ID: id, Status: "active", CDPURL: &url}
	if b.Validate() != nil {
		t.Fatal("valid browser")
	}
	url = "javascript:bad"
	if b.Validate() == nil {
		t.Fatal("bad CDP")
	}
	b.CDPURL = nil
	b.Status = "running"
	if b.Validate() == nil {
		t.Fatal("bad status")
	}
}
