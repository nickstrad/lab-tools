package k8s

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/runner"
)

func TestPropertyK8sJobManifestInvariants(t *testing.T) {
	t.Parallel()

	rng := rand.New(rand.NewPCG(0xC81AB300, 0x20261203))
	const iterations = 400

	for i := 0; i < iterations; i++ {
		repoSlug := randomValidSlug(rng)
		expSlug := randomValidSlug(rng)
		runID := randomRunID(rng)

		estCPU := rng.IntN(4000) + 50
		estMem := rng.IntN(2048) + 64
		maxMem := estMem + rng.IntN(2048)
		timeoutSec := rng.IntN(28800) + 1

		argv := randomArgv(rng)
		env := randomEnv(rng)

		cfg := Options{}
		if rng.IntN(2) == 0 {
			cfg.Namespace = "ns-" + randomDNSLabel(rng, 12)
		}
		if rng.IntN(2) == 0 {
			cfg.ResultsPVC = "labexp-results"
		}
		if rng.IntN(3) == 0 {
			cfg.OTLPEndpoint = fmt.Sprintf("http://otel-%d.observability.svc:4318", rng.IntN(100))
		}
		if rng.IntN(2) == 0 {
			cfg.TTLSecondsAfterFinished = int32(rng.IntN(86400) + 60)
		}

		req := runner.Request{
			RunID: runID,
			Repo: domain.Repo{
				ID:   1,
				Slug: repoSlug,
			},
			Experiment: domain.Experiment{
				ID:       2,
				RepoID:   1,
				RepoSlug: repoSlug,
				Slug:     expSlug,
				Kind:     domain.KindDST,
				Backend:  domain.BackendK8s,
				SeedMode: domain.SeedModeNone,
				Spec: domain.ExperimentSpec{
					Command: domain.CommandSpec{
						Image:  fmt.Sprintf("ghcr.io/nickstrad/%s@sha256:%016x", repoSlug.String(), rng.Uint64()),
						Argv:   argv,
						Env:    env,
						Parser: domain.ParserExitCode,
					},
					Resources: domain.ResourceSpec{
						EstCPUMillis: estCPU,
						EstMemoryMB:  estMem,
						MaxMemoryMB:  maxMem,
						TimeoutSec:   timeoutSec,
					},
				},
				Enabled:    true,
				Priority:   50,
				SeedCursor: 1,
			},
			ArtifactDir: fmt.Sprintf("/tmp/labexp-prop-test/run-%d", runID),
		}

		manifest, raw, err := BuildJobSpec(cfg, req, argv, env)
		if err != nil {
			t.Fatalf("iter %d: BuildJobSpec failed: %v", i, err)
		}

		// 1. JSON must parse cleanly into both JobManifest and generic JSON object.
		var decoded JobManifest
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatalf("iter %d: unmarshal JobManifest failed: %v", i, err)
		}
		var rawObj map[string]any
		if err := json.Unmarshal(raw, &rawObj); err != nil {
			t.Fatalf("iter %d: unmarshal generic JSON failed: %v", i, err)
		}

		// 2. JobName is deterministic, valid DNS-1123 (<= 63 chars), no "--" edge bugs.
		expectedName := JobName(repoSlug.String(), expSlug.String(), runID)
		if decoded.Metadata.Name != expectedName {
			t.Fatalf("iter %d: name %q != JobName %q", i, decoded.Metadata.Name, expectedName)
		}
		if expectedName != JobName(repoSlug.String(), expSlug.String(), runID) {
			t.Fatalf("iter %d: JobName not deterministic", i)
		}
		if !IsValidDNS1123Label(decoded.Metadata.Name) || len(decoded.Metadata.Name) > 63 {
			t.Fatalf("iter %d: invalid DNS-1123 name %q (len=%d)", i, decoded.Metadata.Name, len(decoded.Metadata.Name))
		}
		if strings.Contains(decoded.Metadata.Name, "--") {
			t.Fatalf("iter %d: job name %q contains '--'", i, decoded.Metadata.Name)
		}

		// 3. backoffLimit == 0 must be explicitly present in JSON and equal to 0.
		specMap, ok := rawObj["spec"].(map[string]any)
		if !ok {
			t.Fatalf("iter %d: missing spec object in JSON", i)
		}
		rawBackoff, exists := specMap["backoffLimit"]
		if !exists || rawBackoff != float64(0) {
			t.Fatalf("iter %d: JSON backoffLimit = %v (exists=%v), want 0", i, rawBackoff, exists)
		}
		if decoded.Spec.BackoffLimit == nil || *decoded.Spec.BackoffLimit != 0 {
			t.Fatalf("iter %d: decoded backoffLimit = %v, want 0", i, decoded.Spec.BackoffLimit)
		}

		// 4. activeDeadlineSeconds == TimeoutSec and ttlSecondsAfterFinished > 0.
		if decoded.Spec.ActiveDeadlineSeconds == nil || *decoded.Spec.ActiveDeadlineSeconds != int64(timeoutSec) {
			t.Fatalf("iter %d: activeDeadlineSeconds = %v, want %d", i, decoded.Spec.ActiveDeadlineSeconds, timeoutSec)
		}
		if decoded.Spec.TTLSecondsAfterFinished == nil || *decoded.Spec.TTLSecondsAfterFinished <= 0 {
			t.Fatalf("iter %d: ttlSecondsAfterFinished = %v, want > 0", i, decoded.Spec.TTLSecondsAfterFinished)
		}

		// 5. Non-root hardened securityContext enforced on Pod and Container.
		psc := decoded.Spec.Template.Spec.SecurityContext
		if psc == nil || psc.RunAsNonRoot == nil || !*psc.RunAsNonRoot ||
			psc.RunAsUser == nil || *psc.RunAsUser != DefaultRunAsUser ||
			psc.SeccompProfile == nil || psc.SeccompProfile.Type != "RuntimeDefault" {
			t.Fatalf("iter %d: weak pod securityContext: %+v", i, psc)
		}
		if len(decoded.Spec.Template.Spec.Containers) != 1 {
			t.Fatalf("iter %d: expected 1 container, got %d", i, len(decoded.Spec.Template.Spec.Containers))
		}
		c := decoded.Spec.Template.Spec.Containers[0]
		csc := c.SecurityContext
		if csc == nil ||
			csc.RunAsNonRoot == nil || !*csc.RunAsNonRoot ||
			csc.RunAsUser == nil || *csc.RunAsUser != DefaultRunAsUser ||
			csc.AllowPrivilegeEscalation == nil || *csc.AllowPrivilegeEscalation ||
			csc.Capabilities == nil || !slices.Contains(csc.Capabilities.Drop, "ALL") ||
			csc.SeccompProfile == nil || csc.SeccompProfile.Type != "RuntimeDefault" {
			t.Fatalf("iter %d: weak container securityContext: %+v", i, csc)
		}

		// 6. Explicit CPU and memory requests & limits matching ResourceSpec.
		wantCPU := fmt.Sprintf("%dm", estCPU)
		wantMemReq := fmt.Sprintf("%dMi", estMem)
		wantMemLim := fmt.Sprintf("%dMi", maxMem)
		if c.Resources.Requests.CPU != wantCPU || c.Resources.Limits.CPU != wantCPU ||
			c.Resources.Requests.Memory != wantMemReq || c.Resources.Limits.Memory != wantMemLim {
			t.Fatalf("iter %d: resources = %+v, want cpu=%s memReq=%s memLim=%s",
				i, c.Resources, wantCPU, wantMemReq, wantMemLim)
		}

		// 7. Required OTLP and LABEXP env vars present.
		envLookup := make(map[string]string, len(c.Env))
		for _, ev := range c.Env {
			envLookup[ev.Name] = ev.Value
		}
		wantOTLP := cfg.OTLPEndpoint
		if wantOTLP == "" {
			wantOTLP = DefaultOTLPEndpoint
		}
		if envLookup["OTEL_EXPORTER_OTLP_ENDPOINT"] != wantOTLP {
			t.Fatalf("iter %d: OTEL_EXPORTER_OTLP_ENDPOINT = %q, want %q",
				i, envLookup["OTEL_EXPORTER_OTLP_ENDPOINT"], wantOTLP)
		}
		if envLookup["OTEL_EXPORTER_OTLP_PROTOCOL"] != DefaultOTLPProtocol {
			t.Fatalf("iter %d: OTEL_EXPORTER_OTLP_PROTOCOL = %q", i, envLookup["OTEL_EXPORTER_OTLP_PROTOCOL"])
		}
		if envLookup["LABEXP_ARTIFACT_DIR"] == "" || envLookup["LABEXP_SUMMARY_PATH"] == "" {
			t.Fatalf("iter %d: missing LABEXP_ARTIFACT_DIR / LABEXP_SUMMARY_PATH", i)
		}

		// 8. Required labels present on Job and Pod.
		for _, lbls := range []map[string]string{manifest.Metadata.Labels, manifest.Spec.Template.Metadata.Labels} {
			if lbls[LabelManagedBy] != "labexp" ||
				lbls[LabelRunID] != strconv.FormatInt(runID, 10) ||
				!isValidK8sLabelValue(lbls[LabelRepo]) ||
				!isValidK8sLabelValue(lbls[LabelExperiment]) {
				t.Fatalf("iter %d: invalid labels: %+v", i, lbls)
			}
		}

		// 9. PVC mount matches configuration.
		if cfg.ResultsPVC != "" {
			if len(c.VolumeMounts) != 1 || c.VolumeMounts[0].MountPath != ResultsMountPath ||
				len(decoded.Spec.Template.Spec.Volumes) != 1 ||
				decoded.Spec.Template.Spec.Volumes[0].PersistentVolumeClaim.ClaimName != cfg.ResultsPVC {
				t.Fatalf("iter %d: expected PVC %q mounted at %s", i, cfg.ResultsPVC, ResultsMountPath)
			}
		} else if len(c.VolumeMounts) != 0 || len(decoded.Spec.Template.Spec.Volumes) != 0 {
			t.Fatalf("iter %d: unexpected PVC volume when ResultsPVC is empty", i)
		}
	}
}

