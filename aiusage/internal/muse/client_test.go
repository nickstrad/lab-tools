package muse

import (
	"testing"
)

func TestMuseParser(t *testing.T) {
	for _, body := range []string{`{"schemaVersion":1,"allowance":null,"reason":"server_sent_no_usage","hint":"secret"}`, `{"schemaVersion":1,"allowance":{"unverified":123}}`} {
		rows, e := Parse([]byte(body))
		if e != nil || len(rows) != 1 || rows[0].Data().Status != "unavailable" || rows[0].Data().Used != nil {
			t.Fatal(rows, e)
		}
	}
	for _, body := range []string{`null`, `{}`, `{"schemaVersion":2,"allowance":null}`, `{"schemaVersion":1}`} {
		if _, e := Parse([]byte(body)); e == nil {
			t.Errorf("accepted %s", body)
		}
	}
}
