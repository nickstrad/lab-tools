// Package k8s implements the lightweight K3s batch/v1 Job Runner backend for
// labexp using validated JSON manifests and a bounded kubectl executor (with no
// k8s.io/client-go dependency).
package k8s

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/runner"
)

const (
	defaultKubectlTimeout = 30 * time.Second
	defaultKubectlMaxOut  = 8 << 20 // 8 MiB cap per stream for kubectl responses
	maxErrSnippetBytes    = 512
)

// ErrKubectlFailed is wrapped around non-zero kubectl subprocess exits.
var ErrKubectlFailed = errors.New("kubectl command failed")

// Kubectl executes Kubernetes CLI commands without shell string concatenation.
// Implementations must honor context cancellation and return bounded output.
type Kubectl interface {
	Run(ctx context.Context, stdin []byte, args ...string) (stdout, stderr []byte, err error)
}

// ExecKubectl is the default Kubectl implementation backed by os/exec.
// It always sets K3S_CONFIG_FILE=/dev/null so non-root bundled `k3s kubectl`
// does not warn or fail reading root-owned k3s server configuration, bounds
// stdout/stderr capture, and enforces per-call deadlines.
type ExecKubectl struct {
	// Bin selects the kubectl executable. When empty or "k3s" / "k3s kubectl",
	// ExecKubectl invokes `k3s kubectl ...` directly via argv (no shell).
	// Any other value is executed directly as the binary path/name.
	Bin string
	// Kubeconfig sets the KUBECONFIG environment variable when non-empty.
	Kubeconfig string
	// CommandTimeout caps the duration of a single kubectl invocation when the
	// caller context does not already have a tighter deadline. Defaults to 30s.
	CommandTimeout time.Duration
	// MaxOutputBytes caps captured stdout and stderr per invocation.
	// Defaults to 8 MiB.
	MaxOutputBytes int64
}

var _ Kubectl = (*ExecKubectl)(nil)

// Run executes kubectl with the supplied stdin bytes and argv arguments.
func (k *ExecKubectl) Run(ctx context.Context, stdin []byte, args ...string) ([]byte, []byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, fmt.Errorf("kubectl aborted before start: %w", err)
	}
	if len(args) == 0 {
		return nil, nil, fmt.Errorf("%w: kubectl args must be non-empty", domain.ErrInvalid)
	}
	for i, arg := range args {
		if strings.ContainsRune(arg, 0) {
			return nil, nil, fmt.Errorf("%w: kubectl arg[%d] contains NUL byte", domain.ErrInvalid, i)
		}
	}

	timeout := k.CommandTimeout
	if timeout <= 0 {
		timeout = defaultKubectlTimeout
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	maxOut := k.MaxOutputBytes
	if maxOut <= 0 {
		maxOut = defaultKubectlMaxOut
	}

	bin, prefix := resolveKubectlCommand(k.Bin)
	fullArgs := make([]string, 0, len(prefix)+len(args))
	fullArgs = append(fullArgs, prefix...)
	fullArgs = append(fullArgs, args...)

	cmd := exec.CommandContext(callCtx, bin, fullArgs...)
	if len(stdin) > 0 {
		cmd.Stdin = bytes.NewReader(stdin)
	}

	overrides := map[string]string{
		"K3S_CONFIG_FILE": "/dev/null",
	}
	if kc := strings.TrimSpace(k.Kubeconfig); kc != "" {
		overrides["KUBECONFIG"] = kc
	}
	cmd.Env = mergeEnv(os.Environ(), overrides)

	stdoutBuf := runner.NewBoundedBuffer(maxOut, nil, 0, nil)
	stderrBuf := runner.NewBoundedBuffer(maxOut, nil, 0, nil)
	cmd.Stdout = stdoutBuf
	cmd.Stderr = stderrBuf

	runErr := cmd.Run()
	stdout := stdoutBuf.Bytes()
	stderr := stderrBuf.Bytes()

	if runErr != nil {
		if ctx.Err() != nil {
			return stdout, stderr, fmt.Errorf("kubectl %s: %w", args[0], ctx.Err())
		}
		if callCtx.Err() != nil {
			return stdout, stderr, fmt.Errorf("kubectl %s timed out after %s: %w", args[0], timeout, callCtx.Err())
		}
		snippet := sanitizeSnippet(stderr, maxErrSnippetBytes)
		if snippet != "" {
			return stdout, stderr, fmt.Errorf("%w: kubectl %s: %v (%s)", ErrKubectlFailed, args[0], runErr, snippet)
		}
		return stdout, stderr, fmt.Errorf("%w: kubectl %s: %v", ErrKubectlFailed, args[0], runErr)
	}

	if stdoutBuf.Truncated() {
		return stdout, stderr, fmt.Errorf("%w: kubectl %s stdout exceeded %d bytes", ErrKubectlFailed, args[0], maxOut)
	}

	return stdout, stderr, nil
}

// resolveKubectlCommand maps a configured binary name into an argv binary and
// optional subcommand prefix without invoking a shell.
func resolveKubectlCommand(configured string) (bin string, prefix []string) {
	trimmed := strings.TrimSpace(configured)
	switch {
	case trimmed == "", trimmed == "k3s", trimmed == "k3s kubectl":
		return "k3s", []string{"kubectl"}
	case filepath.Base(trimmed) == "k3s":
		return trimmed, []string{"kubectl"}
	default:
		return trimmed, nil
	}
}

func mergeEnv(base []string, overrides map[string]string) []string {
	if len(overrides) == 0 {
		return slices.Clone(base)
	}
	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if ok {
			if _, replaced := overrides[k]; replaced {
				continue
			}
		}
		out = append(out, kv)
	}
	for _, k := range slices.Sorted(maps.Keys(overrides)) {
		out = append(out, k+"="+overrides[k])
	}
	return out
}

func sanitizeSnippet(raw []byte, maxBytes int) string {
	s := strings.ReplaceAll(string(raw), "\x00", "")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.TrimSpace(s)
	if len(s) > maxBytes {
		s = s[:maxBytes]
	}
	return s
}
