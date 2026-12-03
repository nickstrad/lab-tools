package parser_test

import (
	"testing"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/parser"
)

func FuzzGoTestJSONParser(f *testing.F) {
	f.Add([]byte(`{"Action":"run","Package":"p","Test":"TestA"}`+"\n"+`{"Action":"pass","Package":"p","Test":"TestA"}`+"\n"), []byte{}, 0)
	f.Add([]byte(`{"Action":"output","Package":"p","Test":"TestA/s1","Output":"REPLAY: go test -run TestA/s1\n"}`+"\n"+`{"Action":"fail","Package":"p","Test":"TestA/s1"}`+"\n"), []byte("err\n"), 1)
	f.Add([]byte("not json\x00\xff\n{broken"), []byte("stderr\n"), 2)
	f.Add([]byte{}, []byte{}, 0)

	f.Fuzz(func(t *testing.T, stdout, stderr []byte, exitCode int) {
		res, err := parser.Parse(domain.ParserGoTestJSON, stdout, stderr, exitCode, "")
		if err != nil {
			t.Fatalf("go-test-json Parse returned unexpected error: %v", err)
		}
		if err := res.Validate(); err != nil {
			t.Fatalf("go-test-json produced invalid ParseResult: %v", err)
		}
		if exitCode != 0 && res.SeedsFailed == 0 {
			t.Fatalf("nonzero exitCode=%d produced SeedsFailed=0", exitCode)
		}
		if (res.SeedsFailed > 0 || exitCode != 0) && res.FailureFingerprint == "" {
			t.Fatalf("failure produced empty FailureFingerprint")
		}
	})
}

func FuzzGoFuzzParser(f *testing.F) {
	f.Add([]byte("fuzz: elapsed: 1s, execs: 100 (100/sec), new interesting: 1 (total: 2)\nPASS\n"), []byte{}, 0)
	f.Add([]byte("--- FAIL: FuzzX (0.1s)\nFailing input written to testdata/fuzz/FuzzX/0123456789abcdef\nTo re-run:\ngo test -run=FuzzX/0123456789abcdef\nFAIL\n"), []byte{}, 1)
	f.Add([]byte("random\x00\xffgarbage"), []byte("stderr"), 1)
	f.Add([]byte{}, []byte{}, 0)

	f.Fuzz(func(t *testing.T, stdout, stderr []byte, exitCode int) {
		res, err := parser.Parse(domain.ParserGoFuzz, stdout, stderr, exitCode, "")
		if err != nil {
			t.Fatalf("go-fuzz Parse returned unexpected error: %v", err)
		}
		if err := res.Validate(); err != nil {
			t.Fatalf("go-fuzz produced invalid ParseResult: %v", err)
		}
		if res.SeedsPassed+res.SeedsFailed != 1 {
			t.Fatalf("go-fuzz passed+failed = %d, want 1", res.SeedsPassed+res.SeedsFailed)
		}
	})
}

func FuzzCustomJSONParser(f *testing.F) {
	f.Add([]byte(`{"passed":5,"failed":0,"skipped":1,"metrics":{"ops":10.5}}`), []byte{}, []byte{}, 0)
	f.Add([]byte(`{"passed":0,"failed":1,"replay_cmd":"run --seed 1"}`), []byte("out"), []byte("err"), 1)
	f.Add([]byte(`{"passed":-1}`), []byte{}, []byte{}, 0)
	f.Add([]byte(`{"unknown":true}`), []byte{}, []byte{}, 0)
	f.Add([]byte(`not json\x00\xff`), []byte{}, []byte{}, 1)
	f.Add([]byte{}, []byte{}, []byte{}, 0)

	f.Fuzz(func(t *testing.T, data, stdout, stderr []byte, exitCode int) {
		res, err := parser.ParseCustomJSON(data, stdout, stderr, exitCode)
		if err != nil {
			return
		}
		if err := res.Validate(); err != nil {
			t.Fatalf("custom-json produced invalid ParseResult: %v", err)
		}
	})
}
