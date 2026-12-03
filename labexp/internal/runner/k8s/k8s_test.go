package k8s

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/runner"
)

type kubectlCall struct {
	args         []string
	stdin        []byte
	ctxErrAtCall error
	hasDeadline  bool
}

type fakeKubectl struct {
	mu      sync.Mutex
	calls   []kubectlCall
	handler func(ctx context.Context, stdin []byte, args []string) ([]byte, []byte, error)
}

func (f *fakeKubectl) Run(ctx context.Context, stdin []byte, args ...string) ([]byte, []byte, error) {
	_, hasDeadline := ctx.Deadline()
	call := kubectlCall{
		args:         slices.Clone(args),
		stdin:        slices.Clone(stdin),
		ctxErrAtCall: ctx.Err(),
		hasDeadline:  hasDeadline,
	}
	f.mu.Lock()
	f.calls = append(f.calls, call)
	h := f.handler
	f.mu.Unlock()
	if h == nil {
		return nil, nil, errors.New("unexpected kubectl call")
	}
	return h(ctx, stdin, args)
}

func (f *fakeKubectl) snapshotCalls() []kubectlCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]kubectlCall, len(f.calls))
	copy(out, f.calls)
	return out
}

func baseK8sRequest(t *testing.T, seedMode domain.SeedMode) runner.Request {
	t.Helper()
	req := runner.Request{
		RunID: 42,
		Repo: domain.Repo{
			ID:   1,
			Slug: domain.MustSlug("object-store"),
		},
		Experiment: domain.Experiment{
			ID:       10,
			RepoID:   1,
			RepoSlug: domain.MustSlug("object-store"),
			Slug:     domain.MustSlug("dst-e1-put-get"),
			Kind:     domain.KindDST,
			Backend:  domain.BackendK8s,
			SeedMode: seedMode,
			Spec: domain.ExperimentSpec{
				Command: domain.CommandSpec{
					Image:  "ghcr.io/nickstrad/object-store-test@sha256:abcdef0123456789",
					Argv:   []string{"/usr/local/bin/dst-runner", "-mode=e1"},
					Env:    map[string]string{"GOMAXPROCS": "1"},
					Parser: domain.ParserExitCode,
				},
				Resources: domain.ResourceSpec{
					EstCPUMillis: 1000,
					EstMemoryMB:  512,
					MaxMemoryMB:  1024,
					TimeoutSec:   300,
				},
			},
			Enabled:    true,
			Priority:   50,
			SeedCursor: 1,
		},
		ArtifactDir: filepath.Join(t.TempDir(), "run-42"),
	}
	switch seedMode {
	case domain.SeedModeRange:
		base, count := int64(1), int64(10)
		req.SeedBase = &base
		req.SeedCount = &count
		req.Experiment.Spec.Command.Env["DST_SEED_BASE"] = "{{.SeedBase}}"
		req.Experiment.Spec.Command.Env["DST_SEEDS"] = "{{.SeedCount}}"
	case domain.SeedModeLoop:
		base, count := int64(10), int64(3)
		req.SeedBase = &base
		req.SeedCount = &count
		req.Experiment.Spec.Command.Argv = []string{"/usr/local/bin/objsim", "-seed", "{{.Seed}}"}
	case domain.SeedModeDuration:
		req.Duration = 2 * time.Minute
		req.Experiment.Spec.Command.Argv = []string{"/usr/local/bin/fuzz", "-fuzztime={{.Duration}}"}
	}
	return req
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return b
}

