package cloud

import (
	"context"
	"errors"
	"github.com/nickstrad/lab-tools/bu-cloud/internal/domain"
	"strings"
	"testing"
	"time"
)

const id = "11111111-1111-1111-1111-111111111111"
const session = "22222222-2222-2222-2222-222222222222"
const bid = "33333333-3333-3333-3333-333333333333"

type fake struct {
	createErr, statusErr, getErr, cancelErr, listErr, stopErr error
	status                                                    string
	cancel                                                    context.CancelFunc
	calls                                                     []string
	unrelated                                                 bool
	cancelling                                                bool
	listCalls                                                 int
	late                                                      bool
	noBrowsers                                                bool
	forever                                                   bool
	observations                                              []time.Time
}

func (f *fake) CreateRun(context.Context, domain.Task) (domain.Result, error) {
	f.calls = append(f.calls, "create")
	return domain.Result{ID: id, SessionID: session, Status: "queued", Model: "bu-fast"}, f.createErr
}
func (f *fake) Status(context.Context, string) (string, error) {
	f.calls = append(f.calls, "poll")
	if f.cancel != nil {
		f.cancel()
	}
	if f.cancelling && !f.forever {
		return "cancelled", nil
	}
	return f.status, f.statusErr
}
func (f *fake) GetRun(context.Context, string) (domain.Result, error) {
	return domain.Result{ID: id, SessionID: session, Status: f.status, Model: "bu-fast"}, f.getErr
}
func (f *fake) CancelRun(ctx context.Context, got string) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return ctx.Err()
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		panic("inherited canceled parent context")
	}
	if got != id {
		panic("wrong run")
	}
	f.calls = append(f.calls, "cancel")
	f.cancelling = true
	return f.cancelErr
}
func (f *fake) ListBrowsers(ctx context.Context, s string) ([]domain.Browser, error) {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return nil, ctx.Err()
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		panic("inherited canceled parent context")
	}
	if s != session {
		panic("wrong session")
	}
	f.calls = append(f.calls, "list")
	f.listCalls++
	f.observations = append(f.observations, time.Now())
	if f.noBrowsers {
		return nil, nil
	}
	if f.late && f.listCalls == 1 {
		return nil, nil
	}
	if f.cancelling && f.listCalls > 1 && !(f.late && f.listCalls == 2) && !f.forever {
		return nil, f.listErr
	}
	owned := session
	if f.unrelated {
		owned = id
	}
	return []domain.Browser{{ID: bid, Status: "active", AgentSessionID: &owned}}, f.listErr
}
func (f *fake) StopBrowser(ctx context.Context, s string) (domain.Browser, error) {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return domain.Browser{}, ctx.Err()
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		panic("inherited canceled parent context")
	}
	if s != bid {
		panic("wrong browser")
	}
	f.calls = append(f.calls, "stop")
	return domain.Browser{ID: bid, Status: "stopped"}, f.stopErr
}
func (f *fake) StartBrowser(context.Context, int) (domain.Browser, error) {
	return domain.Browser{ID: bid}, f.createErr
}
func TestCleanupOnEveryExit(t *testing.T) {
	bad := errors.New("failure")
	for _, name := range []string{"completed", "failed", "cancelled", "poll error", "final error", "create partial", "timeout", "cancellation", "cancel error", "list error", "stop error", "unrelated", "unknown status"} {
		t.Run(name, func(t *testing.T) {
			f := &fake{status: "completed"}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			timeout := time.Second
			switch name {
			case "failed", "cancelled":
				f.status = name
			case "poll error":
				f.statusErr = bad
			case "final error":
				f.getErr = bad
			case "create partial":
				f.createErr = bad
			case "timeout":
				f.status = "running"
			case "cancellation":
				f.status = "running"
				f.cancel = cancel
			case "cancel error":
				f.statusErr = bad
				f.cancelErr = bad
			case "list error":
				f.listErr = bad
			case "stop error":
				f.stopErr = bad
			case "unrelated":
				f.unrelated = true
			case "unknown status":
				f.status = "unknown"
			}
			task, _ := domain.NewTask("goal", "bu-fast", timeout)
			_, err := New(f, time.Millisecond, 15*time.Millisecond).Run(ctx, task)
			wantErr := name != "completed" && name != "failed" && name != "cancelled"
			if (err != nil) != wantErr {
				t.Fatal(err)
			}
			calls := strings.Join(f.calls, ",")
			known := f.status == "completed" || f.status == "failed" || f.status == "cancelled"
			known = known && f.createErr == nil && f.statusErr == nil
			if strings.Contains(calls, "cancel") == known || !strings.Contains(calls, "list") {
				t.Fatal(calls)
			}
			if name == "unrelated" || name == "list error" {
				if strings.Contains(calls, "stop") {
					t.Fatal("stopped unrelated browser")
				}
			} else if !strings.Contains(calls, "stop") {
				t.Fatal(calls)
			}
			if strings.HasSuffix(name, "error") && (name == "cancel error" || name == "list error" || name == "stop error") && !strings.Contains(err.Error(), "billing cleanup failed") {
				t.Fatal(err)
			}
		})
	}
}
func TestStartFailureCleanup(t *testing.T) {
	f := &fake{createErr: errors.New("malformed start")}
	if _, err := New(f, time.Second, time.Second).Start(context.Background(), 10); err == nil || strings.Join(f.calls, ",") != "stop" {
		t.Fatal(f.calls, err)
	}
}

