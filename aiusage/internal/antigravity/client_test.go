package antigravity

import (
	"strings"
	"testing"
)

func TestAntigravityParser(t *testing.T) {
	rows, e := Parse([]byte(agyValid))
	if e != nil || len(rows) != 2 {
		t.Fatal(rows, e)
	}
	d := rows[0].Data()
	if *d.Remaining < 99.23 || *d.Remaining > 99.25 || rows[1].Data().ResetAt != "" {
		t.Fatal(d)
	}
	for _, body := range []string{`null`, `{}`, strings.Replace(agyValid, "SUCCESS", "ERROR", 1), strings.Replace(agyValid, "0.9924", "1.1", 1), strings.Replace(agyValid, "0.9924", "null", 1), strings.Replace(agyValid, "0.9924", "-0.1", 1), strings.Replace(agyValid, "2026-12-13T22:45:23Z", "bad", 1), strings.Replace(agyValid, "weekly", "unknown", 1)} {
		if _, e := Parse([]byte(body)); e == nil {
			t.Errorf("accepted %s", body)
		}
	}
}

const agyValid = `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"window":"weekly","remaining_fraction":0.9924,"reset_time":"2026-12-13T22:45:23Z"},{"window":"5h","remaining_fraction":1,"reset_time":"1970-01-01T00:00:00Z"}]}]}}}`