func TestHappyPathJobCompletion(t *testing.T) {
	t.Parallel()

	req := baseK8sRequest(t, domain.SeedModeRange)
	var logMirror bytes.Buffer
	req.LogStream = &logMirror

	var appliedManifest JobManifest
	pollCount := 0
	fk := &fakeKubectl{
		handler: func(ctx context.Context, stdin []byte, args []string) ([]byte, []byte, error) {
			switch args[0] {
			case "create":
				if err := json.Unmarshal(stdin, &appliedManifest); err != nil {
					return nil, nil, fmt.Errorf("invalid applied job JSON: %w", err)
				}
				return []byte("job.batch/" + appliedManifest.Metadata.Name + " configured\n"), nil, nil
			case "get":
				if args[1] == "job" {
					pollCount++
					if pollCount == 1 {
						return mustJSON(t, k8sJob{
							Metadata: k8sMeta{Name: args[2], Namespace: DefaultNamespace},
							Status:   k8sJobStatus{Active: 1},
						}), nil, nil
					}
					return mustJSON(t, k8sJob{
						Metadata: k8sMeta{Name: args[2], Namespace: DefaultNamespace},
						Status: k8sJobStatus{
							Succeeded: 1,
							Conditions: []k8sJobCondition{
								{Type: "Complete", Status: "True", Reason: "Completed"},
							},
						},
					}), nil, nil
				}
				if args[1] == "pods" {
					pod := k8sPod{
						Metadata: k8sMeta{Name: appliedManifest.Metadata.Name + "-abc12", CreationTimestamp: "2026-12-03T15:00:00Z"},
						Status: k8sPodStatus{
							Phase: "Succeeded",
							ContainerStatuses: []k8sContainerStatus{
								{
									Name: ContainerName,
									State: k8sContainerState{
										Terminated: &k8sContainerStateTerminated{
											ExitCode: 0,
											Reason:   "Completed",
										},
									},
								},
							},
						},
					}
					if pollCount == 1 {
						pod.Status.Phase = "Running"
						pod.Status.ContainerStatuses[0].State.Terminated = nil
					}
					return mustJSON(t, k8sPodList{Items: []k8sPod{pod}}), nil, nil
				}
			case "logs":
				return []byte("seed=1..10 ok\n"), nil, nil
			}
			return nil, nil, fmt.Errorf("unexpected args: %v", args)
		},
	}

	parserCalled := false
	customParser := func(kind domain.ParserKind, stdout, stderr []byte, exitCode int, summaryPath string) (domain.ParseResult, error) {
		parserCalled = true
		if exitCode != 0 {
			t.Errorf("expected exitCode 0, got %d", exitCode)
		}
		if !strings.Contains(string(stdout), "seed=1..10 ok") {
			t.Errorf("unexpected stdout to parser: %q", string(stdout))
		}
		return domain.ParseResult{
			SeedsPassed: 10,
			Metrics:     map[string]float64{"ops_per_sec": 1234.5},
		}, nil
	}

	r := New(Options{
		Namespace:    DefaultNamespace,
		ResultsPVC:   "labexp-results",
		PollInterval: time.Millisecond,
		Parser:       customParser,
		Kubectl:      fk,
	})
	if r.Backend() != domain.BackendK8s {
		t.Fatalf("Backend() = %q, want %q", r.Backend(), domain.BackendK8s)
	}

	res, err := r.Execute(context.Background(), req)
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if !parserCalled {
		t.Fatal("expected injected OutputParser to be called")
	}
	if res.Status != domain.RunPassed {
		t.Fatalf("Status = %q, want %q", res.Status, domain.RunPassed)
	}
	if res.ExitCode == nil || *res.ExitCode != 0 {
		t.Fatalf("ExitCode = %v, want 0", res.ExitCode)
	}
	if res.Parsed.SeedsPassed != 10 || res.Parsed.SeedsFailed != 0 {
		t.Fatalf("Parsed = %+v, want 10 passed / 0 failed", res.Parsed)
	}
	if !strings.HasSuffix(res.Resource.K8sPodName, "-abc12") {
		t.Fatalf("K8sPodName = %q, want suffix -abc12", res.Resource.K8sPodName)
	}
	if res.Resource.K8sTerminationReason != "Completed" {
		t.Fatalf("K8sTerminationReason = %q, want Completed", res.Resource.K8sTerminationReason)
	}
	if res.Resource.OOMKilled {
		t.Fatal("OOMKilled = true, want false")
	}
	if !strings.Contains(logMirror.String(), "seed=1..10 ok") {
		t.Fatalf("LogStream = %q, expected container logs", logMirror.String())
	}

	// Verify applied Job manifest details.
	if appliedManifest.Spec.BackoffLimit == nil || *appliedManifest.Spec.BackoffLimit != 0 {
		t.Fatalf("backoffLimit = %v, want 0", appliedManifest.Spec.BackoffLimit)
	}
	if len(appliedManifest.Spec.Template.Spec.Volumes) != 1 ||
		appliedManifest.Spec.Template.Spec.Volumes[0].PersistentVolumeClaim.ClaimName != "labexp-results" {
		t.Fatalf("expected labexp-results PVC volume, got %+v", appliedManifest.Spec.Template.Spec.Volumes)
	}

	// Verify atomic evidence files: manifest.json, stdout.log, result.json.
	manifestRaw, err := os.ReadFile(filepath.Join(req.ArtifactDir, "manifest.json"))
	if err != nil {
		t.Fatalf("read manifest.json: %v", err)
	}
	var artManifest runner.ArtifactManifest
	if err := json.Unmarshal(manifestRaw, &artManifest); err != nil {
		t.Fatalf("decode manifest.json: %v", err)
	}
	if artManifest.RunID != req.RunID || artManifest.Backend != domain.BackendK8s {
		t.Fatalf("unexpected manifest.json: %+v", artManifest)
	}

	stdoutRaw, err := os.ReadFile(filepath.Join(req.ArtifactDir, "stdout.log"))
	if err != nil {
		t.Fatalf("read stdout.log: %v", err)
	}
	if string(stdoutRaw) != "seed=1..10 ok\n" {
		t.Fatalf("stdout.log = %q", string(stdoutRaw))
	}

	resultRaw, err := os.ReadFile(filepath.Join(req.ArtifactDir, "result.json"))
	if err != nil {
		t.Fatalf("read result.json: %v", err)
	}
	var artResult runner.ArtifactResult
	if err := json.Unmarshal(resultRaw, &artResult); err != nil {
		t.Fatalf("decode result.json: %v", err)
	}
	if artResult.Status != domain.RunPassed || artResult.SeedsPassed != 10 {
		t.Fatalf("unexpected result.json: %+v", artResult)
	}
}

