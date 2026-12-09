package claude

import (
	"testing"
)

func TestClaudeParser(t *testing.T) {
	rows, e := Parse([]byte(`{"five_hour":null,"seven_day":{"utilization":4,"utilization_precise":3.3,"resets_at":"2026-12-15T06:00:00.431128+00:00"},"seven_day_sonnet":{"utilization":0,"resets_at":null},"new_field":true}`))
	if e != nil || len(rows) != 3 {
		t.Fatal(rows, e)
	}
	if rows[0].Data().Status != "unavailable" || *rows[1].Data().Used != 4 || *rows[1].Data().Remaining != 96 || *rows[2].Data().Used != 0 {
		t.Fatal(rows)
	}
	for _, body := range []string{`null`, `{}`, `{"five_hour":null}`, `{"five_hour":{},"seven_day":null}`, `{"five_hour":{"utilization":101},"seven_day":null}`, `{"five_hour":{"utilization":-1},"seven_day":null}`, `{"five_hour":{"utilization":2,"resets_at":"bad"},"seven_day":null}`} {
		if _, e := Parse([]byte(body)); e == nil {
			t.Errorf("accepted %s", body)
		}
	}
}
