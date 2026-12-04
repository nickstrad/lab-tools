package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
)

func TestHeartbeatFileWrittenOnTelemetryTick(t *testing.T) {
	eng, _, _, _, _, clk := newTestHarness(t, nil)
	path := filepath.Join(t.TempDir(), "daemon.heartbeat")
	eng.cfg.HeartbeatFile = path
	eng.emitDaemonTelemetry(context.Background())
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(b)); got != domain.FormatTime(clk.Now()) {
		t.Fatalf("heartbeat file = %q, want %q", got, domain.FormatTime(clk.Now()))
	}
	if _, err := os.Stat(path + ".tmp"); err == nil {
		t.Fatal("temp file left behind")
	}
}