func TestFunctionalFailureExitCode1PreservesReplay(t *testing.T) {
	t.Parallel()

	req := baseK8sRequest(t, domain.SeedModeRange)
	const replayLine = "DST_SEED_BASE=7 DST_SEEDS=1 /usr/local/bin/dst-runner -mode=e1"

	fk := &fakeKubectl{
		handler: func(ctx context.Context, stdin []byte, args []string) ([]byte, []byte, error) {
			switch args[0] {
			case "create":
				return []byte("configured\n"), nil, nil
			case "get":
				if args[1] == "job" {
					return mustJSON(t, k8sJob{
						Metadata: k8sMeta{Name: args[2], Namespace: DefaultNamespace},
						Status: k8sJobStatus{
							Failed: 1,
							Conditions: []k8sJobCondition{
								{Type: "Failed", Status: "True", Reason: "BackoffLimitExceeded"},
							},
						},
					}), nil, nil
				}
				if args[1] == "pods" {
					return mustJSON(t, k8sPodList{
						Items: []k8sPod{{
							Metadata: k8sMeta{Name: "job-pod-fail1"},
							Status: k8sPodStatus{
								Phase: "Failed",
								ContainerStatuses: []k8sContainerStatus{{
									Name: ContainerName,
									State: k8sContainerState{
										Terminated: &k8sContainerStateTerminated{
											ExitCode: 1,
											Reason:   "Error",
										},
									},
								}},
							},
						}},
					}), nil, nil
				}
			case "logs":
				return []byte("FAIL seed=7 invariant violated\nREPLAY: " + replayLine + "\n"), nil, nil
			}
			return nil, nil, fmt.Errorf("unexpected args: %v", args)
		},
	}

	r := New(Options{
		PollInterval: time.Millisecond,
		Kubectl:      fk,
	})
	res, err := r.Execute(context.Background(), req)
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if res.Status != domain.RunFailed {
		t.Fatalf("Status = %q, want %q", res.Status, domain.RunFailed)
	}
	if res.ExitCode == nil || *res.ExitCode != 1 {
		t.Fatalf("ExitCode = %v, want 1", res.ExitCode)
	}
	if res.Parsed.ReplayCmd != replayLine {
		t.Fatalf("ReplayCmd = %q, want %q", res.Parsed.ReplayCmd, replayLine)
	}
	if res.Resource.OOMKilled {
		t.Fatal("OOMKilled = true, want false")
	}

	// Verify result.json also preserves replay command.
	raw, err := os.ReadFile(filepath.Join(req.ArtifactDir, "result.json"))
	if err != nil {
		t.Fatalf("read result.json: %v", err)
	}
	var art runner.ArtifactResult
	if err := json.Unmarshal(raw, &art); err != nil {
		t.Fatalf("decode result.json: %v", err)
	}
	if art.Status != domain.RunFailed || art.ReplayCmd != replayLine {
		t.Fatalf("result.json mismatch: %+v", art)
	}
}

