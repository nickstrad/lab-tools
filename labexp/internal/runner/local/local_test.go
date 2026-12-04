package local

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/runner"
)

// TestHelperProcess is invoked as a subprocess by local runner tests.
// It is a no-op when GO_WANT_HELPER_PROCESS != "1".
func TestHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS") != "1" {
		return
	}

	args := os.Args
	sepIdx := slices.Index(args, "--")
	if sepIdx == -1 || sepIdx+1 >= len(args) {
		fmt.Fprintln(os.Stderr, "helper missing mode arguments after --")
		os.Exit(2)
	}
	modeArgs := args[sepIdx+1:]
	mode := modeArgs[0]

	switch mode {
	case "echo-env":
		fmt.Printf("ARGS=%s\n", strings.Join(modeArgs[1:], ","))
		fmt.Printf("ARTIFACT_DIR=%s\n", os.Getenv("LABEXP_ARTIFACT_DIR"))
		fmt.Printf("SUMMARY_PATH=%s\n", os.Getenv("LABEXP_SUMMARY_PATH"))
		fmt.Printf("SEED_BASE=%s\n", os.Getenv("DST_SEED_BASE"))
		fmt.Printf("SEED_COUNT=%s\n", os.Getenv("DST_SEEDS"))
		os.Exit(0)

	case "echo-assert":
		fmt.Printf("ASSERT_ENV=%s\n", os.Getenv("MY_ASSERT"))
		fmt.Printf("ARGS=%s\n", strings.Join(modeArgs[1:], ","))
		os.Exit(0)

	case "duration-check":
		if len(modeArgs) < 2 {
			os.Exit(2)
		}
		fmt.Printf("DURATION=%s\n", modeArgs[1])
		os.Exit(0)

	case "custom-json":
		summaryPath := os.Getenv("LABEXP_SUMMARY_PATH")
		raw := `{"passed":7,"failed":0,"skipped":2,"metrics":{"throughput":42.5}}`
		if err := os.WriteFile(summaryPath, []byte(raw), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "write summary: %v\n", err)
			os.Exit(2)
		}
		fmt.Println("custom json done")
		os.Exit(0)

	case "seed-check":
		// Expected args: seed-check -seed <N>
		if len(modeArgs) < 3 || modeArgs[1] != "-seed" {
			fmt.Fprintln(os.Stderr, "expected: seed-check -seed <N>")
			os.Exit(2)
		}
		seedStr := modeArgs[2]
		artDir := os.Getenv("LABEXP_ARTIFACT_DIR")
		logPath := filepath.Join(artDir, "executed_seeds.txt")
		f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			fmt.Fprintf(os.Stderr, "open executed_seeds.txt: %v\n", err)
			os.Exit(2)
		}
		_, _ = fmt.Fprintln(f, seedStr)
		_ = f.Close()

		if sleepSeed := os.Getenv("SLEEP_ON_SEED"); sleepSeed != "" && sleepSeed == seedStr {
			fmt.Println("READY")
			time.Sleep(30 * time.Second)
		}

		failList := strings.Split(os.Getenv("FAIL_SEEDS"), ",")
		if slices.Contains(failList, seedStr) {
			fmt.Fprintf(os.Stderr, "seed %s failed\n", seedStr)
			os.Exit(3)
		}
		fmt.Printf("seed %s ok\n", seedStr)
		os.Exit(0)

	case "mutate-and-fail":
		// Mutate an existing file and create crasher in export path, then fail.
		if err := os.WriteFile("tracked.txt", []byte("mutated-in-workspace"), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "mutate tracked.txt: %v\n", err)
			os.Exit(2)
		}
		crashDir := filepath.Join("testdata", "fuzz", "FuzzDemo")
		if err := os.MkdirAll(crashDir, 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "mkdir crashDir: %v\n", err)
			os.Exit(2)
		}
		if err := os.WriteFile(filepath.Join(crashDir, "crash-01"), []byte("crash-input-bytes"), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "write crash: %v\n", err)
			os.Exit(2)
		}
		fmt.Fprintln(os.Stderr, "fuzz failure triggered")
		os.Exit(1)

	case "sleep-ignore-sigterm":
		// Ignore SIGTERM and spawn a grandchild that also ignores SIGTERM and
		// closes stdout/stderr so we test full process-group SIGKILL escalation.
		signal.Ignore(syscall.SIGTERM)
		pidFile := os.Getenv("GRANDCHILD_PID_FILE")
		gc := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$", "--", "grandchild-sleep")
		gc.Env = append(os.Environ(), "GO_WANT_HELPER_PROCESS=1")
		gc.Stdout = nil
		gc.Stderr = nil
		if err := gc.Start(); err != nil {
			fmt.Fprintf(os.Stderr, "start grandchild: %v\n", err)
			os.Exit(2)
		}
		if pidFile != "" {
			_ = os.WriteFile(pidFile, []byte(strconv.Itoa(gc.Process.Pid)), 0o644)
		}
		fmt.Println("READY")
		time.Sleep(30 * time.Second)
		os.Exit(0)

	case "grandchild-sleep":
		signal.Ignore(syscall.SIGTERM)
		time.Sleep(30 * time.Second)
		os.Exit(0)

	case "flood-output":
		chunk := bytes.Repeat([]byte("A"), 1024)
		errChunk := bytes.Repeat([]byte("E"), 1024)
		for range 128 {
			_, _ = os.Stdout.Write(chunk)
			_, _ = os.Stderr.Write(errChunk)
		}
		os.Exit(0)

	case "exit-with":
		code, _ := strconv.Atoi(modeArgs[1])
		fmt.Fprintf(os.Stderr, "exiting with %d\n", code)
		os.Exit(code)

	case "self-sigkill":
		_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
		time.Sleep(time.Second)
		os.Exit(1)

	default:
		fmt.Fprintf(os.Stderr, "unknown helper mode %q\n", mode)
		os.Exit(2)
	}
}

