package scenario

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/runner"
)

type fakeBackend struct {
	session *fakeSession
	openErr error
}

func (b fakeBackend) Open(ctx context.Context, scope Scope) (Session, error) {
	b.session.record("open")
	b.session.scope = scope
	return b.session, b.openErr
}

type fakeSession struct {
	calls        []string
	scope        Scope
	setup        domain.ScenarioSetup
	drivers      []domain.ScenarioDriver
	readyTimeout time.Duration
	startErr     error
	finishErr    error
	stopErr      error
	exit         int
	queryPassed  bool
	cancelFault  context.CancelFunc
	cleanupCtx   error
}

func (s *fakeSession) record(call string) {
	s.calls = append(s.calls, call)
}

func (s *fakeSession) Deploy(_ context.Context, setup domain.ScenarioSetup) error {
	s.setup = setup
	s.record("deploy")
	return nil
}

func (s *fakeSession) WaitReady(ctx context.Context) error {
	deadline, _ := ctx.Deadline()
	s.readyTimeout = time.Until(deadline)
	s.record("ready")
	return nil
}

func (s *fakeSession) StartDrivers(_ context.Context, drivers []domain.ScenarioDriver, output io.Writer) error {
	s.drivers = drivers
	s.record("start")
	if s.startErr != nil {
		return s.startErr
	}
	_, err := io.WriteString(output, "driver output\n")
	return err
}

func (s *fakeSession) ApplyFault(ctx context.Context, fault domain.ScenarioFault) (Rollback, error) {
	s.record("apply " + fault.Selector)
	rollback := func(ctx context.Context) error {
		s.record("restore " + fault.Selector)
		return ctx.Err()
	}
	if s.cancelFault != nil {
		s.cancelFault()
		return rollback, ctx.Err()
	}
	return rollback, nil
}

func (s *fakeSession) FinishDrivers(_ context.Context, graceful bool) (map[string]int, error) {
	s.record(fmt.Sprintf("finish %t", graceful))
	return map[string]int{"load": 0, "canary": s.exit}, s.finishErr
}

func (s *fakeSession) CheckPromQL(context.Context, string) (bool, error) {
	s.record("promql")
	return s.queryPassed, nil
}

func (s *fakeSession) StopDrivers(ctx context.Context) error {
	s.record("stop")
	s.cleanupCtx = ctx.Err()
	return s.stopErr
}

func (s *fakeSession) Teardown(ctx context.Context) error {
	s.record("teardown")
	return ctx.Err()
}

func request(t *testing.T) runner.Request {
	t.Helper()
	return runner.Request{
		RunID: 42,
		Repo:  domain.Repo{Slug: domain.MustSlug("suite"), LocalPath: t.TempDir()},
		Experiment: domain.Experiment{
			Slug: domain.MustSlug("soak"), Kind: domain.KindReleaseIt,
			Backend: domain.BackendK8sScenario, SeedMode: domain.SeedModeNone,
			Spec: domain.ExperimentSpec{
				Resources: domain.ResourceSpec{EstCPUMillis: 100, EstMemoryMB: 64, MaxMemoryMB: 128, TimeoutSec: 600},
				Scenario: &domain.ScenarioSpec{
					Namespace: "run-owned",
					Setup:     domain.ScenarioSetup{ManifestPath: "test.yaml"},
					Drivers: []domain.ScenarioDriver{
						{Name: "load", Image: "driver:fixture", Argv: []string{"load", "{{.Seed}}"}},
						{Name: "canary", Image: "driver:fixture", Argv: []string{"canary"}},
					},
					Assertions: []domain.ScenarioAssertion{
						{Type: domain.AssertionDriverExitZero, Name: "canary", Driver: "canary"},
						{Type: domain.AssertionPromQL, Name: "healthy", Query: "up"},
					},
				},
			},
		},
		ArtifactDir: filepath.Join(t.TempDir(), "artifacts"),
	}
}