func TestOOMKilledPodTermination(t *testing.T) {
	t.Parallel()

	req := baseK8sRequest(t, domain.SeedModeNone)
	fk := &fakeKubectl{
		handler: func(ctx context.Context, stdin []byte, args []string) ([]byte, []byte, error) {
			switch args[0] {
			case "create":
				return []byte("configured\n"), nil, nil
			case "get":
				if args[1] == "job" {
					return mustJSON(t, k8sJob{
						Metadata: k8sMeta{Name: args[2], Namespace: DefaultNamespace},
						Status: k8sJobStatus{
							Failed: 1,
							Conditions: []k8sJobCondition{
								{Type: "Failed", Status: "True", Reason: "BackoffLimitExceeded"},
							},
						},
					}), nil, nil
				}
				if args[1] == "pods" {
					return mustJSON(t, k8sPodList{
						Items: []k8sPod{{
							Metadata: k8sMeta{Name: "job-pod-oom1"},
							Status: k8sPodStatus{
								Phase: "Failed",
								ContainerStatuses: []k8sContainerStatus{{
									Name: ContainerName,
									State: k8sContainerState{
										Terminated: &k8sContainerStateTerminated{
											ExitCode: 137,
											Reason:   "OOMKilled",
											Message:  "Container exceeded memory limit",
										},
									},
								}},
							},
						}},
					}), nil, nil
				}
			case "logs":
				return []byte("allocating huge buffer...\n"), nil, nil
			}
			return nil, nil, fmt.Errorf("unexpected args: %v", args)
		},
	}

	r := New(Options{
		PollInterval: time.Millisecond,
		Kubectl:      fk,
	})
	res, err := r.Execute(context.Background(), req)
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if res.Status != domain.RunInfraError {
		t.Fatalf("Status = %q, want %q", res.Status, domain.RunInfraError)
	}
	if !res.Resource.OOMKilled {
		t.Fatal("Resource.OOMKilled = false, want true")
	}
	if res.Resource.K8sTerminationReason != "OOMKilled" {
		t.Fatalf("K8sTerminationReason = %q, want OOMKilled", res.Resource.K8sTerminationReason)
	}
	if res.ExitCode == nil || *res.ExitCode != 137 {
		t.Fatalf("ExitCode = %v, want 137", res.ExitCode)
	}
	if res.Parsed.FailureFingerprint != "oom_killed" {
		t.Fatalf("FailureFingerprint = %q, want oom_killed", res.Parsed.FailureFingerprint)
	}
}