func helperArgv(modeArgs ...string) []string {
	argv := make([]string, 0, 3+len(modeArgs))
	argv = append(argv, os.Args[0], "-test.run=^TestHelperProcess$", "--")
	argv = append(argv, modeArgs...)
	return argv
}

func i64(v int64) *int64 { return &v }

func baseRequest(t *testing.T, mode domain.SeedMode, argv []string) runner.Request {
	t.Helper()
	return runner.Request{
		RunID: 101,
		Repo: domain.Repo{
			ID:        1,
			Slug:      domain.MustSlug("demo-repo"),
			LocalPath: t.TempDir(),
		},
		Experiment: domain.Experiment{
			ID:         10,
			RepoID:     1,
			Slug:       domain.MustSlug("demo-exp"),
			Kind:       domain.KindDST,
			Backend:    domain.BackendLocal,
			SeedMode:   mode,
			Enabled:    true,
			SeedCursor: 1,
			Spec: domain.ExperimentSpec{
				Command: domain.CommandSpec{
					Argv:   argv,
					Env:    map[string]string{"GO_WANT_HELPER_PROCESS": "1"},
					Parser: domain.ParserExitCode,
				},
				Resources: domain.ResourceSpec{
					EstCPUMillis: 1000,
					EstMemoryMB:  128,
					MaxMemoryMB:  512,
					TimeoutSec:   30,
				},
			},
		},
		ArtifactDir: filepath.Join(t.TempDir(), "run-101"),
	}
}

func readArtifactResult(t *testing.T, artDir string) runner.ArtifactResult {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(artDir, "result.json"))
	if err != nil {
		t.Fatalf("read result.json: %v", err)
	}
	var res runner.ArtifactResult
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatalf("unmarshal result.json: %v\nraw:\n%s", err, string(raw))
	}
	return res
}

func readArtifactManifest(t *testing.T, artDir string) runner.ArtifactManifest {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(artDir, "manifest.json"))
	if err != nil {
		t.Fatalf("read manifest.json: %v", err)
	}
	var m runner.ArtifactManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal manifest.json: %v", err)
	}
	return m
}

