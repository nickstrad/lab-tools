package scenario

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/runner"
)

type scheduledFault struct {
	offset  time.Duration
	index   int
	fault   domain.ScenarioFault
	restore bool
}

// schedule is called only after validation of individual fault durations.
func schedule(faults []domain.ScenarioFault, duration time.Duration) ([]scheduledFault, error) {
	timeline := make([]scheduledFault, 0, len(faults)*2)
	for i, fault := range faults {
		at, _ := time.ParseDuration(strings.TrimSpace(fault.At))
		if duration > 0 && at >= duration {
			return nil, fmt.Errorf("%w: scenario fault %d starts at or after the workload deadline", runner.ErrInvalidRequest, i)
		}
		timeline = append(timeline, scheduledFault{offset: at, index: i, fault: fault})
		if fault.Duration == "" {
			continue
		}
		if fault.Action == domain.FaultK8sPodDelete {
			return nil, fmt.Errorf("%w: scenario fault %d deletes a pod and cannot have a rollback duration", runner.ErrInvalidRequest, i)
		}
		hold, _ := time.ParseDuration(strings.TrimSpace(fault.Duration))
		if hold > time.Duration(math.MaxInt64)-at || (duration > 0 && hold > duration-at) {
			return nil, fmt.Errorf("%w: scenario fault %d cannot finish within the workload window", runner.ErrInvalidRequest, i)
		}
		timeline = append(timeline, scheduledFault{offset: at + hold, index: i, fault: fault, restore: true})
	}
	slices.SortStableFunc(timeline, func(a, b scheduledFault) int {
		if order := cmp.Compare(a.offset, b.offset); order != 0 {
			return order
		}
		if a.restore == b.restore {
			return 0
		}
		if a.restore {
			return -1
		}
		return 1
	})
	return timeline, nil
}

type runState struct {
	session     Session
	drivers     bool
	active      map[int]Rollback
	activeOrder []int
	report      incident
	fingerprint string
}

func (s *runState) run(
	ctx context.Context,
	r *Runner,
	req runner.Request,
	spec *domain.ScenarioSpec,
	readyTimeout time.Duration,
	timeline []scheduledFault,
	output io.Writer,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	scope := Scope{
		RunID: req.RunID, Namespace: spec.Namespace, Resources: req.Experiment.Spec.Resources,
		GracefulDrivers: req.Duration > 0,
	}
	var err error
	s.session, err = r.backend.Open(ctx, scope)
	if err == nil && s.session == nil {
		err = ErrUnavailable
	}
	if err := s.record("open", "", "", err); err != nil {
		return err
	}
	if err := s.record("deploy", "", "", s.session.Deploy(ctx, spec.Setup)); err != nil {
		return err
	}
	readyCtx, cancel := context.WithTimeout(ctx, readyTimeout)
	err = s.session.WaitReady(readyCtx)
	if err == nil {
		err = readyCtx.Err()
	}
	cancel()
	if err := s.record("ready", "", "", err); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.drivers = true
	if err := s.record("start_drivers", "", "", s.session.StartDrivers(ctx, spec.Drivers, output)); err != nil {
		return err
	}
	start := time.Now()
	if err := s.runTimeline(ctx, r, start, timeline, req.Duration); err != nil {
		return err
	}
	exits, err := s.session.FinishDrivers(ctx, req.Duration > 0)
	s.report.DriverExit = make(map[string]int, len(spec.Drivers))
	for _, driver := range spec.Drivers {
		exit, ok := exits[driver.Name]
		if !ok {
			if err == nil {
				err = fmt.Errorf("no exit status for driver %q", driver.Name)
			}
			continue
		}
		s.report.DriverExit[driver.Name] = exit
	}
	if err := s.record("finish_drivers", "", "", err); err != nil {
		return err
	}
	return s.verify(ctx, spec)
}