func TestImagePullBackOffFastFail(t *testing.T) {
	t.Parallel()

	for _, reason := range []string{"ImagePullBackOff", "ErrImagePull", "InvalidImageName"} {
		t.Run(reason, func(t *testing.T) {
			t.Parallel()
			req := baseK8sRequest(t, domain.SeedModeNone)
			var appliedName string
			fk := &fakeKubectl{
				handler: func(ctx context.Context, stdin []byte, args []string) ([]byte, []byte, error) {
					switch args[0] {
					case "create":
						var m JobManifest
						_ = json.Unmarshal(stdin, &m)
						appliedName = m.Metadata.Name
						return []byte("configured\n"), nil, nil
					case "get":
						if args[1] == "job" {
							// Job is still active (would otherwise hang until activeDeadlineSeconds).
							return mustJSON(t, k8sJob{
								Metadata: k8sMeta{Name: args[2], Namespace: DefaultNamespace},
								Status:   k8sJobStatus{Active: 1},
							}), nil, nil
						}
						if args[1] == "pods" {
							return mustJSON(t, k8sPodList{
								Items: []k8sPod{{
									Metadata: k8sMeta{Name: appliedName + "-pull0"},
									Status: k8sPodStatus{
										Phase: "Pending",
										ContainerStatuses: []k8sContainerStatus{{
											Name: ContainerName,
											State: k8sContainerState{
												Waiting: &k8sContainerStateWaiting{
													Reason:  reason,
													Message: "failed to pull image",
												},
											},
										}},
									},
								}},
							}), nil, nil
						}
					case "delete":
						return []byte("job.batch deleted\n"), nil, nil
					}
					return nil, nil, fmt.Errorf("unexpected args: %v", args)
				},
			}

			r := New(Options{
				PollInterval: time.Millisecond,
				Kubectl:      fk,
			})
			res, err := r.Execute(context.Background(), req)
			if err != nil {
				t.Fatalf("Execute() error = %v", err)
			}
			if res.Status != domain.RunInfraError {
				t.Fatalf("Status = %q, want %q", res.Status, domain.RunInfraError)
			}
			if res.Resource.K8sTerminationReason != reason {
				t.Fatalf("K8sTerminationReason = %q, want %q", res.Resource.K8sTerminationReason, reason)
			}
			if res.Resource.K8sPodName != appliedName+"-pull0" {
				t.Fatalf("K8sPodName = %q, want %q", res.Resource.K8sPodName, appliedName+"-pull0")
			}

			// Verify stuck Job was cleaned up and PVC was never touched.
			var sawDeleteJob bool
			for _, c := range fk.snapshotCalls() {
				if len(c.args) >= 3 && c.args[0] == "delete" {
					if c.args[1] == "pvc" || c.args[1] == "persistentvolumeclaim" {
						t.Fatalf("runner must never delete PVC: %v", c.args)
					}
					if c.args[1] == "job" && c.args[2] == appliedName {
						sawDeleteJob = true
					}
				}
			}
			if !sawDeleteJob {
				t.Fatal("expected fast-fail to delete stuck Job")
			}
		})
	}
}

func TestDeadlineExceeded(t *testing.T) {
	t.Parallel()

	t.Run("cluster_deadline_condition", func(t *testing.T) {
		t.Parallel()
		req := baseK8sRequest(t, domain.SeedModeDuration)
		fk := &fakeKubectl{
			handler: func(ctx context.Context, stdin []byte, args []string) ([]byte, []byte, error) {
				switch args[0] {
				case "create":
					return []byte("configured\n"), nil, nil
				case "get":
					if args[1] == "job" {
						return mustJSON(t, k8sJob{
							Metadata: k8sMeta{Name: args[2], Namespace: DefaultNamespace},
							Status: k8sJobStatus{
								Failed: 1,
								Conditions: []k8sJobCondition{
									{
										Type:    "Failed",
										Status:  "True",
										Reason:  "DeadlineExceeded",
										Message: "Job was active longer than specified deadline",
									},
								},
							},
						}), nil, nil
					}
					if args[1] == "pods" {
						return mustJSON(t, k8sPodList{
							Items: []k8sPod{{
								Metadata: k8sMeta{Name: "job-pod-dl1"},
								Status:   k8sPodStatus{Phase: "Failed"},
							}},
						}), nil, nil
					}
				case "logs":
					return []byte("partial progress before deadline\n"), nil, nil
				}
				return nil, nil, fmt.Errorf("unexpected args: %v", args)
			},
		}

		r := New(Options{
			PollInterval: time.Millisecond,
			Kubectl:      fk,
		})
		res, err := r.Execute(context.Background(), req)
		if err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if res.Status != domain.RunIncomplete {
			t.Fatalf("Status = %q, want %q", res.Status, domain.RunIncomplete)
		}
		if res.Resource.K8sTerminationReason != "DeadlineExceeded" {
			t.Fatalf("K8sTerminationReason = %q, want DeadlineExceeded", res.Resource.K8sTerminationReason)
		}
	})

	t.Run("client_context_deadline", func(t *testing.T) {
		t.Parallel()
		req := baseK8sRequest(t, domain.SeedModeDuration)
		fk := &fakeKubectl{
			handler: func(ctx context.Context, stdin []byte, args []string) ([]byte, []byte, error) {
				switch args[0] {
				case "create":
					return []byte("configured\n"), nil, nil
				case "get":
					if args[1] == "job" {
						return mustJSON(t, k8sJob{
							Metadata: k8sMeta{Name: args[2], Namespace: DefaultNamespace},
							Status:   k8sJobStatus{Active: 1},
						}), nil, nil
					}
					if args[1] == "pods" {
						return mustJSON(t, k8sPodList{}), nil, nil
					}
				case "delete":
					return []byte("deleted\n"), nil, nil
				}
				return nil, nil, fmt.Errorf("unexpected args: %v", args)
			},
		}

		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
		defer cancel()

		r := New(Options{
			PollInterval:   5 * time.Millisecond,
			CleanupTimeout: 5 * time.Second,
			Kubectl:        fk,
		})
		res, err := r.Execute(ctx, req)
		if err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if res.Status != domain.RunIncomplete {
			t.Fatalf("Status = %q, want %q", res.Status, domain.RunIncomplete)
		}
		if res.Resource.K8sTerminationReason != "DeadlineExceeded" {
			t.Fatalf("K8sTerminationReason = %q, want DeadlineExceeded", res.Resource.K8sTerminationReason)
		}
	})
}

