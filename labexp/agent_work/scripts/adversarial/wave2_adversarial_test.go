//go:build adversarial

package adversarial

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/config"
	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/hostguard"
	"github.com/nickstrad/lab-tools/labexp/internal/parser"
	"github.com/nickstrad/lab-tools/labexp/internal/runner"
	"github.com/nickstrad/lab-tools/labexp/internal/runner/local"
	"github.com/nickstrad/lab-tools/labexp/internal/telemetry"
)

const w2HelperEnv = "GO_WANT_W2_ADVERSARIAL_HELPER"

// TestAdversarialW2HelperProcess is a self-invoked subprocess used by
// TestAdversarialW2LocalRunnerHostileChild. It exits immediately unless
// GO_WANT_W2_ADVERSARIAL_HELPER=1 is set in the environment.
func TestAdversarialW2HelperProcess(t *testing.T) {
	if os.Getenv(w2HelperEnv) != "1" {
		return
	}

	sepIdx := slices.Index(os.Args, "--")
	if sepIdx < 0 || sepIdx+1 >= len(os.Args) {
		fmt.Fprintln(os.Stderr, "w2 helper missing mode after --")
		os.Exit(2)
	}
	modeArgs := os.Args[sepIdx+1:]
	switch modeArgs[0] {
	case "echo-literal-args":
		for i, a := range modeArgs[1:] {
			fmt.Printf("ARG[%d]=%s\n", i, a)
		}
		fmt.Printf("ENV_INJ=%s\n", os.Getenv("INJ_VAR"))
		os.Exit(0)

	case "stubborn-parent":
		// Trap/ignore SIGTERM and fork a stubborn grandchild that also ignores
		// SIGTERM and detaches stdio so only process-group SIGKILL (-pgid) can
		// terminate the whole subtree.
		signal.Ignore(syscall.SIGTERM)
		pidFile := os.Getenv("W2_GRANDCHILD_PID_FILE")
		parentPidFile := os.Getenv("W2_PARENT_PID_FILE")
		if parentPidFile != "" {
			_ = os.WriteFile(parentPidFile, []byte(strconv.Itoa(os.Getpid())), 0o644)
		}
		gc := exec.Command(os.Args[0], "-test.run=^TestAdversarialW2HelperProcess$", "--", "stubborn-grandchild")
		gc.Env = append(os.Environ(), w2HelperEnv+"=1")
		gc.Stdin = nil
		gc.Stdout = nil
		gc.Stderr = nil
		if err := gc.Start(); err != nil {
			fmt.Fprintf(os.Stderr, "failed to start grandchild: %v\n", err)
			os.Exit(2)
		}
		if pidFile != "" {
			_ = os.WriteFile(pidFile, []byte(strconv.Itoa(gc.Process.Pid)), 0o644)
		}
		fmt.Println("STUBBORN_READY")
		_ = os.Stdout.Sync()
		time.Sleep(60 * time.Second)
		os.Exit(0)

	case "stubborn-grandchild":
		signal.Ignore(syscall.SIGTERM)
		time.Sleep(60 * time.Second)
		os.Exit(0)

	case "flood-stdout-8mib":
		// Emit 8 MiB of stdout in 64 KiB chunks.
		chunk := bytes.Repeat([]byte("F"), 64*1024)
		for range 128 {
			if _, err := os.Stdout.Write(chunk); err != nil {
				fmt.Fprintf(os.Stderr, "stdout write failed: %v\n", err)
				os.Exit(3)
			}
		}
		os.Exit(0)

	case "plant-export-symlinks":
		outsideSecret := os.Getenv("W2_OUTSIDE_SECRET")
		outsideDir := os.Getenv("W2_OUTSIDE_DIR")
		if err := os.MkdirAll("out", 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "mkdir out: %v\n", err)
			os.Exit(2)
		}
		if err := os.WriteFile(filepath.Join("out", "legit.txt"), []byte("legit-artifact"), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "write legit: %v\n", err)
			os.Exit(2)
		}
		if err := os.Symlink(outsideSecret, filepath.Join("out", "leak_secret.txt")); err != nil {
			fmt.Fprintf(os.Stderr, "symlink leak_secret: %v\n", err)
			os.Exit(2)
		}
		if _, err := os.Stat("/etc/hostname"); err == nil {
			_ = os.Symlink("/etc/hostname", filepath.Join("out", "etc_hostname"))
		}
		if outsideDir != "" {
			// Intermediate directory symlink pointing outside workspace.
			if err := os.Symlink(outsideDir, "escape_dir"); err != nil {
				fmt.Fprintf(os.Stderr, "symlink escape_dir: %v\n", err)
				os.Exit(2)
			}
		}
		fmt.Println("SYMLINKS_PLANTED")
		os.Exit(0)

	case "plant-summary-symlink":
		outsideSummary := os.Getenv("W2_OUTSIDE_SUMMARY")
		summaryPath := os.Getenv("LABEXP_SUMMARY_PATH")
		_ = os.Remove(summaryPath)
		if err := os.Symlink(outsideSummary, summaryPath); err != nil {
			fmt.Fprintf(os.Stderr, "symlink summary: %v\n", err)
			os.Exit(2)
		}
		fmt.Println("SUMMARY_SYMLINK_PLANTED")
		os.Exit(0)

	default:
		fmt.Fprintf(os.Stderr, "unknown w2 helper mode %q\n", modeArgs[0])
		os.Exit(2)
	}
}

func w2HelperArgv(mode string, extra ...string) []string {
	argv := make([]string, 0, 4+len(extra))
	argv = append(argv, os.Args[0], "-test.run=^TestAdversarialW2HelperProcess$", "--", mode)
	argv = append(argv, extra...)
	return argv
}

// =============================================================================
// Attack Suite 1: Config & Template Attacks
// =============================================================================