func TestPropertyJobNameEdgeInputs(t *testing.T) {
	t.Parallel()

	nastyInputs := []string{
		"",
		"-",
		"---",
		"___",
		"...",
		"A",
		"UPPER.CASE_SLUG--With---Dashes",
		strings.Repeat("a", 64),
		strings.Repeat("z-", 40),
		"repo.with.dots_and_underscores-123",
	}
	runIDs := []int64{math.MinInt64, -1, 0, 1, 42, 999999999, math.MaxInt64}

	for _, r := range nastyInputs {
		for _, e := range nastyInputs {
			for _, id := range runIDs {
				jn := JobName(r, e, id)
				if !IsValidDNS1123Label(jn) || strings.Contains(jn, "--") {
					t.Fatalf("JobName(%q, %q, %d) = %q invalid", r, e, id, jn)
				}
				sjn := SeedJobName(r, e, id, id)
				if !IsValidDNS1123Label(sjn) || strings.Contains(sjn, "--") {
					t.Fatalf("SeedJobName(%q, %q, %d, %d) = %q invalid", r, e, id, id, sjn)
				}
			}
		}
	}
}

func randomValidSlug(rng *rand.Rand) domain.Slug {
	const firstChars = "abcdefghijklmnopqrstuvwxyz0123456789"
	const restChars = "abcdefghijklmnopqrstuvwxyz0123456789._-"
	// Include boundary lengths 1 and MaxSlugLen (64) frequently.
	var n int
	switch rng.IntN(6) {
	case 0:
		n = 1
	case 1:
		n = domain.MaxSlugLen
	default:
		n = rng.IntN(domain.MaxSlugLen-1) + 2
	}
	buf := make([]byte, n)
	buf[0] = firstChars[rng.IntN(len(firstChars))]
	for i := 1; i < n; i++ {
		buf[i] = restChars[rng.IntN(len(restChars))]
	}
	return domain.MustSlug(string(buf))
}