func TestJobObservationFailureDeletesSubmittedJob(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		reason string
		stdout []byte
		err    error
	}{
		{reason: "PollError", err: errors.New("API temporarily unavailable")},
		{reason: "DecodeError", stdout: []byte("incomplete response")},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			var submitted string
			deleted := 0
			kubectl := &fakeKubectl{handler: func(ctx context.Context, stdin []byte, args []string) ([]byte, []byte, error) {
				switch args[0] {
				case "create":
					var manifest JobManifest
					if err := json.Unmarshal(stdin, &manifest); err != nil {
						t.Fatal(err)
					}
					submitted = manifest.Metadata.Name
				case "get":
					return tc.stdout, nil, tc.err
				case "delete":
					if args[1] != "job" || args[2] != submitted {
						t.Fatalf("delete %v did not target submitted Job %q", args, submitted)
					}
					deleted++
				default:
					t.Fatalf("unexpected kubectl call %v", args)
				}
				return nil, nil, nil
			}}
			r := New(Options{Kubectl: kubectl, PollInterval: time.Millisecond})
			res, err := r.Execute(context.Background(), baseK8sRequest(t, domain.SeedModeNone))
			if err != nil || res.Status != domain.RunInfraError || res.Resource.K8sTerminationReason != tc.reason {
				t.Fatalf("Execute returned status=%s reason=%s err=%v", res.Status, res.Resource.K8sTerminationReason, err)
			}
			if deleted != 1 {
				t.Fatalf("deleted %d Jobs, want 1", deleted)
			}
		})
	}
}