func TestScenarioTimelineAndEvidence(t *testing.T) {
	req := request(t)
	req.Experiment.SeedMode = domain.SeedModeDuration
	req.Duration = 5 * time.Second
	req.Experiment.Spec.Scenario.Faults = []domain.ScenarioFault{
		{At: "2s", Action: domain.FaultK8sNetpolIsolate, Selector: "second", Duration: "2s"},
		{At: "0s", Action: domain.FaultK8sNetpolIsolate, Selector: "first", Duration: "2s"},
		{At: "2s", Action: domain.FaultK8sNetpolIsolate, Selector: "third", Duration: "2s"},
	}
	session := &fakeSession{queryPassed: true}
	r := New(Options{Backend: fakeBackend{session: session}})
	var times []time.Time
	r.waitUntil = func(ctx context.Context, at time.Time) error {
		times = append(times, at)
		return ctx.Err()
	}
	result, err := r.Execute(context.Background(), req)
	if err != nil || result.Status != domain.RunPassed || result.Parsed.SeedsPassed != 1 {
		t.Fatalf("Execute() = %+v, %v", result, err)
	}
	want := []string{"open", "deploy", "ready", "start", "apply first", "restore first", "apply second", "apply third",
		"restore second", "restore third", "finish true", "promql", "stop", "teardown"}
	if !slices.Equal(session.calls, want) {
		t.Fatalf("calls = %v, want %v", session.calls, want)
	}
	wantOffsets := []time.Duration{0, 2 * time.Second, 2 * time.Second, 2 * time.Second, 4 * time.Second, 4 * time.Second, 5 * time.Second}
	var offsets []time.Duration
	for _, at := range times {
		offsets = append(offsets, at.Sub(times[0]))
	}
	if !slices.Equal(offsets, wantOffsets) {
		t.Errorf("offsets = %v, want %v", offsets, wantOffsets)
	}
	if session.setup.ManifestPath != filepath.Join(req.Repo.LocalPath, "test.yaml") || session.drivers[0].Argv[1] != "42" {
		t.Errorf("provider input = %+v and %+v", session.setup, session.drivers[0])
	}
	if session.scope.RunID != req.RunID || session.scope.Namespace != "run-owned" || !session.scope.GracefulDrivers {
		t.Errorf("scope = %+v", session.scope)
	}
	if session.readyTimeout <= 0 || session.readyTimeout > defaultReadyTimeout {
		t.Errorf("readiness deadline = %v", session.readyTimeout)
	}
	report := readIncident(t, req)
	if report.Status != domain.RunPassed || len(report.Events) != len(want)+1 || len(report.DriverExit) != 2 {
		t.Errorf("scenario evidence = %+v", report)
	}
	log, err := os.ReadFile(filepath.Join(req.ArtifactDir, "stdout.log"))
	if string(log) != "driver output\n" || err != nil {
		t.Errorf("stdout.log = %q, %v", log, err)
	}
}

func TestScenarioTeardownPolicy(t *testing.T) {
	for _, tc := range []struct {
		name, policy string
		exit         int
		stopErr      error
		status       domain.RunStatus
		wantTeardown bool
	}{
		{name: "default on failure", exit: 1, status: domain.RunFailed, wantTeardown: true},
		{name: "always on failure", policy: domain.TeardownAlways, exit: 1, status: domain.RunFailed, wantTeardown: true},
		{name: "on success", policy: domain.TeardownOnSuccess, status: domain.RunPassed, wantTeardown: true},
		{name: "on success with failure", policy: domain.TeardownOnSuccess, exit: 1, status: domain.RunFailed},
		{name: "on success with cleanup error", policy: domain.TeardownOnSuccess, stopErr: errors.New("shutdown failed"), status: domain.RunInfraError},
		{name: "never on success", policy: domain.TeardownNever, status: domain.RunPassed},
		{name: "never on failure", policy: domain.TeardownNever, exit: 1, status: domain.RunFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := request(t)
			req.Experiment.Spec.Scenario.Teardown = tc.policy
			session := &fakeSession{queryPassed: true, exit: tc.exit, stopErr: tc.stopErr}
			r := New(Options{Backend: fakeBackend{session: session}})
			result, err := r.Execute(context.Background(), req)
			if err != nil || result.Status != tc.status {
				t.Fatalf("Execute() = %+v, %v", result, err)
			}
			if slices.Contains(session.calls, "teardown") != tc.wantTeardown ||
				!slices.Contains(session.calls, "stop") || !slices.Contains(session.calls, "finish false") {
				t.Errorf("calls = %v", session.calls)
			}
			if tc.exit != 0 && result.Parsed.FailureFingerprint != "scenario_assertion:canary" {
				t.Errorf("fingerprint = %q", result.Parsed.FailureFingerprint)
			}
		})
	}
}