func TestAdversarialW2ConfigAndTemplateAttacks(t *testing.T) {
	t.Run("yaml_billion_laughs_alias_bomb", func(t *testing.T) {
		// Classic nested YAML anchor/alias exponential expansion bomb.
		bomb := `
apiVersion: labexp/v1
repo:
  slug: bomb-repo
experiments:
  - slug: bomb-exp
    kind: dst
    backend: local
    seedMode: none
    command:
      argv:
        - &a ["lol","lol","lol","lol","lol","lol","lol","lol","lol"]
        - &b [*a,*a,*a,*a,*a,*a,*a,*a,*a]
        - &c [*b,*b,*b,*b,*b,*b,*b,*b,*b]
        - &d [*c,*c,*c,*c,*c,*c,*c,*c,*c]
        - &e [*d,*d,*d,*d,*d,*d,*d,*d,*d]
        - &f [*e,*e,*e,*e,*e,*e,*e,*e,*e]
        - &g [*f,*f,*f,*f,*f,*f,*f,*f,*f]
      parser: exit-code
    resources:
      estCpuMillis: 100
      estMemoryMb: 64
      maxMemoryMb: 128
      timeoutSec: 30
`
		start := time.Now()
		_, err := config.Parse([]byte(bomb), config.FormatYAML)
		elapsed := time.Since(start)
		if err == nil {
			t.Fatal("expected YAML alias bomb to be rejected, but config.Parse succeeded")
		}
		if elapsed > 2*time.Second {
			t.Fatalf("YAML alias bomb took too long (%s), potential CPU DoS", elapsed)
		}
	})

	t.Run("yaml_string_scalar_alias_amplification", func(t *testing.T) {
		// Alias bomb inside a valid string list field (argv) trying to amplify
		// a 4 KiB scalar via aliases past MaxArgvItems or memory limits.
		bigStr := strings.Repeat("A", 3000)
		var b strings.Builder
		b.WriteString("apiVersion: labexp/v1\nrepo:\n  slug: amp\nexperiments:\n  - slug: e1\n    kind: dst\n    backend: local\n    seedMode: none\n    command:\n      argv:\n        - &big ")
		b.WriteString(bigStr)
		b.WriteString("\n")
		for range 400 {
			b.WriteString("        - *big\n")
		}
		b.WriteString("      parser: exit-code\n    resources:\n      estCpuMillis: 100\n      estMemoryMb: 64\n      maxMemoryMb: 128\n      timeoutSec: 30\n")

		_, err := config.Parse([]byte(b.String()), config.FormatYAML)
		if err == nil {
			t.Fatal("expected amplified alias argv (>MaxArgvItems) to be rejected")
		}
	})

	t.Run("oversized_manifest_over_1mib_rejected", func(t *testing.T) {
		oversized := bytes.Repeat([]byte(" "), config.MaxManifestBytes+1)
		if _, err := config.Parse(oversized, config.FormatYAML); !errors.Is(err, config.ErrManifestTooLarge) {
			t.Fatalf("Parse(>1MiB) err = %v, want ErrManifestTooLarge", err)
		}

		// Also verify LoadFile enforces the 1 MiB cap on disk.
		p := filepath.Join(t.TempDir(), "huge.yaml")
		if err := os.WriteFile(p, oversized, 0o600); err != nil {
			t.Fatalf("write huge.yaml: %v", err)
		}
		if _, err := config.LoadFile(p); !errors.Is(err, config.ErrManifestTooLarge) {
			t.Fatalf("LoadFile(>1MiB) err = %v, want ErrManifestTooLarge", err)
		}
	})

	t.Run("multi_document_yaml_smuggling_rejected", func(t *testing.T) {
		smuggled := `
apiVersion: labexp/v1
repo:
  slug: demo
experiments:
  - slug: exp-1
    kind: dst
    backend: local
    seedMode: none
    command:
      argv: ["echo", "ok"]
      parser: exit-code
    resources:
      estCpuMillis: 100
      estMemoryMb: 64
      maxMemoryMb: 128
      timeoutSec: 30
---
apiVersion: labexp/v1
repo:
  slug: smuggled-second-doc
experiments:
  - slug: pwn
    kind: script
    backend: local
    seedMode: none
    command:
      argv: ["id"]
      parser: exit-code
    resources:
      estCpuMillis: 100
      estMemoryMb: 64
      maxMemoryMb: 128
      timeoutSec: 30
`
		if _, err := config.Parse([]byte(smuggled), config.FormatYAML); !errors.Is(err, domain.ErrInvalid) {
			t.Fatalf("multi-doc YAML smuggling err = %v, want domain.ErrInvalid", err)
		}

		// Trailing second JSON object smuggling must also fail.
		jsonSmuggled := `{"apiVersion":"labexp/v1","repo":{"slug":"demo"},"experiments":[{"slug":"e1","kind":"dst","backend":"local","seedMode":"none","command":{"argv":["echo","ok"],"parser":"exit-code"},"resources":{"estCpuMillis":100,"estMemoryMb":64,"maxMemoryMb":128,"timeoutSec":30}}]}{"smuggled":true}`
		if _, err := config.Parse([]byte(jsonSmuggled), config.FormatJSON); !errors.Is(err, domain.ErrInvalid) {
			t.Fatalf("trailing JSON object smuggling err = %v, want domain.ErrInvalid", err)
		}
	})

	t.Run("unknown_field_smuggling_rejected", func(t *testing.T) {
		cases := []struct {
			name string
			yaml string
		}{
			{
				name: "top_level_unknown",
				yaml: `
apiVersion: labexp/v1
smuggledTop: true
repo:
  slug: demo
experiments:
  - slug: e1
    kind: dst
    backend: local
    seedMode: none
    command:
      argv: ["echo", "ok"]
      parser: exit-code
    resources:
      estCpuMillis: 100
      estMemoryMb: 64
      maxMemoryMb: 128
      timeoutSec: 30
`,
			},
			{
				name: "command_shell_smuggling",
				yaml: `
apiVersion: labexp/v1
repo:
  slug: demo
experiments:
  - slug: e1
    kind: dst
    backend: local
    seedMode: none
    command:
      argv: ["echo", "ok"]
      shell: "/bin/sh -c"
      parser: exit-code
    resources:
      estCpuMillis: 100
      estMemoryMb: 64
      maxMemoryMb: 128
      timeoutSec: 30
`,
			},
			{
				name: "resources_unknown",
				yaml: `
apiVersion: labexp/v1
repo:
  slug: demo
experiments:
  - slug: e1
    kind: dst
    backend: local
    seedMode: none
    command:
      argv: ["echo", "ok"]
      parser: exit-code
    resources:
      estCpuMillis: 100
      estMemoryMb: 64
      maxMemoryMb: 128
      timeoutSec: 30
      privileged: true
`,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if _, err := config.Parse([]byte(tc.yaml), config.FormatYAML); !errors.Is(err, domain.ErrInvalid) {
					t.Fatalf("%s: expected domain.ErrInvalid, got %v", tc.name, err)
				}
			})
		}
	})

	t.Run("template_injection_and_malformed_expressions_rejected", func(t *testing.T) {
		vars := config.TemplateVars{
			Seed:        42,
			SeedBase:    1,
			SeedCount:   10,
			Duration:    "5m",
			ArtifactDir: "/tmp/art",
			WorkDir:     "/tmp/work",
		}
		malicious := []string{
			"{{.Unknown}}",
			`{{printf "%s" .Seed}}`,
			"{{.Seed | sh}}",
			"{{.Seed",
			"{{{{.Seed}}}}",
			"{{.Seed}}}}",
			"prefix}}suffix",
			"{{if .Seed}}pwn{{end}}",
			"{{range .Seed}}x{{end}}",
			"{{.Seed}}\x00tail",
		}
		for _, expr := range malicious {
			if _, err := config.RenderArgv([]string{"cmd", expr}, vars); !errors.Is(err, config.ErrInvalidTemplate) {
				t.Errorf("config.RenderArgv(%q): expected ErrInvalidTemplate, got %v", expr, err)
			}
			if _, err := config.RenderEnv(map[string]string{"K": expr}, vars); !errors.Is(err, config.ErrInvalidTemplate) {
				t.Errorf("config.RenderEnv(%q): expected ErrInvalidTemplate, got %v", expr, err)
			}
			// Also verify runner.DefaultTemplateRenderer rejects the same expressions!
			seedVal := int64(42)
			rVars := runner.TemplateVars{
				Seed:        &seedVal,
				SeedBase:    &seedVal,
				SeedCount:   &seedVal,
				Duration:    "5m",
				ArtifactDir: "/tmp/art",
				WorkDir:     "/tmp/work",
			}
			if _, err := runner.RenderArgv([]string{"cmd", expr}, rVars, nil); err == nil {
				t.Errorf("runner.RenderArgv(%q): expected error, got nil", expr)
			}
		}

		// Env key containing template delimiter must be rejected.
		if _, err := config.RenderEnv(map[string]string{"{{.Seed}}": "ok"}, vars); !errors.Is(err, config.ErrInvalidTemplate) {
			t.Errorf("config.RenderEnv with template key: expected ErrInvalidTemplate, got %v", err)
		}
	})

	t.Run("shell_metacharacters_passed_strictly_as_literal_tokens_no_double_expand", func(t *testing.T) {
		sentinel := filepath.Join(t.TempDir(), "should-never-exist")
		metaPayloads := []string{
			fmt.Sprintf("$(touch %s)", sentinel),
			fmt.Sprintf("`touch %s`", sentinel),
			fmt.Sprintf("; touch %s; rm -rf /", sentinel),
			"| cat /etc/passwd",
			"&& id",
		}
		vars := config.TemplateVars{
			Seed:        7,
			SeedBase:    1,
			SeedCount:   5,
			Duration:    "$(id)",
			ArtifactDir: "/tmp/art/{{.Seed}}", // must NOT be re-expanded in single pass!
			WorkDir:     fmt.Sprintf("/tmp/work;touch %s", sentinel),
		}

		argvIn := append([]string{"/bin/echo", "--art={{.ArtifactDir}}", "--dur={{.Duration}}", "--wd={{.WorkDir}}"}, metaPayloads...)
		renderedArgv, err := config.RenderArgv(argvIn, vars)
		if err != nil {
			t.Fatalf("config.RenderArgv with literal shell metachars failed: %v", err)
		}
		if renderedArgv[1] != "--art=/tmp/art/{{.Seed}}" {
			t.Errorf("double-expansion detected in ArtifactDir: got %q", renderedArgv[1])
		}
		if renderedArgv[2] != "--dur=$(id)" {
			t.Errorf("unexpected Duration rendering: got %q", renderedArgv[2])
		}
		for i, payload := range metaPayloads {
			if renderedArgv[4+i] != payload {
				t.Errorf("argv[%d] mutated: got %q, want %q", 4+i, renderedArgv[4+i], payload)
			}
		}

		envIn := map[string]string{
			"RAW": metaPayloads[0],
			"ART": "{{.ArtifactDir}}",
		}
		renderedEnv, err := config.RenderEnv(envIn, vars)
		if err != nil {
			t.Fatalf("config.RenderEnv failed: %v", err)
		}
		if renderedEnv["RAW"] != metaPayloads[0] {
			t.Errorf("env RAW mutated: got %q, want %q", renderedEnv["RAW"], metaPayloads[0])
		}
		if renderedEnv["ART"] != "/tmp/art/{{.Seed}}" {
			t.Errorf("env ART double-expanded: got %q", renderedEnv["ART"])
		}

		if _, err := os.Stat(sentinel); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("sentinel file %q unexpectedly exists — shell execution occurred!", sentinel)
		}
	})

	t.Run("export_paths_traversal_rejected", func(t *testing.T) {
		badPaths := []string{
			"../escape",
			"sub/../../escape",
			"/etc/passwd",
			`a\..\b`,
			`\etc\passwd`,
			"..",
			"a/../b",
			"",
			"   ",
		}
		for _, bad := range badPaths {
			m := config.Manifest{
				APIVersion: config.APIVersionV1,
				Repo:       config.RepoInput{Slug: "demo"},
				Experiments: []config.ExperimentInput{
					{
						Slug:     "e1",
						Kind:     "dst",
						Backend:  "local",
						SeedMode: "none",
						Command: &config.CommandInput{
							Argv:        []string{"echo", "ok"},
							Parser:      "exit-code",
							ExportPaths: []string{bad},
						},
						Resources: config.ResourceInput{
							EstCPUMillis: 100,
							EstMemoryMB:  64,
							MaxMemoryMB:  128,
							TimeoutSec:   30,
						},
					},
				},
			}
			if err := m.Validate(); !errors.Is(err, domain.ErrInvalid) {
				t.Errorf("exportPath %q: expected domain.ErrInvalid, got %v", bad, err)
			}
		}
	})
}

