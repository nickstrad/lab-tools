package codex

import (
	"testing"
)

func TestCodexParser(t *testing.T) {
	rows, e := Parse([]byte(`{"rate_limit":{"primary_window":{"used_percent":20,"limit_window_seconds":604800,"reset_at":1796916686},"secondary_window":null}}`))
	if e != nil || len(rows) != 2 {
		t.Fatal(rows, e)
	}
	d := rows[0].Data()
	if d.Scope != "weekly" || *d.Used != 20 || *d.Remaining != 80 || d.ResetAt == "" || rows[1].Data().Status != "unavailable" {
		t.Fatal(d)
	}
	rows, e = Parse([]byte(`{"rate_limit":{"primary_window":{"used_percent":100,"limit_window_seconds":18000},"secondary_window":{"used_percent":0,"limit_window_seconds":604800}}}`))
	if e != nil || len(rows) != 2 || rows[0].Data().Scope != "5h" {
		t.Fatal(rows, e)
	}
	for _, body := range []string{`null`, `{}`, `{"rate_limit":{}}`, `{"rate_limit":{"primary_window":{}}}`, `{"rate_limit":{"primary_window":{"used_percent":101,"limit_window_seconds":18000}}}`, `{"rate_limit":{"primary_window":{"used_percent":0,"limit_window_seconds":0}}}`, `{"rate_limit":{"primary_window":{"used_percent":0,"limit_window_seconds":18000,"reset_at":9223372036854775807}}}`} {
		if _, e := Parse([]byte(body)); e == nil {
			t.Errorf("accepted %s", body)
		}
	}
}

func TestMissingWeeklyWindow(t *testing.T) {
	rows, err := Parse([]byte(`{"rate_limit":{"primary_window":{"used_percent":10,"limit_window_seconds":18000}}}`))
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	if rows[0].Data().Scope != "5h" || rows[0].Data().Status != "available" || rows[1].Data().Scope != "weekly" || rows[1].Data().Status != "unavailable" {
		t.Fatal("missing weekly quota was not reported")
	}
}