func TestExecuteSeedModesAndEvidenceContract(t *testing.T) {
	r := New(Options{})
	if r.Backend() != domain.BackendLocal {
		t.Fatalf("Backend() = %q, want local", r.Backend())
	}

	t.Run("range_mode_and_env_substitution", func(t *testing.T) {
		req := baseRequest(t, domain.SeedModeRange, helperArgv("echo-env", "{{.SeedBase}}", "{{.SeedCount}}", "{{.ArtifactDir}}"))
		req.SeedBase = i64(100)
		req.SeedCount = i64(25)
		req.Experiment.Spec.Command.Env["DST_SEED_BASE"] = "{{.SeedBase}}"
		req.Experiment.Spec.Command.Env["DST_SEEDS"] = "{{.SeedCount}}"

		var live bytes.Buffer
		req.LogStream = &live

		res, err := r.Execute(context.Background(), req)
		if err != nil {
			t.Fatalf("Execute error: %v", err)
		}
		if res.Status != domain.RunPassed {
			t.Fatalf("Status = %q, want passed", res.Status)
		}
		if res.ExitCode == nil || *res.ExitCode != 0 {
			t.Fatalf("ExitCode = %v, want 0", res.ExitCode)
		}
		if res.Resource.DiskWrittenBytes <= 0 {
			t.Fatalf("DiskWrittenBytes = %d, want > 0", res.Resource.DiskWrittenBytes)
		}

		stdoutBytes, err := os.ReadFile(filepath.Join(req.ArtifactDir, "stdout.log"))
		if err != nil {
			t.Fatal(err)
		}
		out := string(stdoutBytes)
		if !strings.Contains(out, "ARGS=100,25,"+req.ArtifactDir) {
			t.Fatalf("unexpected stdout ARGS line:\n%s", out)
		}
		if !strings.Contains(out, "SEED_BASE=100") || !strings.Contains(out, "SEED_COUNT=25") {
			t.Fatalf("env templates not substituted:\n%s", out)
		}
		if !strings.Contains(out, "SUMMARY_PATH="+filepath.Join(req.ArtifactDir, "summary.json")) {
			t.Fatalf("LABEXP_SUMMARY_PATH missing:\n%s", out)
		}
		if !strings.Contains(live.String(), "SEED_BASE=100") {
			t.Fatalf("LogStream mirror missed stdout:\n%s", live.String())
		}

		manifest := readArtifactManifest(t, req.ArtifactDir)
		if manifest.RunID != req.RunID || manifest.RepoSlug != "demo-repo" || manifest.Experiment != "demo-exp" {
			t.Fatalf("unexpected manifest: %+v", manifest)
		}
		artRes := readArtifactResult(t, req.ArtifactDir)
		if artRes.Status != domain.RunPassed || artRes.SeedsPassed != 1 {
			t.Fatalf("unexpected artifact result: %+v", artRes)
		}
	})

	t.Run("duration_mode", func(t *testing.T) {
		req := baseRequest(t, domain.SeedModeDuration, helperArgv("duration-check", "{{.Duration}}"))
		req.Duration = 5 * time.Minute

		res, err := r.Execute(context.Background(), req)
		if err != nil {
			t.Fatalf("Execute error: %v", err)
		}
		if res.Status != domain.RunPassed {
			t.Fatalf("Status = %q, want passed", res.Status)
		}
		stdoutBytes, err := os.ReadFile(filepath.Join(req.ArtifactDir, "stdout.log"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(stdoutBytes), "DURATION=5m") {
			t.Fatalf("unexpected duration output: %q", string(stdoutBytes))
		}
	})

	t.Run("none_mode_custom_json_summary", func(t *testing.T) {
		req := baseRequest(t, domain.SeedModeNone, helperArgv("custom-json"))
		req.Experiment.Spec.Command.Parser = domain.ParserCustomJSON

		res, err := r.Execute(context.Background(), req)
		if err != nil {
			t.Fatalf("Execute error: %v", err)
		}
		if res.Status != domain.RunPassed {
			t.Fatalf("Status = %q, want passed", res.Status)
		}
		if res.Parsed.SeedsPassed != 7 || res.Parsed.SeedsSkipped != 2 || res.Parsed.Metrics["throughput"] != 42.5 {
			t.Fatalf("unexpected parsed summary: %+v", res.Parsed)
		}
	})

	t.Run("loop_mode_stop_on_first_failure", func(t *testing.T) {
		req := baseRequest(t, domain.SeedModeLoop, helperArgv("seed-check", "-seed", "{{.Seed}}"))
		req.SeedBase = i64(10)
		req.SeedCount = i64(5)
		req.StopOnFirstFailure = true
		req.Experiment.Spec.Command.Env["FAIL_SEEDS"] = "11,13"

		res, err := r.Execute(context.Background(), req)
		if err != nil {
			t.Fatalf("Execute error: %v", err)
		}
		if res.Status != domain.RunFailed {
			t.Fatalf("Status = %q, want failed", res.Status)
		}
		if res.Parsed.SeedsPassed != 1 || res.Parsed.SeedsFailed != 1 {
			t.Fatalf("expected 1 passed + 1 failed before stopping, got %+v", res.Parsed)
		}
		if !strings.Contains(res.Parsed.ReplayCmd, "-seed 11") {
			t.Fatalf("ReplayCmd %q missing failing seed 11", res.Parsed.ReplayCmd)
		}
		if res.ExitCode == nil || *res.ExitCode != 3 {
			t.Fatalf("ExitCode = %v, want 3", res.ExitCode)
		}
	})
}

func TestWritableWorkspaceIsolationAndExportPathsOnFailure(t *testing.T) {
	repoDir := t.TempDir()
	origFile := filepath.Join(repoDir, "tracked.txt")
	if err := os.WriteFile(origFile, []byte("original-content"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Create a .git directory to confirm it is skipped cleanly without error.
	if err := os.MkdirAll(filepath.Join(repoDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	workTempRoot := t.TempDir()
	r := New(Options{WorkTempRoot: workTempRoot})

	req := baseRequest(t, domain.SeedModeNone, helperArgv("mutate-and-fail"))
	req.Repo.LocalPath = repoDir
	req.Experiment.Spec.Command.WritableWorkspace = true
	req.Experiment.Spec.Command.ExportPaths = []string{"testdata/fuzz", "nonexistent/optional"}

	res, err := r.Execute(context.Background(), req)
	if err != nil {
		t.Fatalf("Execute error: %v", err)
	}
	if res.Status != domain.RunFailed {
		t.Fatalf("Status = %q, want failed", res.Status)
	}

	// 1. Original repo checkout MUST remain completely untouched.
	gotOrig, err := os.ReadFile(origFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotOrig) != "original-content" {
		t.Fatalf("original checkout was mutated: %q", string(gotOrig))
	}

	// 2. ExportPaths MUST be preserved in <artifactDir>/artifacts/ even on failure.
	exportedCrash := filepath.Join(req.ArtifactDir, "artifacts", "testdata", "fuzz", "FuzzDemo", "crash-01")
	gotCrash, err := os.ReadFile(exportedCrash)
	if err != nil {
		t.Fatalf("exported crasher missing at %q: %v", exportedCrash, err)
	}
	if string(gotCrash) != "crash-input-bytes" {
		t.Fatalf("exported crasher content = %q, want crash-input-bytes", string(gotCrash))
	}

	// 3. Temporary workspace MUST be cleaned up after Execute returns.
	leftovers, err := os.ReadDir(workTempRoot)
	if err != nil {
		t.Fatal(err)
	}
	if len(leftovers) != 0 {
		t.Fatalf("temporary workspace not cleaned up: %v", leftovers)
	}
}

type readyWatcher struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	once  sync.Once
	ready chan struct{}
}

func (w *readyWatcher) Write(p []byte) (int, error) {
	w.mu.Lock()
	w.buf.Write(p)
	found := bytes.Contains(w.buf.Bytes(), []byte("READY"))
	w.mu.Unlock()
	if found {
		w.once.Do(func() { close(w.ready) })
	}
	return len(p), nil
}

func assertPIDDead(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		err := syscall.Kill(pid, 0)
		if errors.Is(err, syscall.ESRCH) {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("process %d is still alive (orphaned!)", pid)
}

func TestExecuteCancelKillsProcessGroupZeroOrphans(t *testing.T) {
	r := New(Options{
		KillGracePeriod: 150 * time.Millisecond,
		SampleInterval:  25 * time.Millisecond,
	})

	pidFile := filepath.Join(t.TempDir(), "grandchild.pid")
	watcher := &readyWatcher{ready: make(chan struct{})}

	req := baseRequest(t, domain.SeedModeNone, helperArgv("sleep-ignore-sigterm"))
	req.Experiment.Spec.Command.Env["GRANDCHILD_PID_FILE"] = pidFile
	req.LogStream = watcher

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var (
		res runner.Result
		err error
		wg  sync.WaitGroup
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		res, err = r.Execute(ctx, req)
	}()

	select {
	case <-watcher.ready:
	case <-time.After(5 * time.Second):
		cancel()
		wg.Wait()
		t.Fatal("timed out waiting for helper process READY")
	}

	cancel()
	wg.Wait()

	if err != nil {
		t.Fatalf("Execute returned unexpected error: %v", err)
	}
	if res.Status != domain.RunCanceled {
		t.Fatalf("Status = %q, want canceled", res.Status)
	}
	if res.Resource.OOMKilled {
		t.Fatal("cancel-induced SIGKILL must not be classified as OOMKilled")
	}

	artRes := readArtifactResult(t, req.ArtifactDir)
	if artRes.Status != domain.RunCanceled {
		t.Fatalf("result.json status = %q, want canceled", artRes.Status)
	}

	pidBytes, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("read grandchild pid file: %v", err)
	}
	gcPID, err := strconv.Atoi(strings.TrimSpace(string(pidBytes)))
	if err != nil || gcPID <= 0 {
		t.Fatalf("invalid grandchild pid %q: %v", string(pidBytes), err)
	}
	assertPIDDead(t, gcPID)
}

func TestExecuteTimeoutReturnsIncompleteAndZeroOrphans(t *testing.T) {
	r := New(Options{
		KillGracePeriod: 150 * time.Millisecond,
		SampleInterval:  25 * time.Millisecond,
	})

	pidFile := filepath.Join(t.TempDir(), "grandchild.pid")
	req := baseRequest(t, domain.SeedModeNone, helperArgv("sleep-ignore-sigterm"))
	req.Experiment.Spec.Command.Env["GRANDCHILD_PID_FILE"] = pidFile
	req.Experiment.Spec.Resources.TimeoutSec = 1

	start := time.Now()
	res, err := r.Execute(context.Background(), req)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Execute returned unexpected error: %v", err)
	}
	if res.Status != domain.RunIncomplete {
		t.Fatalf("Status = %q, want incomplete", res.Status)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("timeout took too long: %s", elapsed)
	}
	if res.Resource.OOMKilled {
		t.Fatal("timeout-induced SIGKILL must not be classified as OOMKilled")
	}

	artRes := readArtifactResult(t, req.ArtifactDir)
	if artRes.Status != domain.RunIncomplete {
		t.Fatalf("result.json status = %q, want incomplete", artRes.Status)
	}

	if pidBytes, err := os.ReadFile(pidFile); err == nil {
		if gcPID, err := strconv.Atoi(strings.TrimSpace(string(pidBytes))); err == nil && gcPID > 0 {
			assertPIDDead(t, gcPID)
		}
	}
}

func TestExecuteBoundedOutputCapsPreventOOMAndDeadlock(t *testing.T) {
	const memCap = 2048
	const fileCap = 8192

	r := New(Options{
		MaxMemoryOutput: memCap,
		MaxLogFileBytes: fileCap,
	})

	var observedStdoutLen, observedStderrLen int
	r.opts.Parser = func(kind domain.ParserKind, stdout, stderr []byte, exitCode int, summaryPath string) (domain.ParseResult, error) {
		observedStdoutLen = len(stdout)
		observedStderrLen = len(stderr)
		return runner.DefaultOutputParser(kind, stdout, stderr, exitCode, summaryPath)
	}

	req := baseRequest(t, domain.SeedModeNone, helperArgv("flood-output"))
	res, err := r.Execute(context.Background(), req)
	if err != nil {
		t.Fatalf("Execute error: %v", err)
	}
	if res.Status != domain.RunPassed {
		t.Fatalf("Status = %q, want passed", res.Status)
	}
	if observedStdoutLen > memCap || observedStderrLen > memCap {
		t.Fatalf("parser received unbounded output: stdout=%d stderr=%d cap=%d", observedStdoutLen, observedStderrLen, memCap)
	}

	for _, name := range []string{"stdout.log", "stderr.log"} {
		info, err := os.Stat(filepath.Join(req.ArtifactDir, name))
		if err != nil {
			t.Fatal(err)
		}
		if info.Size() > fileCap {
			t.Fatalf("%s size %d exceeded fileCap %d", name, info.Size(), fileCap)
		}
	}

	artRes := readArtifactResult(t, req.ArtifactDir)
	if !artRes.StdoutTruncated || !artRes.StderrTruncated {
		t.Fatalf("expected truncated flags true, got stdout=%v stderr=%v", artRes.StdoutTruncated, artRes.StderrTruncated)
	}
}

// A SIGKILL that labexp did not send is a crash. Only the cgroup oom_kill
// counter makes a run an OOM.
func TestExecuteForeignSIGKILLIsCrashNotOOM(t *testing.T) {
	r := New(Options{})
	req := baseRequest(t, domain.SeedModeNone, helperArgv("self-sigkill"))

	res, err := r.Execute(context.Background(), req)
	if err != nil {
		t.Fatalf("Execute error: %v", err)
	}
	if res.Status != domain.RunFailed {
		t.Fatalf("Status = %q, want failed", res.Status)
	}
	if res.Signal != "SIGKILL" {
		t.Fatalf("Signal = %q, want SIGKILL", res.Signal)
	}
	if res.Resource.OOMKilled {
		t.Fatal("a foreign SIGKILL must not be reported as OOM without the cgroup counter")
	}
	if res.Parsed.FailureClass != domain.ClassCrash {
		t.Fatalf("FailureClass = %q, want crash", res.Parsed.FailureClass)
	}
	if res.Parsed.FailureFingerprint == "" {
		t.Fatal("crash needs a fingerprint")
	}
}

func TestSystemdWrapFallbackAndRequiredError(t *testing.T) {
	args := BuildSystemdRunArgs("/usr/bin/systemd-run", []string{"go", "test", "./..."}, 1536, 1500)
	want := []string{
		"/usr/bin/systemd-run", "--user", "--scope", "--quiet",
		"-p", "MemoryMax=1536M",
		"-p", "MemorySwapMax=0",
		"-p", "CPUQuota=150%",
		"--", "go", "test", "./...",
	}
	if !slices.Equal(args, want) {
		t.Fatalf("BuildSystemdRunArgs = %v, want %v", args, want)
	}

	missingLookPath := func(string) (string, error) {
		return "", exec.ErrNotFound
	}

	t.Run("fallback_when_not_required", func(t *testing.T) {
		r := New(Options{
			UseSystemdCgroups: true,
			RequireSystemd:    false,
			SystemdLookPath:   missingLookPath,
		})
		req := baseRequest(t, domain.SeedModeNone, helperArgv("echo-env"))
		res, err := r.Execute(context.Background(), req)
		if err != nil {
			t.Fatalf("Execute error: %v", err)
		}
		if res.Status != domain.RunPassed {
			t.Fatalf("Status = %q, want passed on fallback", res.Status)
		}
	})

	t.Run("infra_error_when_required", func(t *testing.T) {
		r := New(Options{
			UseSystemdCgroups: true,
			RequireSystemd:    true,
			SystemdLookPath:   missingLookPath,
		})
		req := baseRequest(t, domain.SeedModeNone, helperArgv("echo-env"))
		res, err := r.Execute(context.Background(), req)
		if err != nil {
			t.Fatalf("Execute error: %v", err)
		}
		if res.Status != domain.RunInfraError {
			t.Fatalf("Status = %q, want infra_error", res.Status)
		}
	})
}

func TestProcfsAndCgroupParsers(t *testing.T) {
	statusSample := []byte("Name:\tlabexp\nVmPeak:\t  123456 kB\nVmHWM:\t   42100 kB\nThreads:\t4\n")
	gotRSS, ok := parseProcStatusVmHWM(statusSample)
	if !ok || gotRSS != 42100*1024 {
		t.Fatalf("parseProcStatusVmHWM = (%d, %v), want (%d, true)", gotRSS, ok, 42100*1024)
	}
	if _, ok := parseProcStatusVmHWM([]byte("Name:\tfoo\n")); ok {
		t.Fatal("expected ok == false when VmHWM missing")
	}

	cgSample := []byte("0::/user.slice/user-1000.slice/app.slice/run-r42.scope\n")
	cgPath, ok := parseCgroupV2Path(cgSample)
	if !ok || cgPath != "/user.slice/user-1000.slice/app.slice/run-r42.scope" {
		t.Fatalf("parseCgroupV2Path = (%q, %v)", cgPath, ok)
	}
	if _, ok := parseCgroupV2Path([]byte("0::/../../etc/passwd\n")); ok {
		t.Fatal("path traversal in cgroup path must be rejected")
	}

	memEvents := []byte("low 0\nhigh 0\nmax 3\noom 2\noom_kill 1\noom_group_kill 1\n")
	oomCount, ok := parseCgroupMemoryEventsOOM(memEvents)
	if !ok || oomCount != 2 {
		t.Fatalf("parseCgroupMemoryEventsOOM = (%d, %v), want (2, true)", oomCount, ok)
	}
}

func TestPropertyLoopSeedExecutionAndAtomicResults(t *testing.T) {
	rng := rand.New(rand.NewPCG(20261203, 987654321))
	r := New(Options{})

	const trials = 12
	for trial := range trials {
		base := int64(rng.IntN(1_000_000) + 1)
		count := int64(rng.IntN(6) + 1) // 1..6 seeds per trial

		failSet := make(map[int64]bool)
		var failList []string
		var expectedPass, expectedFail int64
		var firstFailSeed int64
		for i := range count {
			seed := base + i
			if rng.IntN(3) == 0 {
				failSet[seed] = true
				failList = append(failList, strconv.FormatInt(seed, 10))
				expectedFail++
				if firstFailSeed == 0 {
					firstFailSeed = seed
				}
			} else {
				expectedPass++
			}
		}

		req := baseRequest(t, domain.SeedModeLoop, helperArgv("seed-check", "-seed", "{{.Seed}}"))
		req.RunID = int64(trial + 1)
		req.SeedBase = i64(base)
		req.SeedCount = i64(count)
		req.Experiment.Spec.Command.Env["FAIL_SEEDS"] = strings.Join(failList, ",")

		res, err := r.Execute(context.Background(), req)
		if err != nil {
			t.Fatalf("trial %d: Execute error: %v", trial, err)
		}

		// 1. Executed seed set must match [base, base+count) exactly in order.
		rawSeeds, err := os.ReadFile(filepath.Join(req.ArtifactDir, "executed_seeds.txt"))
		if err != nil {
			t.Fatalf("trial %d: read executed_seeds.txt: %v", trial, err)
		}
		lines := strings.Fields(string(rawSeeds))
		if int64(len(lines)) != count {
			t.Fatalf("trial %d: executed %d seeds, want %d (lines=%v)", trial, len(lines), count, lines)
		}
		for i, line := range lines {
			gotSeed, err := strconv.ParseInt(line, 10, 64)
			if err != nil {
				t.Fatalf("trial %d: invalid seed line %q: %v", trial, line, err)
			}
			wantSeed := base + int64(i)
			if gotSeed != wantSeed {
				t.Fatalf("trial %d: seed[%d] = %d, want %d", trial, i, gotSeed, wantSeed)
			}
		}

		// 2. Conservation invariant: SeedsPassed + SeedsFailed == count.
		if res.Parsed.SeedsPassed+res.Parsed.SeedsFailed != count {
			t.Fatalf("trial %d: passed(%d)+failed(%d) != count(%d)",
				trial, res.Parsed.SeedsPassed, res.Parsed.SeedsFailed, count)
		}
		if res.Parsed.SeedsPassed != expectedPass || res.Parsed.SeedsFailed != expectedFail {
			t.Fatalf("trial %d: got passed=%d failed=%d, want passed=%d failed=%d",
				trial, res.Parsed.SeedsPassed, res.Parsed.SeedsFailed, expectedPass, expectedFail)
		}

		// 3. Status & exact ReplayCmd on failures.
		wantStatus := domain.RunPassed
		if expectedFail > 0 {
			wantStatus = domain.RunFailed
		}
		if res.Status != wantStatus {
			t.Fatalf("trial %d: status=%q, want %q", trial, res.Status, wantStatus)
		}
		if expectedFail > 0 {
			wantToken := fmt.Sprintf("-seed %d", firstFailSeed)
			if !strings.Contains(res.Parsed.ReplayCmd, wantToken) {
				t.Fatalf("trial %d: ReplayCmd %q missing exact failing seed token %q",
					trial, res.Parsed.ReplayCmd, wantToken)
			}
		}

		// 4. Atomic result.json must be valid JSON matching Result.
		artRes := readArtifactResult(t, req.ArtifactDir)
		if artRes.Status != wantStatus {
			t.Fatalf("trial %d: result.json status=%q, want %q", trial, artRes.Status, wantStatus)
		}
		if artRes.SeedsPassed != expectedPass || artRes.SeedsFailed != expectedFail {
			t.Fatalf("trial %d: result.json counts (%d/%d) != (%d/%d)",
				trial, artRes.SeedsPassed, artRes.SeedsFailed, expectedPass, expectedFail)
		}
		if expectedFail > 0 && artRes.ReplayCmd != res.Parsed.ReplayCmd {
			t.Fatalf("trial %d: result.json ReplayCmd %q != %q", trial, artRes.ReplayCmd, res.Parsed.ReplayCmd)
		}
	}
}

func TestExecuteLoopModeCancelMidSweep(t *testing.T) {
	r := New(Options{KillGracePeriod: 150 * time.Millisecond})
	watcher := &readyWatcher{ready: make(chan struct{})}

	req := baseRequest(t, domain.SeedModeLoop, helperArgv("seed-check", "-seed", "{{.Seed}}"))
	req.SeedBase = i64(20)
	req.SeedCount = i64(10)
	req.Experiment.Spec.Command.Env["SLEEP_ON_SEED"] = "22"
	req.LogStream = watcher

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var (
		res runner.Result
		err error
		wg  sync.WaitGroup
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		res, err = r.Execute(ctx, req)
	}()

	select {
	case <-watcher.ready:
	case <-time.After(5 * time.Second):
		cancel()
		wg.Wait()
		t.Fatal("timed out waiting for loop seed 22 READY")
	}

	cancel()
	wg.Wait()

	if err != nil {
		t.Fatalf("Execute error: %v", err)
	}
	if res.Status != domain.RunCanceled {
		t.Fatalf("Status = %q, want canceled", res.Status)
	}
	if res.Parsed.SeedsPassed != 2 {
		t.Fatalf("expected 2 completed seeds (20, 21) before cancel on 22, got passed=%d", res.Parsed.SeedsPassed)
	}
	rawSeeds, err := os.ReadFile(filepath.Join(req.ArtifactDir, "executed_seeds.txt"))
	if err != nil {
		t.Fatal(err)
	}
	gotSeeds := strings.Fields(string(rawSeeds))
	wantPrefix := []string{"20", "21", "22"}
	if !slices.Equal(gotSeeds, wantPrefix) {
		t.Fatalf("executed seeds = %v, want exact prefix %v", gotSeeds, wantPrefix)
	}

	artRes := readArtifactResult(t, req.ArtifactDir)
	if artRes.Status != domain.RunCanceled || artRes.SeedsPassed != 2 {
		t.Fatalf("unexpected result.json on mid-loop cancel: %+v", artRes)
	}
}

func TestExecuteRecordsToolchainAndGitCommit(t *testing.T) {
	r := New(Options{})
	req := baseRequest(t, domain.SeedModeNone, helperArgv("echo-env"))
	// Point LocalPath to the enclosing lab-tools git repository if present.
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	req.Repo.LocalPath = cwd

	res, err := r.Execute(context.Background(), req)
	if err != nil {
		t.Fatalf("Execute error: %v", err)
	}
	if res.Status != domain.RunPassed {
		t.Fatalf("Status = %q, want passed", res.Status)
	}
	if !strings.HasPrefix(res.Toolchain, "go version ") {
		t.Fatalf("Toolchain = %q, want prefix 'go version '", res.Toolchain)
	}
	manifest := readArtifactManifest(t, req.ArtifactDir)
	if manifest.Toolchain != res.Toolchain {
		t.Fatalf("manifest.Toolchain = %q != %q", manifest.Toolchain, res.Toolchain)
	}
}

func TestLoopFailedSeedsAndOneFingerprintAcrossSeeds(t *testing.T) {
	r := New(Options{})
	base, count := int64(1), int64(6)
	req := baseRequest(t, domain.SeedModeLoop, helperArgv("seed-check", "-seed", "{{.Seed}}"))
	req.SeedBase, req.SeedCount = &base, &count
	req.Experiment.Spec.Command.Env["FAIL_SEEDS"] = "3,5"

	res, err := r.Execute(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != domain.RunFailed || res.Parsed.FailureClass != domain.ClassTest {
		t.Fatalf("status/class = %q/%q, want failed/test", res.Status, res.Parsed.FailureClass)
	}
	var seeds []int64
	for _, fs := range res.Parsed.FailedSeeds {
		seeds = append(seeds, fs.Seed)
	}
	if !slices.Equal(seeds, []int64{3, 5}) {
		t.Fatalf("failed seeds = %v, want [3 5]", seeds)
	}
	art := readArtifactResult(t, req.ArtifactDir)
	if len(art.FailedSeeds) != 2 || art.FailureClass != domain.ClassTest {
		t.Fatalf("result.json failed_seeds/class = %+v / %q", art.FailedSeeds, art.FailureClass)
	}
	if res.Parsed.ReplayCmd == "" || res.Parsed.FailureFingerprint == "" {
		t.Fatalf("replay %q fingerprint %q", res.Parsed.ReplayCmd, res.Parsed.FailureFingerprint)
	}

	// The same bug at other seeds is the same fingerprint.
	req2 := baseRequest(t, domain.SeedModeLoop, helperArgv("seed-check", "-seed", "{{.Seed}}"))
	b2, c2 := int64(40), int64(1)
	req2.SeedBase, req2.SeedCount = &b2, &c2
	req2.Experiment.Spec.Command.Env["FAIL_SEEDS"] = "40"
	res2, err := r.Execute(context.Background(), req2)
	if err != nil {
		t.Fatal(err)
	}
	if res2.Parsed.FailureFingerprint != res.Parsed.FailureFingerprint {
		t.Fatalf("fingerprint differs across seeds: %q vs %q", res.Parsed.FailureFingerprint, res2.Parsed.FailureFingerprint)
	}
}

func TestHardTimeoutIsIncompleteTimeoutHardWithStackDump(t *testing.T) {
	r := New(Options{QuitGracePeriod: 3 * time.Second, SampleInterval: 25 * time.Millisecond})
	base, count := int64(1), int64(3)
	req := baseRequest(t, domain.SeedModeLoop, helperArgv("seed-check", "-seed", "{{.Seed}}"))
	req.SeedBase, req.SeedCount = &base, &count
	req.Experiment.Spec.Command.Env["SLEEP_ON_SEED"] = "1"
	req.Experiment.Spec.Resources.TimeoutSec = 1

	res, err := r.Execute(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != domain.RunIncomplete {
		t.Fatalf("status = %q, want incomplete", res.Status)
	}
	if res.Parsed.FailureClass != domain.ClassTimeoutHard || res.Parsed.FailureFingerprint == "" {
		t.Fatalf("class/fingerprint = %q/%q", res.Parsed.FailureClass, res.Parsed.FailureFingerprint)
	}
	if len(res.Parsed.FailedSeeds) != 1 || res.Parsed.FailedSeeds[0].Seed != 1 {
		t.Fatalf("failed seeds = %+v, want the hung seed 1", res.Parsed.FailedSeeds)
	}
	// SIGQUIT made the Go helper dump its goroutines before it was killed.
	stderr, _ := os.ReadFile(filepath.Join(req.ArtifactDir, "stderr.log"))
	if !strings.Contains(string(stderr), "SIGQUIT") || !strings.Contains(string(stderr), "goroutine") {
		t.Fatalf("expected a SIGQUIT stack dump in stderr.log, got %q", stderr)
	}
}

func TestExitStatusTwoIsInfraSetup(t *testing.T) {
	r := New(Options{})
	req := baseRequest(t, domain.SeedModeNone, helperArgv("exit-with", "2"))
	res, err := r.Execute(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != domain.RunInfraError || res.Parsed.FailureClass != domain.InfraClass("setup") {
		t.Fatalf("status/class = %q/%q, want infra_error/infra/setup", res.Status, res.Parsed.FailureClass)
	}
	req = baseRequest(t, domain.SeedModeNone, helperArgv("exit-with", "1"))
	res, _ = r.Execute(context.Background(), req)
	if res.Status != domain.RunFailed || res.Parsed.FailureClass != domain.ClassTest {
		t.Fatalf("exit 1 status/class = %q/%q, want failed/test", res.Status, res.Parsed.FailureClass)
	}
}

func TestExecuteAppliesAssertionsSwitchAndRecordsIt(t *testing.T) {
	cases := []struct {
		name     string
		argv     []string
		spec     *domain.AssertionsSpec
		wantOut  []string
		wantArgv []string // suffix expected in manifest argv
		wantMode domain.AssertionMode
		wantOn   *bool
	}{
		{
			name:     "env overrides command.env",
			argv:     helperArgv("echo-assert"),
			spec:     &domain.AssertionsSpec{Mode: domain.AssertionModeEnv, Env: &domain.AssertionEnvSpec{On: map[string]string{"MY_ASSERT": "1"}, Off: map[string]string{"MY_ASSERT": "0"}}},
			wantOut:  []string{"ASSERT_ENV=1"},
			wantMode: domain.AssertionModeEnv, wantOn: boolPtr(true),
		},
		{
			name:     "flag appended",
			argv:     helperArgv("echo-assert", "x"),
			spec:     &domain.AssertionsSpec{Mode: domain.AssertionModeFlag, Flag: &domain.AssertionFlagSpec{On: []string{"-test.count=1"}, Off: []string{"-test.count=2"}}},
			wantOut:  []string{"ARGS=x"},
			wantArgv: []string{"-test.count=1", "--", "echo-assert", "x"}, // before the -- separator
			wantMode: domain.AssertionModeFlag, wantOn: boolPtr(true),
		},
		{
			name:     "none is off and untouched",
			argv:     helperArgv("echo-assert", "x"),
			spec:     &domain.AssertionsSpec{Mode: domain.AssertionModeNone},
			wantOut:  []string{"ARGS=x", "ASSERT_ENV=\n"},
			wantMode: domain.AssertionModeNone, wantOn: boolPtr(false),
		},
		{
			name:    "undeclared is unknown",
			argv:    helperArgv("echo-assert"),
			wantOut: []string{"ASSERT_ENV="},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := baseRequest(t, domain.SeedModeNone, tc.argv)
			req.Experiment.Spec.Command.Env["MY_ASSERT"] = "0"
			if tc.spec != nil {
				req.Experiment.Spec.Interface = &domain.InterfaceSpec{Version: 1, Capabilities: []domain.Capability{domain.CapRun, domain.CapAssertions}, Assertions: tc.spec}
			}
			if tc.spec != nil && tc.spec.Mode == domain.AssertionModeNone {
				delete(req.Experiment.Spec.Command.Env, "MY_ASSERT")
			}
			if _, err := New(Options{}).Execute(context.Background(), req); err != nil {
				t.Fatal(err)
			}
			out, _ := os.ReadFile(filepath.Join(req.ArtifactDir, "stdout.log"))
			for _, want := range tc.wantOut {
				if tc.name == "undeclared is unknown" {
					want = "ASSERT_ENV=0"
				}
				if !strings.Contains(string(out), want) {
					t.Errorf("stdout missing %q:\n%s", want, out)
				}
			}
			m, r := readArtifactManifest(t, req.ArtifactDir), readArtifactResult(t, req.ArtifactDir)
			for _, st := range []struct {
				mode domain.AssertionMode
				on   *bool
			}{{m.AssertionsMode, m.AssertionsOn}, {r.AssertionsMode, r.AssertionsOn}} {
				if st.mode != tc.wantMode || (st.on == nil) != (tc.wantOn == nil) || (st.on != nil && *st.on != *tc.wantOn) {
					t.Errorf("recorded %q %v, want %q %v", st.mode, st.on, tc.wantMode, tc.wantOn)
				}
			}
			if len(tc.wantArgv) > 0 && !slices.Equal(m.Argv[len(m.Argv)-len(tc.wantArgv):], tc.wantArgv) {
				t.Errorf("manifest argv = %v, want suffix %v", m.Argv, tc.wantArgv)
			}
		})
	}
}

func TestExecuteRefusesAssertionsSwitchTheArgvContradicts(t *testing.T) {
	req := baseRequest(t, domain.SeedModeNone, helperArgv("echo-assert", "-noassert"))
	req.Experiment.Spec.Interface = &domain.InterfaceSpec{Version: 1, Capabilities: []domain.Capability{domain.CapRun, domain.CapAssertions},
		Assertions: &domain.AssertionsSpec{Mode: domain.AssertionModeFlag, Flag: &domain.AssertionFlagSpec{On: []string{"-assert"}, Off: []string{"-noassert"}}}}
	if _, err := New(Options{}).Execute(context.Background(), req); err == nil || !strings.Contains(err.Error(), "-noassert") {
		t.Fatalf("want refusal naming -noassert, got %v", err)
	}
}

func boolPtr(b bool) *bool { return &b }