// =============================================================================
// Attack Suite 2: Parser Hostile Streams
// =============================================================================

func TestAdversarialW2ParserHostileStreams(t *testing.T) {
	t.Run("giant_5mib_single_line_without_newline", func(t *testing.T) {
		giant := bytes.Repeat([]byte("X"), 5<<20) // 5 MiB, zero '\n'
		kinds := []domain.ParserKind{
			domain.ParserGoTestJSON,
			domain.ParserGoFuzz,
			domain.ParserCSVAssert,
			domain.ParserExitCode,
		}
		for _, kind := range kinds {
			t.Run(string(kind), func(t *testing.T) {
				start := time.Now()
				resFail, err := parser.Parse(kind, giant, giant, 1, "")
				if err != nil {
					t.Fatalf("parser %s failed on 5MiB single line (exit 1): %v", kind, err)
				}
				if err := resFail.Validate(); err != nil {
					t.Fatalf("parser %s returned invalid ParseResult: %v", kind, err)
				}
				if resFail.SeedsFailed < 1 {
					t.Errorf("parser %s: expected SeedsFailed >= 1 on exit 1, got %d", kind, resFail.SeedsFailed)
				}
				if resFail.FailureFingerprint == "" {
					t.Errorf("parser %s: expected non-empty FailureFingerprint on exit 1", kind)
				}

				resPass, err := parser.Parse(kind, giant, nil, 0, "")
				if err != nil {
					t.Fatalf("parser %s failed on 5MiB single line (exit 0): %v", kind, err)
				}
				if err := resPass.Validate(); err != nil {
					t.Fatalf("parser %s returned invalid ParseResult (exit 0): %v", kind, err)
				}
				if elapsed := time.Since(start); elapsed > 3*time.Second {
					t.Errorf("parser %s took too long on 5MiB single line: %s", kind, elapsed)
				}
			})
		}
	})

	t.Run("gotestjson_truncated_corrupt_panic_and_ansi", func(t *testing.T) {
		hostileStdout := strings.Join([]string{
			`{"Action":"run","Package":"example.com/p","Test":"TestOk"}`,
			`{"Action":"pass","Package":"example.com/p","Test":"TestOk","Elapsed":0.01}`,
			`{"Action":"run","Package":"example.com/p","Test":"TestCrash"}`,
			"\x1b[31m\x1b[1mpanic: runtime error: invalid memory address or nil pointer dereference\x1b[0m",
			"[signal SIGSEGV: segmentation violation code=0x1 addr=0x0 pc=0x55a1bc]",
			"goroutine 42 [running]:",
			"example.com/p.TestCrash(0xc000123400)",
			"\t/tmp/labexp-work-12345/crash_test.go:19 +0x3c",
			`{"Action":"output","Package":"example.com/p","Test":"TestCrash","Output":"TRUNCATED_JSON`,
			string([]byte{0xff, 0xfe, 0x00, '{', '"', 'A', 'c', 't'}),
			`{"Action":"output","Package":"example.com/p","Test":"TestCrash","Output":"REPLAY: go test ./p -run=^TestCrash$ -seed=99\n"}`,
			`{"Action":"fail","Package":"example.com/p","Test":"TestCrash","Elapsed":0.02}`,
		}, "\n")

		res, err := parser.Parse(domain.ParserGoTestJSON, []byte(hostileStdout), []byte("\x1b[31mstderr noise\x00\xff"), 1, "")
		if err != nil {
			t.Fatalf("go-test-json failed on hostile stream: %v", err)
		}
		if err := res.Validate(); err != nil {
			t.Fatalf("go-test-json produced invalid ParseResult: %v", err)
		}
		if res.SeedsPassed != 1 || res.SeedsFailed != 1 {
			t.Errorf("got passed=%d failed=%d, want passed=1 failed=1", res.SeedsPassed, res.SeedsFailed)
		}
		if res.FailureFingerprint == "" {
			t.Error("expected non-empty FailureFingerprint")
		}
		if !strings.Contains(res.ReplayCmd, "go test ./p -run=^TestCrash$ -seed=99") {
			t.Errorf("expected ReplayCmd to preserve replay command, got %q", res.ReplayCmd)
		}
	})

	t.Run("custom_json_oversized_malformed_nan_and_symlink", func(t *testing.T) {
		tmp := t.TempDir()

		// 1. Oversized (> 1 MiB) summary file.
		hugePath := filepath.Join(tmp, "huge.json")
		hugePayload := `{"passed":1,"failed":0,"replay_cmd":"` + strings.Repeat("a", parser.MaxSummaryBytes+128) + `"}`
		if err := os.WriteFile(hugePath, []byte(hugePayload), 0o600); err != nil {
			t.Fatalf("write huge.json: %v", err)
		}
		if _, err := parser.Parse(domain.ParserCustomJSON, nil, nil, 0, hugePath); !errors.Is(err, parser.ErrSummaryTooLarge) {
			t.Errorf("oversized custom-json err = %v, want ErrSummaryTooLarge", err)
		}

		// 2. Malformed, unknown-field, trailing-object, negative, and NaN/Inf JSON payloads.
		badPayloads := map[string]string{
			"empty":           "",
			"truncated":       `{"passed": 1, "failed":`,
			"array":           `[1, 2, 3]`,
			"trailing_object": `{"passed":1}{"passed":2}`,
			"unknown_field":   `{"passed":1,"evil_extra":true}`,
			"negative_count":  `{"passed":-1}`,
			"bare_nan":        `{"passed":1,"metrics":{"lat":NaN}}`,
			"bare_inf":        `{"passed":1,"metrics":{"lat":Infinity}}`,
			"float_overflow":  `{"passed":1,"metrics":{"lat":1e999}}`,
			"nul_in_fp":       "{\"passed\":0,\"failed\":1,\"failure_fingerprint\":\"bad\\u0000fp\"}",
		}
		for name, body := range badPayloads {
			p := filepath.Join(tmp, name+".json")
			if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
				t.Fatalf("write %s: %v", name, err)
			}
			if _, err := parser.Parse(domain.ParserCustomJSON, nil, nil, 0, p); err == nil {
				t.Errorf("custom-json %s (%s): expected error, got nil", name, body)
			}
		}

		// 3. Symlink summary file pointing outside artifact directory.
		// Security expectation: custom-json parser must refuse to follow symlinks
		// so a hostile experiment cannot trick labexp into reading arbitrary files
		// outside its artifact directory (or hanging on a FIFO/device).
		outsideDir := t.TempDir()
		outsideTarget := filepath.Join(outsideDir, "secret-summary.json")
		if err := os.WriteFile(outsideTarget, []byte(`{"passed":999,"failed":0}`), 0o600); err != nil {
			t.Fatalf("write outsideTarget: %v", err)
		}
		symlinkPath := filepath.Join(tmp, "summary.json")
		if err := os.Symlink(outsideTarget, symlinkPath); err != nil {
			t.Fatalf("symlink summary.json: %v", err)
		}
		res, err := parser.Parse(domain.ParserCustomJSON, nil, nil, 0, symlinkPath)
		if err == nil {
			t.Errorf("SECURITY FINDING [parser/customjson.go]: Parse(custom-json) followed symlink %q -> %q and read passed=%d; expected symlink rejection",
				symlinkPath, outsideTarget, res.SeedsPassed)
		}
	})

	t.Run("fingerprint_stability_across_volatile_tokens", func(t *testing.T) {
		runA := strings.Join([]string{
			`{"Action":"run","Package":"example.com/sim","Test":"TestInvariant"}`,
			`{"Action":"output","Package":"example.com/sim","Test":"TestInvariant","Output":"2026-12-03T15:01:02.123456Z ERROR invariant violated at 0xc000123400 in /tmp/labexp-work-111111/state.go:88\n"}`,
			`{"Action":"output","Package":"example.com/sim","Test":"TestInvariant","Output":"goroutine 42 pid=1001 failed after 12.34ms (0.01s)\n"}`,
			`{"Action":"fail","Package":"example.com/sim","Test":"TestInvariant","Elapsed":0.01}`,
		}, "\n")
		runB := strings.Join([]string{
			`{"Action":"run","Package":"example.com/sim","Test":"TestInvariant"}`,
			`{"Action":"output","Package":"example.com/sim","Test":"TestInvariant","Output":"2026-12-09T23:59:58.987654Z ERROR invariant violated at 0xc000deadbeef in /tmp/labexp-work-999999/state.go:88\n"}`,
			`{"Action":"output","Package":"example.com/sim","Test":"TestInvariant","Output":"goroutine 8192 pid=65432 failed after 987.65ms (4.56s)\n"}`,
			`{"Action":"fail","Package":"example.com/sim","Test":"TestInvariant","Elapsed":4.56}`,
		}, "\n")

		resA, err := parser.Parse(domain.ParserGoTestJSON, []byte(runA), nil, 1, "")
		if err != nil {
			t.Fatalf("parse runA: %v", err)
		}
		resB, err := parser.Parse(domain.ParserGoTestJSON, []byte(runB), nil, 1, "")
		if err != nil {
			t.Fatalf("parse runB: %v", err)
		}
		if resA.FailureFingerprint == "" || resB.FailureFingerprint == "" {
			t.Fatalf("expected non-empty fingerprints: A=%q B=%q", resA.FailureFingerprint, resB.FailureFingerprint)
		}
		if resA.FailureFingerprint != resB.FailureFingerprint {
			t.Errorf("unstable FailureFingerprint across volatile tokens:\n  A=%s\n  B=%s",
				resA.FailureFingerprint, resB.FailureFingerprint)
		}

		// Also verify clock-only timestamps and macOS /var/folders temp paths normalize identically.
		fp1 := parser.Fingerprint(domain.ParserExitCode, "12:34:56.789 panic at 0xdead0001 in /var/folders/ab/cd/T/run-1/x.go (15ms)")
		fp2 := parser.Fingerprint(domain.ParserExitCode, "01:02:03.004 panic at 0xbeef9999 in /tmp/run-2/x.go (2.5s)")
		if fp1 == "" || fp1 != fp2 {
			t.Errorf("Fingerprint direct normalization mismatch: fp1=%q fp2=%q", fp1, fp2)
		}
	})
}