func TestContextCancellationCleanupDeletesOnlyOwnedJob(t *testing.T) {
	t.Parallel()

	req := baseK8sRequest(t, domain.SeedModeNone)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var appliedJobName string
	pollSeen := 0
	fk := &fakeKubectl{
		handler: func(callCtx context.Context, stdin []byte, args []string) ([]byte, []byte, error) {
			switch args[0] {
			case "create":
				var m JobManifest
				if err := json.Unmarshal(stdin, &m); err != nil {
					return nil, nil, err
				}
				appliedJobName = m.Metadata.Name
				return []byte("configured\n"), nil, nil
			case "get":
				if args[1] == "job" {
					pollSeen++
					if pollSeen >= 2 {
						cancel()
					}
					return mustJSON(t, k8sJob{
						Metadata: k8sMeta{Name: args[2], Namespace: DefaultNamespace},
						Status:   k8sJobStatus{Active: 1},
					}), nil, nil
				}
				if args[1] == "pods" {
					return mustJSON(t, k8sPodList{
						Items: []k8sPod{{
							Metadata: k8sMeta{Name: appliedJobName + "-run1"},
							Status:   k8sPodStatus{Phase: "Running"},
						}},
					}), nil, nil
				}
			case "delete":
				// Cleanup MUST use a fresh, non-canceled bounded context!
				if callCtx.Err() != nil {
					t.Errorf("cleanup kubectl call received canceled context: %v", callCtx.Err())
				}
				if dl, ok := callCtx.Deadline(); !ok || time.Until(dl) > 20*time.Second {
					t.Errorf("cleanup context must have bounded deadline (<=15s), ok=%v", ok)
				}
				return []byte("job.batch \"" + args[2] + "\" deleted\n"), nil, nil
			}
			return nil, nil, fmt.Errorf("unexpected args: %v", args)
		},
	}

	r := New(Options{
		Namespace:      "lab-experiments",
		ResultsPVC:     "labexp-results",
		PollInterval:   time.Millisecond,
		CleanupTimeout: 15 * time.Second,
		Kubectl:        fk,
	})
	res, err := r.Execute(ctx, req)
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if res.Status != domain.RunCanceled {
		t.Fatalf("Status = %q, want %q", res.Status, domain.RunCanceled)
	}

	var deleteCalls []kubectlCall
	for _, c := range fk.snapshotCalls() {
		if len(c.args) > 0 && c.args[0] == "delete" {
			deleteCalls = append(deleteCalls, c)
		}
	}
	if len(deleteCalls) != 1 {
		t.Fatalf("expected exactly 1 delete call, got %d (%+v)", len(deleteCalls), deleteCalls)
	}
	wantDeleteArgs := []string{
		"delete", "job", appliedJobName,
		"-n", "lab-experiments",
		"--cascade=background",
		"--ignore-not-found",
	}
	if !slices.Equal(deleteCalls[0].args, wantDeleteArgs) {
		t.Fatalf("delete args = %v, want %v", deleteCalls[0].args, wantDeleteArgs)
	}
	if deleteCalls[0].ctxErrAtCall != nil {
		t.Fatalf("delete call saw canceled context: %v", deleteCalls[0].ctxErrAtCall)
	}
	if !deleteCalls[0].hasDeadline {
		t.Fatal("delete call missing finite deadline")
	}

	// Verify result.json persisted status=canceled.
	raw, err := os.ReadFile(filepath.Join(req.ArtifactDir, "result.json"))
	if err != nil {
		t.Fatalf("read result.json: %v", err)
	}
	var art runner.ArtifactResult
	if err := json.Unmarshal(raw, &art); err != nil {
		t.Fatalf("decode result.json: %v", err)
	}
	if art.Status != domain.RunCanceled {
		t.Fatalf("result.json status = %q, want canceled", art.Status)
	}
}

func TestLoopModeExecutesSequentialSeedJobs(t *testing.T) {
	t.Parallel()

	req := baseK8sRequest(t, domain.SeedModeLoop) // seeds 10, 11, 12
	var seenJobs []string
	var seenSeeds []string

	fk := &fakeKubectl{
		handler: func(ctx context.Context, stdin []byte, args []string) ([]byte, []byte, error) {
			switch args[0] {
			case "create":
				var m JobManifest
				if err := json.Unmarshal(stdin, &m); err != nil {
					return nil, nil, err
				}
				seenJobs = append(seenJobs, m.Metadata.Name)
				c := m.Spec.Template.Spec.Containers[0]
				if len(c.Args) == 2 && c.Args[0] == "-seed" {
					seenSeeds = append(seenSeeds, c.Args[1])
				}
				return []byte("configured\n"), nil, nil
			case "get":
				if args[1] == "job" {
					return mustJSON(t, k8sJob{
						Metadata: k8sMeta{Name: args[2], Namespace: DefaultNamespace},
						Status: k8sJobStatus{
							Succeeded: 1,
							Conditions: []k8sJobCondition{
								{Type: "Complete", Status: "True", Reason: "Completed"},
							},
						},
					}), nil, nil
				}
				if args[1] == "pods" {
					return mustJSON(t, k8sPodList{
						Items: []k8sPod{{
							Metadata: k8sMeta{Name: "pod-" + args[len(args)-3]},
							Status: k8sPodStatus{
								Phase: "Succeeded",
								ContainerStatuses: []k8sContainerStatus{{
									Name: ContainerName,
									State: k8sContainerState{
										Terminated: &k8sContainerStateTerminated{ExitCode: 0, Reason: "Completed"},
									},
								}},
							},
						}},
					}), nil, nil
				}
			case "logs":
				return []byte("ok\n"), nil, nil
			}
			return nil, nil, fmt.Errorf("unexpected args: %v", args)
		},
	}

	r := New(Options{
		PollInterval: time.Millisecond,
		Kubectl:      fk,
	})
	res, err := r.Execute(context.Background(), req)
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if res.Status != domain.RunPassed {
		t.Fatalf("Status = %q, want passed", res.Status)
	}
	if res.Parsed.SeedsPassed != 3 || res.Parsed.SeedsFailed != 0 {
		t.Fatalf("Parsed = %+v, want 3 passed / 0 failed", res.Parsed)
	}
	if !slices.Equal(seenSeeds, []string{"10", "11", "12"}) {
		t.Fatalf("seenSeeds = %v, want [10 11 12]", seenSeeds)
	}
	// All 3 job names must be distinct and valid DNS-1123 labels.
	unique := make(map[string]struct{}, len(seenJobs))
	for _, jn := range seenJobs {
		if !IsValidDNS1123Label(jn) {
			t.Fatalf("invalid DNS-1123 job name %q", jn)
		}
		unique[jn] = struct{}{}
	}
	if len(unique) != 3 {
		t.Fatalf("expected 3 unique job names, got %v", seenJobs)
	}
}