func TestScenarioCanceledDuringPartialOperation(t *testing.T) {
	req := request(t)
	req.Experiment.Spec.Scenario.Faults = []domain.ScenarioFault{
		{At: "0s", Action: domain.FaultK8sNetpolIsolate, Selector: "partial", Duration: "1s"},
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	session := &fakeSession{cancelFault: cancel}
	r := New(Options{Backend: fakeBackend{session: session}})
	result, err := r.Execute(ctx, req)
	if err != nil || result.Status != domain.RunCanceled {
		t.Fatalf("Execute() = %+v, %v", result, err)
	}
	want := []string{"open", "deploy", "ready", "start", "apply partial", "restore partial", "stop", "teardown"}
	if !slices.Equal(session.calls, want) || session.cleanupCtx != nil {
		t.Errorf("calls = %v, cleanup context error = %v", session.calls, session.cleanupCtx)
	}
}

func TestScenarioRecordsExitEvidenceOnFinishFailure(t *testing.T) {
	req := request(t)
	session := &fakeSession{exit: 3, finishErr: errors.New("driver collection failed")}
	r := New(Options{Backend: fakeBackend{session: session}})
	result, err := r.Execute(context.Background(), req)
	if err != nil || result.Status != domain.RunInfraError {
		t.Fatalf("Execute() = %+v, %v", result, err)
	}
	report := readIncident(t, req)
	if report.DriverExit["canary"] != 3 || !strings.Contains(report.Error, "driver collection failed") {
		t.Errorf("scenario evidence = %+v", report)
	}
}

func TestScenarioCleansUpAfterPartialSetup(t *testing.T) {
	failure := errors.New("fixture setup failed")
	for _, tc := range []struct {
		name              string
		openErr, startErr error
		want              []string
	}{
		{"open", failure, nil, []string{"open", "teardown"}},
		{"start", nil, failure, []string{"open", "deploy", "ready", "start", "stop", "teardown"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := request(t)
			session := &fakeSession{startErr: tc.startErr}
			r := New(Options{Backend: fakeBackend{session: session, openErr: tc.openErr}})
			result, err := r.Execute(context.Background(), req)
			if err != nil || result.Status != domain.RunInfraError {
				t.Fatalf("Execute() = %+v, %v", result, err)
			}
			if !slices.Equal(session.calls, tc.want) {
				t.Errorf("calls = %v, want %v", session.calls, tc.want)
			}
		})
	}
}

func TestScenarioPreflightRejectsFaultOutsideDuration(t *testing.T) {
	for _, fault := range []domain.ScenarioFault{
		{At: "3s", Action: domain.FaultK8sNetpolIsolate, Selector: "fixture", Duration: "1s"},
		{At: "2s", Action: domain.FaultK8sNetpolIsolate, Selector: "fixture", Duration: "2s"},
		{At: "0s", Action: domain.FaultK8sPodDelete, Selector: "fixture", Duration: "1s"},
	} {
		req := request(t)
		req.Duration = 3 * time.Second
		req.Experiment.Spec.Scenario.Faults = []domain.ScenarioFault{fault}
		session := &fakeSession{}
		r := New(Options{Backend: fakeBackend{session: session}})
		_, err := r.Execute(context.Background(), req)
		if !errors.Is(err, runner.ErrInvalidRequest) || len(session.calls) > 0 {
			t.Errorf("preflight for %+v = %v, calls = %v", fault, err, session.calls)
		}
	}
}

func readIncident(t *testing.T, req runner.Request) incident {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(req.ArtifactDir, "scenario.json"))
	if err != nil {
		t.Fatal(err)
	}
	var report incident
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	return report
}