func randomDNSLabel(rng *rand.Rand, maxLen int) string {
	const alnum = "abcdefghijklmnopqrstuvwxyz0123456789"
	n := rng.IntN(maxLen-1) + 2
	buf := make([]byte, n)
	for i := 0; i < n; i++ {
		buf[i] = alnum[rng.IntN(len(alnum))]
	}
	return string(buf)
}

func randomRunID(rng *rand.Rand) int64 {
	switch rng.IntN(5) {
	case 0:
		return 1
	case 1:
		return math.MaxInt64
	case 2:
		return math.MaxInt64 - int64(rng.IntN(1000))
	default:
		return rng.Int64N(1_000_000_000) + 1
	}
}

func randomArgv(rng *rand.Rand) []string {
	n := rng.IntN(10) + 1
	argv := make([]string, n)
	argv[0] = "/usr/local/bin/exp-" + randomDNSLabel(rng, 8)
	for i := 1; i < n; i++ {
		argv[i] = fmt.Sprintf("--flag-%d=%s", i, randomDNSLabel(rng, 10))
	}
	return argv
}

func randomEnv(rng *rand.Rand) map[string]string {
	n := rng.IntN(8)
	if n == 0 {
		return nil
	}
	env := make(map[string]string, n)
	for i := 0; i < n; i++ {
		env[fmt.Sprintf("VAR_%d", i)] = fmt.Sprintf("val-%d", rng.IntN(10000))
	}
	return env
}