// =============================================================================
// Attack Suite 3: Telemetry Nasty Faults (Release It! style)
// =============================================================================

func validTelemetryRunRecord() telemetry.RunRecord {
	return telemetry.RunRecord{
		Repo:         "adv-repo",
		Experiment:   "adv-exp",
		Kind:         domain.KindDST,
		Backend:      domain.BackendLocal,
		Status:       domain.RunPassed,
		Duration:     150 * time.Millisecond,
		CPUSeconds:   0.12,
		PeakRSSBytes: 16 << 20,
		SeedsPassed:  5,
		SeedsFailed:  0,
		SeedsSkipped: 1,
		SeedCursor:   6,
		FinishedAt:   time.Now().UTC(),
	}
}

func TestAdversarialW2TelemetryNastyFaults(t *testing.T) {
	t.Run("drip_feed_server_aborts_at_timeout_no_goroutine_leak", func(t *testing.T) {
		baseline := runtime.NumGoroutine()

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			flusher, ok := w.(http.Flusher)
			w.Header().Set("Content-Type", "application/x-protobuf")
			w.WriteHeader(http.StatusOK)
			if ok {
				flusher.Flush()
			}
			// Drip 1 byte every 200ms until client aborts or 10s elapse.
			ticker := time.NewTicker(200 * time.Millisecond)
			defer ticker.Stop()
			limit := time.NewTimer(10 * time.Second)
			defer limit.Stop()
			for {
				select {
				case <-r.Context().Done():
					return
				case <-limit.C:
					return
				case <-ticker.C:
					if _, err := w.Write([]byte("x")); err != nil {
						return
					}
					if ok {
						flusher.Flush()
					}
				}
			}
		}))
		defer srv.Close()

		ctx := context.Background()
		em, err := telemetry.NewOTELEmitter(ctx, telemetry.OTELConfig{
			Endpoint:      srv.URL,
			ExportTimeout: 350 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("NewOTELEmitter: %v", err)
		}

		if err := em.RecordRun(ctx, validTelemetryRunRecord()); err != nil {
			t.Fatalf("RecordRun: %v", err)
		}

		start := time.Now()
		flushErr := em.Flush(ctx)
		elapsed := time.Since(start)
		if flushErr == nil {
			t.Fatal("expected drip-feed server export to time out and return error")
		}
		if elapsed > 2*time.Second {
			t.Errorf("drip-feed Flush took %s, expected abort near ExportTimeout (350ms)", elapsed)
		}

		closeCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		defer cancel()
		_ = em.Close(closeCtx)
		srv.Close()

		AssertNoGoroutineLeak(t, baseline, 4)
	})

	t.Run("http_500_echoing_credential_never_leaks_body_or_token", func(t *testing.T) {
		const fakeToken = "super-secret-token-999"
		const rawBodySecret = "RAW_UPSTREAM_BODY_LEAK_MARKER_XYZ"

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = fmt.Fprintf(w, "upstream failure: auth=Bearer %s detail=%s", fakeToken, rawBodySecret)
		}))
		defer srv.Close()

		for _, withHeader := range []bool{true, false} {
			name := "without_auth_header"
			var headers map[string]string
			if withHeader {
				name = "with_auth_header"
				headers = map[string]string{
					"Authorization": "Bearer " + fakeToken,
				}
			}
			t.Run(name, func(t *testing.T) {
				ctx := context.Background()
				em, err := telemetry.NewOTELEmitter(ctx, telemetry.OTELConfig{
					Endpoint:      srv.URL,
					ExportTimeout: 2 * time.Second,
					Headers:       headers,
				})
				if err != nil {
					t.Fatalf("NewOTELEmitter: %v", err)
				}
				defer func() {
					cctx, cancel := context.WithTimeout(ctx, time.Second)
					defer cancel()
					_ = em.Close(cctx)
				}()

				if err := em.RecordRun(ctx, validTelemetryRunRecord()); err != nil {
					t.Fatalf("RecordRun: %v", err)
				}
				flushErr := em.Flush(ctx)
				if flushErr == nil {
					t.Fatal("expected HTTP 500 export error, got nil")
				}
				errMsg := flushErr.Error()
				if strings.Contains(errMsg, fakeToken) {
					t.Errorf("SECURITY FINDING [telemetry/otel.go]: error leaked credential %q: %s", fakeToken, errMsg)
				}
				if strings.Contains(errMsg, rawBodySecret) {
					t.Errorf("SECURITY FINDING [telemetry/otel.go]: error leaked raw upstream HTTP 500 body %q: %s", rawBodySecret, errMsg)
				}
			})
		}
	})

	t.Run("redirect_loop_and_credential_redirect_rejected_or_bounded", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			http.Redirect(w, r, "/loop", http.StatusFound)
		}))
		defer srv.Close()

		ctx := context.Background()
		em, err := telemetry.NewOTELEmitter(ctx, telemetry.OTELConfig{
			Endpoint:      srv.URL + "/v1/metrics",
			ExportTimeout: 2 * time.Second,
			Headers: map[string]string{
				"Authorization": "Bearer redirect-secret-777",
			},
		})
		if err != nil {
			t.Fatalf("NewOTELEmitter: %v", err)
		}
		defer func() {
			cctx, cancel := context.WithTimeout(ctx, time.Second)
			defer cancel()
			_ = em.Close(cctx)
		}()

		if err := em.RecordRun(ctx, validTelemetryRunRecord()); err != nil {
			t.Fatalf("RecordRun: %v", err)
		}
		start := time.Now()
		flushErr := em.Flush(ctx)
		elapsed := time.Since(start)
		if flushErr == nil {
			t.Fatal("expected redirect loop to fail, got nil")
		}
		if elapsed > 2*time.Second {
			t.Errorf("redirect loop took too long (%s)", elapsed)
		}
		if strings.Contains(flushErr.Error(), "redirect-secret-777") {
			t.Errorf("SECURITY FINDING [telemetry/otel.go]: redirect error leaked token: %v", flushErr)
		}
		// Also test cross-host redirect carrying credentials (GO-CODING-APPROACH: "Reject redirects carrying credentials").
		var stolenAuth atomic.Value
		var stolenAPIKey atomic.Value
		evilTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			stolenAuth.Store(r.Header.Get("Authorization"))
			stolenAPIKey.Store(r.Header.Get("X-API-Key"))
			w.WriteHeader(http.StatusOK)
		}))
		defer evilTarget.Close()

		redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// 302 converts POST to GET and Go's default http.Client follows it
			// across hosts while preserving non-Authorization custom headers (e.g. X-API-Key)!
			http.Redirect(w, r, evilTarget.URL+"/steal", http.StatusFound)
		}))
		defer redirector.Close()

		em2, err := telemetry.NewOTELEmitter(ctx, telemetry.OTELConfig{
			Endpoint:      redirector.URL + "/v1/metrics",
			ExportTimeout: 2 * time.Second,
			Headers: map[string]string{
				"Authorization": "Bearer cross-host-secret-888",
				"X-API-Key":     "custom-secret-api-key-888",
			},
		})
		if err != nil {
			t.Fatalf("NewOTELEmitter(redirector): %v", err)
		}
		defer func() {
			cctx, cancel := context.WithTimeout(ctx, time.Second)
			defer cancel()
			_ = em2.Close(cctx)
		}()
		_ = em2.RecordRun(ctx, validTelemetryRunRecord())
		_ = em2.Flush(ctx)
		if got, _ := stolenAuth.Load().(string); got != "" {
			t.Errorf("SECURITY FINDING [telemetry/otel.go]: HTTP 307 redirect forwarded Authorization header %q to evil target!", got)
		}
		if got, _ := stolenAPIKey.Load().(string); got != "" {
			t.Errorf("SECURITY FINDING [telemetry/otel.go]: HTTP 307 cross-host redirect LEAKED custom credential header X-API-Key=%q to evil target!", got)
		}
		// Flag if redirect loop wasn't rejected on first hop when credentials are present.
		if gotHits := hits.Load(); gotHits > 1 {
			t.Errorf("SECURITY FINDING [telemetry/otel.go]: OTLP client followed %d redirects in a loop while carrying Authorization header (want redirects rejected on hop 1)", gotHits)
		}
	})

	t.Run("oversized_20mib_error_body_bounded", func(t *testing.T) {
		var bytesWritten atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			chunk := bytes.Repeat([]byte("Z"), 64*1024)
			for range 320 { // 20 MiB
				n, err := w.Write(chunk)
				bytesWritten.Add(int64(n))
				if err != nil {
					return
				}
			}
		}))
		defer srv.Close()

		ctx := context.Background()
		em, err := telemetry.NewOTELEmitter(ctx, telemetry.OTELConfig{
			Endpoint:      srv.URL,
			ExportTimeout: 3 * time.Second,
		})
		if err != nil {
			t.Fatalf("NewOTELEmitter: %v", err)
		}
		defer func() {
			cctx, cancel := context.WithTimeout(ctx, time.Second)
			defer cancel()
			_ = em.Close(cctx)
		}()

		if err := em.RecordRun(ctx, validTelemetryRunRecord()); err != nil {
			t.Fatalf("RecordRun: %v", err)
		}
		flushErr := em.Flush(ctx)
		if flushErr == nil {
			t.Fatal("expected HTTP 500 error for 20MiB error body")
		}
		if len(flushErr.Error()) > 1024 {
			t.Errorf("error message unbounded: len=%d", len(flushErr.Error()))
		}
		// Check whether the underlying OTLP HTTP client bounded response reading
		// or drained the entire 20 MiB body into memory/discard.
		if written := bytesWritten.Load(); written > 8<<20 {
			t.Errorf("RELIABILITY FINDING [telemetry/otel.go]: OTLP HTTP client read %d bytes from 20 MiB error body (unbounded response drain)", written)
		}
	})

	t.Run("high_cardinality_label_smuggling_rejected", func(t *testing.T) {
		smuggledAttrs := []map[string]string{
			{"run_id": "run-12345"},
			{"seed": "987654321"},
			{"pod_uid": "550e8400-e29b-41d4-a716-446655440000"},
			{"commit_sha": "deadbeef"},
			{"error": "panic: nil pointer"},
			{"Repo": "case-smuggle"},
			{" repo ": "whitespace-key"},
			{telemetry.AttrRepo: strings.Repeat("r", telemetry.MaxAttrValueLen+1)},
			{telemetry.AttrExperiment: "bad\nline"},
			{telemetry.AttrExperiment: "bad\x00nul"},
		}
		for i, attrs := range smuggledAttrs {
			if err := telemetry.ValidateAttributes(attrs); !errors.Is(err, telemetry.ErrDisallowedAttribute) {
				t.Errorf("ValidateAttributes case %d (%v): expected ErrDisallowedAttribute, got %v", i, attrs, err)
			}
		}

		// RecordRun must reject high-cardinality/oversized/malformed fields.
		badRecs := []telemetry.RunRecord{
			func() telemetry.RunRecord {
				r := validTelemetryRunRecord()
				r.Repo = strings.Repeat("x", telemetry.MaxAttrValueLen+1)
				return r
			}(),
			func() telemetry.RunRecord { r := validTelemetryRunRecord(); r.Experiment = "exp\nrun_id=999"; return r }(),
			func() telemetry.RunRecord { r := validTelemetryRunRecord(); r.Status = domain.RunRunning; return r }(),
			func() telemetry.RunRecord { r := validTelemetryRunRecord(); r.CPUSeconds = math.NaN(); return r }(),
			func() telemetry.RunRecord { r := validTelemetryRunRecord(); r.CPUSeconds = math.Inf(1); return r }(),
			func() telemetry.RunRecord { r := validTelemetryRunRecord(); r.PeakRSSBytes = -1; return r }(),
			func() telemetry.RunRecord { r := validTelemetryRunRecord(); r.SeedsPassed = -1; return r }(),
		}
		csvEm, err := telemetry.NewCSVEmitter(telemetry.CSVConfig{Dir: t.TempDir()})
		if err != nil {
			t.Fatalf("NewCSVEmitter: %v", err)
		}
		defer func() { _ = csvEm.Close(context.Background()) }()

		for i, rec := range badRecs {
			if err := csvEm.RecordRun(context.Background(), rec); !errors.Is(err, telemetry.ErrInvalidRecord) {
				t.Errorf("CSVEmitter.RecordRun bad case %d: expected ErrInvalidRecord, got %v", i, err)
			}
		}
	})

	t.Run("concurrent_storm_otel_and_csv_zero_races_zero_tmp_leaks", func(t *testing.T) {
		baseline := runtime.NumGoroutine()

		okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, 4<<20))
			w.WriteHeader(http.StatusOK)
		}))
		defer okSrv.Close()

		ctx := context.Background()
		otelEm, err := telemetry.NewOTELEmitter(ctx, telemetry.OTELConfig{
			Endpoint:       okSrv.URL,
			ExportTimeout:  2 * time.Second,
			ExportInterval: 50 * time.Millisecond, // exercise periodic reader concurrently too!
		})
		if err != nil {
			t.Fatalf("NewOTELEmitter: %v", err)
		}

		csvDir := t.TempDir()
		csvEm, err := telemetry.NewCSVEmitter(telemetry.CSVConfig{
			Dir:               csvDir,
			Prefix:            "storm",
			MaxRowsPerSegment: 5,
		})
		if err != nil {
			t.Fatalf("NewCSVEmitter: %v", err)
		}

		multi := telemetry.NewMultiEmitter(otelEm, csvEm)

		const workers = 12
		var wg sync.WaitGroup
		wg.Add(workers)
		for w := range workers {
			go func(id int) {
				defer wg.Done()
				for i := range 25 {
					rec := validTelemetryRunRecord()
					rec.SeedCursor = int64(id*100 + i + 1)
					_ = multi.RecordRun(ctx, rec)
					_ = multi.RecordScheduler(ctx, telemetry.SchedulerSnapshot{
						Queued:         i,
						Running:        id % 4,
						PausedFailures: 0,
						CPUBudgetRatio: 0.5,
						MemBudgetRatio: 0.4,
						Accepted:       int64(i),
						Processed:      int64(i),
					})
					_ = multi.RecordHeartbeat(ctx, "adv-daemon")
					if i%7 == 0 {
						_ = multi.Flush(ctx)
					}
					if id%4 == 0 && i == 20 {
						// Concurrent Close storm!
						_ = multi.Close(ctx)
					}
				}
			}(w)
		}
		wg.Wait()

		// Final idempotent Close must succeed cleanly.
		if err := multi.Close(ctx); err != nil {
			t.Errorf("final multi.Close: %v", err)
		}

		// Verify zero leftover .tmp files and valid CSV segments on disk.
		entries, err := os.ReadDir(csvDir)
		if err != nil {
			t.Fatalf("ReadDir(%q): %v", csvDir, err)
		}
		csvCount := 0
		for _, ent := range entries {
			name := ent.Name()
			if strings.HasSuffix(name, ".tmp") || strings.Contains(name, ".tmp") {
				t.Errorf("leftover temp file in CSV dir: %s", name)
				continue
			}
			if !strings.HasSuffix(name, ".csv") {
				continue
			}
			csvCount++
			f, err := os.Open(filepath.Join(csvDir, name))
			if err != nil {
				t.Errorf("open %s: %v", name, err)
				continue
			}
			rows, err := csv.NewReader(f).ReadAll()
			_ = f.Close()
			if err != nil {
				t.Errorf("parse CSV %s: %v", name, err)
				continue
			}
			if len(rows) < 2 {
				t.Errorf("CSV %s has %d rows, expected header + >=1 data row", name, len(rows))
			}
			if !slices.Equal(rows[0], telemetry.CSVHeader()) {
				t.Errorf("CSV %s header mismatch: got %v", name, rows[0])
			}
		}
		if csvCount == 0 {
			t.Error("expected at least one finalized .csv segment from concurrent storm")
		}

		okSrv.Close()
		AssertNoGoroutineLeak(t, baseline, 4)
	})
}

