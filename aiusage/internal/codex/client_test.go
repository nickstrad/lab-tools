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

const agyValid = `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"window":"weekly","remaining_fraction":0.9924,"reset_time":"2026-12-13T22:45:23Z"},{"window":"5h","remaining_fraction":1,"reset_time":"1970-01-01T00:00:00Z"}]}]}}}`