func (s *runState) runTimeline(ctx context.Context, r *Runner, start time.Time, timeline []scheduledFault, duration time.Duration) error {
	for _, item := range timeline {
		if err := r.waitUntil(ctx, start.Add(item.offset)); err != nil {
			return err
		}
		offset := item.offset.String()
		if item.restore {
			if err := s.record("restore", item.fault.Action, offset, s.restore(ctx, item.index)); err != nil {
				return err
			}
			continue
		}
		rollback, err := s.session.ApplyFault(ctx, item.fault)
		if rollback != nil {
			s.active[item.index] = rollback
			s.activeOrder = append(s.activeOrder, item.index)
		} else if err == nil && item.fault.Duration != "" {
			err = errors.New("timed fault did not provide a rollback")
		}
		if err := s.record("fault", item.fault.Action, offset, err); err != nil {
			return err
		}
	}
	if duration > 0 {
		return r.waitUntil(ctx, start.Add(duration))
	}
	return nil
}

func (s *runState) verify(ctx context.Context, spec *domain.ScenarioSpec) error {
	for _, assertion := range spec.Assertions {
		if err := ctx.Err(); err != nil {
			return err
		}
		var passed bool
		switch assertion.Type {
		case domain.AssertionDriverExitZero:
			passed = s.report.DriverExit[assertion.Driver] == 0
		case domain.AssertionPromQL:
			var err error
			passed, err = s.session.CheckPromQL(ctx, assertion.Query)
			if err != nil {
				return s.record("assertion", assertion.Name, "", err)
			}
		}
		s.report.Events = append(s.report.Events, event{Phase: "assertion", Name: assertion.Name, OK: passed})
		if !passed && s.fingerprint == "" {
			s.fingerprint = "scenario_assertion:" + assertion.Name
		}
	}
	for _, driver := range spec.Drivers {
		if s.report.DriverExit[driver.Name] != 0 && s.fingerprint == "" {
			s.fingerprint = "scenario_driver:" + driver.Name
		}
	}
	return ctx.Err()
}

func (s *runState) status(ctx context.Context, err error) domain.RunStatus {
	switch {
	case ctx.Err() == context.Canceled:
		return domain.RunCanceled
	case ctx.Err() == context.DeadlineExceeded || errors.Is(err, context.DeadlineExceeded):
		return domain.RunIncomplete
	case err != nil:
		return domain.RunInfraError
	case s.fingerprint != "":
		return domain.RunFailed
	default:
		return domain.RunPassed
	}
}

func (s *runState) cleanup(ctx context.Context, policy string, status domain.RunStatus) error {
	if s.session == nil {
		return nil
	}
	var errs []error
	for _, index := range slices.Backward(s.activeOrder) {
		if _, ok := s.active[index]; ok {
			errs = append(errs, s.record("restore", "", "", s.restore(ctx, index)))
		}
	}
	if s.drivers {
		errs = append(errs, s.record("stop_drivers", "", "", s.session.StopDrivers(ctx)))
	}
	cleanupErr := errors.Join(errs...)
	if policy == "" || policy == domain.TeardownAlways || (policy == domain.TeardownOnSuccess && status == domain.RunPassed && cleanupErr == nil) {
		errs = append(errs, s.record("teardown", "", "", s.session.Teardown(ctx)))
		return errors.Join(errs...)
	}
	return cleanupErr
}

func (s *runState) restore(ctx context.Context, index int) error {
	if err := s.active[index](ctx); err != nil {
		return err
	}
	delete(s.active, index)
	return nil
}

func (s *runState) record(phase, name, offset string, err error) error {
	s.report.Events = append(s.report.Events, event{Phase: phase, Name: name, Offset: offset, OK: err == nil})
	if err == nil {
		return nil
	}
	if name == "" {
		return fmt.Errorf("scenario %s: %w", phase, err)
	}
	return fmt.Errorf("scenario %s %s: %w", phase, name, err)
}