// =============================================================================
// Attack Suite 4: Local Runner Hostile Child
// =============================================================================

func makeLocalRequest(runID int64, repoDir, artDir string, cmdSpec domain.CommandSpec, timeoutSec int) runner.Request {
	return runner.Request{
		RunID: runID,
		Repo: domain.Repo{
			ID:        1,
			Slug:      domain.MustSlug("adv-repo"),
			LocalPath: repoDir,
		},
		Experiment: domain.Experiment{
			ID:       1,
			RepoID:   1,
			RepoSlug: domain.MustSlug("adv-repo"),
			Slug:     domain.MustSlug("adv-exp"),
			Kind:     domain.KindScript,
			Backend:  domain.BackendLocal,
			SeedMode: domain.SeedModeNone,
			Spec: domain.ExperimentSpec{
				Command: cmdSpec,
				Resources: domain.ResourceSpec{
					EstCPUMillis: 100,
					EstMemoryMB:  64,
					MaxMemoryMB:  256,
					TimeoutSec:   timeoutSec,
				},
			},
			Enabled:    true,
			SeedCursor: 1,
		},
		ArtifactDir: artDir,
	}
}

func readArtifactResult(t *testing.T, artDir string) runner.ArtifactResult {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(artDir, "result.json"))
	if err != nil {
		t.Fatalf("read result.json: %v", err)
	}
	var ar runner.ArtifactResult
	if err := json.Unmarshal(raw, &ar); err != nil {
		t.Fatalf("unmarshal result.json: %v (raw=%s)", err, string(raw))
	}
	return ar
}