func TestRequestValidationAndResolveKubectlCommand(t *testing.T) {
	t.Parallel()

	r := New(Options{})
	req := baseK8sRequest(t, domain.SeedModeNone)
	req.Experiment.Backend = domain.BackendLocal
	if _, err := r.Execute(context.Background(), req); !errors.Is(err, runner.ErrBackendMismatch) {
		t.Fatalf("expected ErrBackendMismatch, got %v", err)
	}

	rBadNS := New(Options{Namespace: "INVALID_NS"})
	reqValid := baseK8sRequest(t, domain.SeedModeNone)
	if _, err := rBadNS.Execute(context.Background(), reqValid); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("expected domain.ErrInvalid for bad namespace, got %v", err)
	}

	cases := []struct {
		in         string
		wantBin    string
		wantPrefix []string
	}{
		{"", "k3s", []string{"kubectl"}},
		{"k3s", "k3s", []string{"kubectl"}},
		{"k3s kubectl", "k3s", []string{"kubectl"}},
		{"/usr/local/bin/k3s", "/usr/local/bin/k3s", []string{"kubectl"}},
		{"/usr/bin/kubectl", "/usr/bin/kubectl", nil},
		{"kubectl", "kubectl", nil},
	}
	for _, tc := range cases {
		bin, prefix := resolveKubectlCommand(tc.in)
		if bin != tc.wantBin || !slices.Equal(prefix, tc.wantPrefix) {
			t.Errorf("resolveKubectlCommand(%q) = (%q, %v), want (%q, %v)",
				tc.in, bin, prefix, tc.wantBin, tc.wantPrefix)
		}
	}
}

func TestExecKubectlEnvAndStdinWithoutShell(t *testing.T) {
	t.Parallel()

	// Use `env` (or our test binary via -test.run helper) to verify ExecKubectl
	// sets K3S_CONFIG_FILE=/dev/null and KUBECONFIG cleanly without shell.
	ek := &ExecKubectl{
		Bin:            "env",
		Kubeconfig:     "/tmp/custom-kubeconfig.yaml",
		CommandTimeout: 5 * time.Second,
		MaxOutputBytes: 1 << 20,
	}
	// Passing "--" to `env` prints environment variables directly.
	stdout, _, err := ek.Run(context.Background(), nil, "--")
	if err != nil {
		t.Fatalf("ExecKubectl.Run(env) error = %v", err)
	}
	out := string(stdout)
	if !strings.Contains(out, "K3S_CONFIG_FILE=/dev/null") {
		t.Errorf("expected K3S_CONFIG_FILE=/dev/null in env output")
	}
	if !strings.Contains(out, "KUBECONFIG=/tmp/custom-kubeconfig.yaml") {
		t.Errorf("expected KUBECONFIG=/tmp/custom-kubeconfig.yaml in env output")
	}
}
