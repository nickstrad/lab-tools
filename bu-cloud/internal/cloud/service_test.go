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
	return f.status, f.statusErr
}
func (f *fake) GetRun(context.Context, string) (domain.Result, error) {
	return domain.Result{ID: id, SessionID: session, Status: f.status, Model: "bu-fast"}, f.getErr
}
func (f *fake) CancelRun(ctx context.Context, got string) error {
	if ctx.Err() != nil {
		panic("canceled cleanup context")
	}
	if got != id {
		panic("wrong run")
	}
	f.calls = append(f.calls, "cancel")
	return f.cancelErr
}
func (f *fake) ListBrowsers(ctx context.Context, s string) ([]domain.Browser, error) {
	if ctx.Err() != nil {
		panic("canceled cleanup context")
	}
	if s != session {
		panic("wrong session")
	}
	f.calls = append(f.calls, "list")
	owned := session
	if f.unrelated {
		owned = id
	}
	return []domain.Browser{{ID: bid, Status: "active", AgentSessionID: &owned}}, f.listErr
}
func (f *fake) StopBrowser(ctx context.Context, s string) (domain.Browser, error) {
	if ctx.Err() != nil {
		panic("canceled cleanup context")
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
			_, err := New(f, time.Millisecond, time.Second).Run(ctx, task)
			wantErr := name != "completed" && name != "failed" && name != "cancelled"
			if (err != nil) != wantErr {
				t.Fatal(err)
			}
			calls := strings.Join(f.calls, ",")
			if !strings.Contains(calls, "cancel,list") {
				t.Fatal(calls)
			}
			if name == "unrelated" || name == "list error" {
				if strings.HasSuffix(calls, "stop") {
					t.Fatal("stopped unrelated browser")
				}
			} else if !strings.HasSuffix(calls, "stop") {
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