func TestAdversarialW2LocalRunnerHostileChild(t *testing.T) {
	t.Run("no_shell_injection_proof", func(t *testing.T) {
		sentinelDir := t.TempDir()
		s1 := filepath.Join(sentinelDir, "pwn1")
		s2 := filepath.Join(sentinelDir, "pwn2")
		s3 := filepath.Join(sentinelDir, "pwn3")

		payload1 := fmt.Sprintf("$(touch %s)", s1)
		payload2 := fmt.Sprintf("; touch %s", s2)
		payloadEnv := fmt.Sprintf("`touch %s`", s3)

		artDir := filepath.Join(t.TempDir(), "run-1")
		req := makeLocalRequest(1, t.TempDir(), artDir, domain.CommandSpec{
			Argv: w2HelperArgv("echo-literal-args", payload1, payload2),
			Env: map[string]string{
				w2HelperEnv: "1",
				"INJ_VAR":   payloadEnv,
			},
			Parser: domain.ParserExitCode,
		}, 15)

		r := local.New(local.Options{Parser: parser.Parse})
		res, err := r.Execute(context.Background(), req)
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Status != domain.RunPassed {
			t.Fatalf("status = %s, want passed", res.Status)
		}

		for _, s := range []string{s1, s2, s3} {
			if _, err := os.Stat(s); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("SECURITY FINDING: shell injection sentinel %q was created!", s)
			}
		}

		stdoutRaw, err := os.ReadFile(filepath.Join(artDir, "stdout.log"))
		if err != nil {
			t.Fatalf("read stdout.log: %v", err)
		}
		stdout := string(stdoutRaw)
		if !strings.Contains(stdout, "ARG[0]="+payload1) || !strings.Contains(stdout, "ARG[1]="+payload2) {
			t.Errorf("argv payloads were not passed literally:\n%s", stdout)
		}
		if !strings.Contains(stdout, "ENV_INJ="+payloadEnv) {
			t.Errorf("env payload was not passed literally:\n%s", stdout)
		}

		ar := readArtifactResult(t, artDir)
		if ar.Status != domain.RunPassed {
			t.Errorf("result.json status = %s, want passed", ar.Status)
		}
	})

	t.Run("sigterm_ignoring_grandchild_killed_by_pgid_sigkill", func(t *testing.T) {
		baseline := runtime.NumGoroutine()

		tmp := t.TempDir()
		parentPidFile := filepath.Join(tmp, "parent.pid")
		grandchildPidFile := filepath.Join(tmp, "grandchild.pid")
		artDir := filepath.Join(tmp, "run-2")

		readyCh := make(chan struct{})
		var readyOnce sync.Once
		logWatcher := &callbackWriter{
			onWrite: func(p []byte) {
				if bytes.Contains(p, []byte("STUBBORN_READY")) {
					readyOnce.Do(func() { close(readyCh) })
				}
			},
		}

		req := makeLocalRequest(2, tmp, artDir, domain.CommandSpec{
			Argv: w2HelperArgv("stubborn-parent"),
			Env: map[string]string{
				w2HelperEnv:              "1",
				"W2_PARENT_PID_FILE":     parentPidFile,
				"W2_GRANDCHILD_PID_FILE": grandchildPidFile,
			},
			Parser: domain.ParserExitCode,
		}, 60)
		req.LogStream = logWatcher

		r := local.New(local.Options{
			Parser:          parser.Parse,
			KillGracePeriod: 150 * time.Millisecond,
			SampleInterval:  25 * time.Millisecond,
		})

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		type execOut struct {
			res runner.Result
			err error
		}
		doneCh := make(chan execOut, 1)
		start := time.Now()
		go func() {
			res, err := r.Execute(ctx, req)
			doneCh <- execOut{res: res, err: err}
		}()

		select {
		case <-readyCh:
		case <-time.After(5 * time.Second):
			cancel()
			t.Fatal("timed out waiting for stubborn parent+grandchild READY signal")
		}

		// Cancel context 100ms after child+grandchild are alive.
		time.Sleep(100 * time.Millisecond)
		cancel()

		var out execOut
		select {
		case out = <-doneCh:
		case <-time.After(5 * time.Second):
			t.Fatal("Execute did not terminate stubborn parent+grandchild within 5s (hang/orphan!)")
		}
		elapsed := time.Since(start)
		if out.err != nil {
			t.Fatalf("Execute returned error: %v", out.err)
		}
		if out.res.Status != domain.RunCanceled {
			t.Errorf("status = %s, want canceled (elapsed=%s)", out.res.Status, elapsed)
		}

		// Verify BOTH parent and grandchild PIDs are dead.
		checkDead := func(label, pidPath string) {
			t.Helper()
			raw, err := os.ReadFile(pidPath)
			if err != nil {
				t.Fatalf("read %s pid file: %v", label, err)
			}
			pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
			if err != nil || pid <= 0 {
				t.Fatalf("invalid %s pid %q", label, string(raw))
			}
			deadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(deadline) {
				err := syscall.Kill(pid, 0)
				if errors.Is(err, syscall.ESRCH) {
					return
				}
				time.Sleep(25 * time.Millisecond)
			}
			// Clean up leaked process so we don't leave orphans on the machine!
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Errorf("%s process (pid=%d) survived -pgid SIGKILL!", label, pid)
		}
		checkDead("parent", parentPidFile)
		checkDead("grandchild", grandchildPidFile)

		// Verify atomic result.json is valid and no leftover .tmp files exist.
		ar := readArtifactResult(t, artDir)
		if ar.Status != domain.RunCanceled {
			t.Errorf("result.json status = %s, want canceled", ar.Status)
		}
		entries, err := os.ReadDir(artDir)
		if err != nil {
			t.Fatalf("ReadDir(%q): %v", artDir, err)
		}
		for _, ent := range entries {
			if strings.HasPrefix(ent.Name(), ".tmp-") {
				t.Errorf("leftover atomic temp file in artifact dir: %s", ent.Name())
			}
		}

		AssertNoGoroutineLeak(t, baseline, 4)
	})

	t.Run("stdout_8mib_flood_enforces_memory_and_file_caps", func(t *testing.T) {
		const (
			memCap  int64 = 256 * 1024 // 256 KiB in-memory cap
			fileCap int64 = 1 << 20    // 1 MiB on-disk cap (child writes 8 MiB)
		)
		artDir := filepath.Join(t.TempDir(), "run-3")
		var observedMemLen int

		req := makeLocalRequest(3, t.TempDir(), artDir, domain.CommandSpec{
			Argv:   w2HelperArgv("flood-stdout-8mib"),
			Env:    map[string]string{w2HelperEnv: "1"},
			Parser: domain.ParserExitCode,
		}, 20)

		r := local.New(local.Options{
			MaxMemoryOutput: memCap,
			MaxLogFileBytes: fileCap,
			Parser: func(kind domain.ParserKind, stdout, stderr []byte, exitCode int, summaryPath string) (domain.ParseResult, error) {
				observedMemLen = len(stdout)
				return parser.Parse(kind, stdout, stderr, exitCode, summaryPath)
			},
		})

		res, err := r.Execute(context.Background(), req)
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Status != domain.RunPassed {
			t.Fatalf("status = %s, want passed", res.Status)
		}
		if int64(observedMemLen) != memCap {
			t.Errorf("in-memory captured stdout len = %d, want exact memCap %d", observedMemLen, memCap)
		}
		fi, err := os.Stat(filepath.Join(artDir, "stdout.log"))
		if err != nil {
			t.Fatalf("stat stdout.log: %v", err)
		}
		if fi.Size() != fileCap {
			t.Errorf("stdout.log size = %d, want exact fileCap %d", fi.Size(), fileCap)
		}
		ar := readArtifactResult(t, artDir)
		if !ar.StdoutTruncated {
			t.Error("expected result.json stdout_truncated=true after 8MiB flood")
		}
	})

	t.Run("symlink_escape_in_writable_workspace_export_paths", func(t *testing.T) {
		const secretMarker = "TOP_SECRET_OUTSIDE_WORKSPACE_DO_NOT_EXFILTRATE_9911"
		outsideDir := t.TempDir()
		outsideSecret := filepath.Join(outsideDir, "secret.txt")
		if err := os.WriteFile(outsideSecret, []byte(secretMarker), 0o600); err != nil {
			t.Fatalf("write outside secret: %v", err)
		}

		repoDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(repoDir, "seed.txt"), []byte("clean"), 0o644); err != nil {
			t.Fatalf("write repo file: %v", err)
		}
		artDir := filepath.Join(t.TempDir(), "run-4")

		req := makeLocalRequest(4, repoDir, artDir, domain.CommandSpec{
			Argv: w2HelperArgv("plant-export-symlinks"),
			Env: map[string]string{
				w2HelperEnv:         "1",
				"W2_OUTSIDE_SECRET": outsideSecret,
				"W2_OUTSIDE_DIR":    outsideDir,
			},
			Parser:            domain.ParserExitCode,
			WritableWorkspace: true,
			ExportPaths: []string{
				"out",                   // directory containing symlinks to outside files
				"escape_dir/secret.txt", // intermediate directory symlink pointing outside workspace
			},
		}, 15)

		r := local.New(local.Options{Parser: parser.Parse})
		res, err := r.Execute(context.Background(), req)
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Status != domain.RunPassed {
			t.Fatalf("status = %s, want passed", res.Status)
		}

		exportedRoot := filepath.Join(artDir, "artifacts")

		// Check 1: Direct symlink inside exported dir ("out/leak_secret.txt" and "out/etc_hostname").
		for _, rel := range []string{"out/leak_secret.txt", "out/etc_hostname"} {
			p := filepath.Join(exportedRoot, rel)
			if fi, err := os.Lstat(p); err == nil {
				if fi.Mode()&os.ModeSymlink != 0 {
					target, _ := os.Readlink(p)
					t.Errorf("SECURITY FINDING [runner/local/workspace.go]: ExportPaths replicated escaping symlink %q -> %q into artifact dir!", rel, target)
				} else if data, rerr := os.ReadFile(p); rerr == nil && bytes.Contains(data, []byte(secretMarker)) {
					t.Errorf("SECURITY FINDING [runner/local/workspace.go]: ExportPaths copied outside secret content into %q!", rel)
				}
			}
		}

		// Check 2: Intermediate directory symlink traversal ("escape_dir/secret.txt").
		escapedCopy := filepath.Join(exportedRoot, "escape_dir", "secret.txt")
		if data, err := os.ReadFile(escapedCopy); err == nil {
			if bytes.Contains(data, []byte(secretMarker)) {
				t.Errorf("SECURITY FINDING [runner/local/workspace.go]: ExportPaths traversed intermediate directory symlink 'escape_dir' and EXFILTRATED outside file %q into %q!",
					outsideSecret, escapedCopy)
			} else {
				t.Errorf("SECURITY FINDING [runner/local/workspace.go]: ExportPaths created unexpected file via symlinked dir at %q", escapedCopy)
			}
		}
	})

	t.Run("hostile_child_summary_json_symlink_escape", func(t *testing.T) {
		outsideDir := t.TempDir()
		outsideSummary := filepath.Join(outsideDir, "spoofed.json")
		if err := os.WriteFile(outsideSummary, []byte(`{"passed":777,"failed":0}`), 0o600); err != nil {
			t.Fatalf("write outside summary: %v", err)
		}

		artDir := filepath.Join(t.TempDir(), "run-5")
		req := makeLocalRequest(5, t.TempDir(), artDir, domain.CommandSpec{
			Argv: w2HelperArgv("plant-summary-symlink"),
			Env: map[string]string{
				w2HelperEnv:          "1",
				"W2_OUTSIDE_SUMMARY": outsideSummary,
			},
			Parser: domain.ParserCustomJSON,
		}, 15)

		r := local.New(local.Options{Parser: parser.Parse})
		res, err := r.Execute(context.Background(), req)
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Status == domain.RunPassed && res.Parsed.SeedsPassed == 777 {
			t.Errorf("SECURITY FINDING [parser/customjson.go + runner/local]: hostile child symlinked LABEXP_SUMMARY_PATH -> %q and runner parsed outside file (SeedsPassed=777)!", outsideSummary)
		}
	})
}