func TestCancellationSettlesLateBrowser(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	f := &fake{status: "running", late: true}
	task, _ := domain.NewTask("goal", "bu-fast", time.Second)
	grace := 2 * time.Millisecond
	_, err := New(f, grace, 100*time.Millisecond).Run(ctx, task)
	if err == nil || strings.Contains(err.Error(), "billing cleanup failed") {
		t.Fatal(err)
	}
	if strings.Join(f.calls, ",") != "create,poll,cancel,list,list,stop,list,list" {
		t.Fatal(f.calls)
	}
	if len(f.observations) != 4 || f.observations[3].Sub(f.observations[2]) < grace {
		t.Fatal(f.observations)
	}
}

func TestCleanupExpirationAndCancellationFailure(t *testing.T) {
	for _, forever := range []bool{false, true} {
		f := &fake{statusErr: errors.New("poll failure"), cancelErr: errors.New("cancel failure"), forever: forever}
		task, _ := domain.NewTask("goal", "bu-fast", time.Second)
		start := time.Now()
		_, err := New(f, time.Millisecond, 10*time.Millisecond).Run(context.Background(), task)
		if err == nil || !strings.Contains(err.Error(), id) || !strings.Contains(err.Error(), "cancellation") || !strings.Contains(strings.Join(f.calls, ","), "stop") {
			t.Fatal(f.calls, err)
		}
		if forever && (!strings.Contains(err.Error(), "expired") || !strings.Contains(err.Error(), session)) {
			t.Fatal(err)
		}
		if time.Since(start) > time.Second {
			t.Fatal("cleanup exceeded bound")
		}
	}
}

func TestTerminalResultSurvivesCleanupFailure(t *testing.T) {
	f := &fake{status: "completed", stopErr: errors.New("stop failure"), cancelErr: errors.New("must not cancel")}
	task, _ := domain.NewTask("goal", "bu-fast", time.Second)
	r, err := New(f, time.Millisecond, time.Second).Run(context.Background(), task)
	if r.Status != "completed" || err == nil || !strings.Contains(err.Error(), bid) || strings.Contains(strings.Join(f.calls, ","), "cancel") {
		t.Fatal(r, err, f.calls)
	}
}

func TestEmptyListsCannotReplaceTerminalConfirmation(t *testing.T) {
	f := &fake{status: "running", statusErr: errors.New("poll failed"), cancelErr: errors.New("cancel failed"), forever: true, noBrowsers: true}
	task, _ := domain.NewTask("goal", "bu-fast", time.Second)
	_, err := New(f, time.Millisecond, 10*time.Millisecond).Run(context.Background(), task)
	if err == nil || !strings.Contains(err.Error(), "expired") || !strings.Contains(err.Error(), id) || !strings.Contains(err.Error(), session) || f.listCalls < 2 {
		t.Fatal(err, f.calls)
	}
}