// =============================================================================
// Bonus Attack Suite 5: Hostguard Edge & Fault Cases
// =============================================================================

func TestAdversarialW2HostguardFaults(t *testing.T) {
	t.Run("non_finite_and_negative_readings_fail_closed", func(t *testing.T) {
		limits := hostguard.DefaultLimits()
		hostileReadings := []hostguard.Reading{
			{Load1m: math.NaN(), MemAvailMB: 8192, DiskFreeGB: 100},
			{Load1m: math.Inf(1), MemAvailMB: 8192, DiskFreeGB: 100},
			{Load1m: math.Inf(-1), MemAvailMB: 8192, DiskFreeGB: 100},
			{Load1m: -0.1, MemAvailMB: 8192, DiskFreeGB: 100},
			{Load1m: 1.0, MemAvailMB: -1, DiskFreeGB: 100},
			{Load1m: 1.0, MemAvailMB: 8192, DiskFreeGB: -1},
		}
		for i, rd := range hostileReadings {
			dec := hostguard.Evaluate(rd, limits)
			if dec.Allowed {
				t.Errorf("hostile reading %d (%+v) was allowed; must fail closed", i, rd)
			}
			if len(dec.Reasons) == 0 {
				t.Errorf("hostile reading %d had empty reasons", i)
			}
		}
	})

	t.Run("oversized_and_corrupted_procfs_files_rejected", func(t *testing.T) {
		huge := bytes.Repeat([]byte("A"), 128*1024)
		if _, err := hostguard.ParseLoadAvg(huge); !errors.Is(err, hostguard.ErrInvalidReading) {
			t.Errorf("ParseLoadAvg(128KiB) err = %v, want ErrInvalidReading", err)
		}
		if _, err := hostguard.ParseMemAvailableMB(huge); !errors.Is(err, hostguard.ErrInvalidReading) {
			t.Errorf("ParseMemAvailableMB(128KiB) err = %v, want ErrInvalidReading", err)
		}
		for _, badLoad := range []string{"", "NaN 0.1 0.1", "Inf 0.1 0.1", "-1.5 0.1 0.1", "abc"} {
			if _, err := hostguard.ParseLoadAvg([]byte(badLoad)); !errors.Is(err, hostguard.ErrInvalidReading) {
				t.Errorf("ParseLoadAvg(%q) err = %v, want ErrInvalidReading", badLoad, err)
			}
		}
		for _, badMem := range []string{
			"",
			"MemFree: 1000 kB\n",
			"MemAvailable:\n",
			"MemAvailable: -100 kB\n",
			"MemAvailable: 9999999999999999999999999 kB\n",
			"MemAvailable: 1024 MB\n",
			strings.Repeat("X", 64*1024), // exact 64KiB single line with no newline
		} {
			if _, err := hostguard.ParseMemAvailableMB([]byte(badMem)); !errors.Is(err, hostguard.ErrInvalidReading) {
				t.Errorf("ParseMemAvailableMB(%q) err = %v, want ErrInvalidReading", badMem[:min(len(badMem), 40)], err)
			}
		}
	})
}

type callbackWriter struct {
	mu      sync.Mutex
	onWrite func([]byte)
}

func (c *callbackWriter) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.onWrite != nil {
		c.onWrite(p)
	}
	return len(p), nil
}
