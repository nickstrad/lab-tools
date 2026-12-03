package k8s

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/runner"
)

// Default configuration and hardened pod constants for K3s Job execution.
const (
	DefaultNamespace               = "lab-experiments"
	DefaultOTLPEndpoint            = "http://otel-collector.observability.svc:4318"
	DefaultOTLPProtocol            = "http/protobuf"
	DefaultTTLSecondsAfterFinished = int32(3600)
	DefaultRunAsUser               = int64(10001)
	DefaultRunAsGroup              = int64(10001)
	ResultsMountPath               = "/results"
	ResultsVolumeName              = "results"
	ContainerName                  = "experiment"
	maxDNS1123LabelLen             = 63
	maxLabelValueLen               = 63
)

// Managed label keys attached to every labexp Job and Pod template.
const (
	LabelManagedBy  = "app.kubernetes.io/managed-by"
	LabelRepo       = "labexp.io/repo"
	LabelExperiment = "labexp.io/experiment"
	LabelRunID      = "labexp.io/run-id"
)

// JobManifest is the canonical JSON-serializable batch/v1 Job specification
// submitted to `kubectl apply -f -`.
type JobManifest struct {
	APIVersion string     `json:"apiVersion"`
	Kind       string     `json:"kind"`
	Metadata   ObjectMeta `json:"metadata"`
	Spec       JobSpec    `json:"spec"`
}

// ObjectMeta holds Kubernetes object metadata fields needed for Jobs and Pods.
type ObjectMeta struct {
	Name      string            `json:"name,omitempty"`
	Namespace string            `json:"namespace,omitempty"`
	Labels    map[string]string `json:"labels,omitempty"`
}

// JobSpec models the required batch/v1 JobSpec fields.
type JobSpec struct {
	Parallelism             *int32          `json:"parallelism"`
	Completions             *int32          `json:"completions"`
	BackoffLimit            *int32          `json:"backoffLimit"`
	ActiveDeadlineSeconds   *int64          `json:"activeDeadlineSeconds"`
	TTLSecondsAfterFinished *int32          `json:"ttlSecondsAfterFinished"`
	Template                PodTemplateSpec `json:"template"`
}

// PodTemplateSpec models the Job's pod template.
type PodTemplateSpec struct {
	Metadata ObjectMeta `json:"metadata"`
	Spec     PodSpec    `json:"spec"`
}

// PodSpec models the hardened pod specification for experiment Jobs.
type PodSpec struct {
	RestartPolicy                string              `json:"restartPolicy"`
	AutomountServiceAccountToken *bool               `json:"automountServiceAccountToken"`
	SecurityContext              *PodSecurityContext `json:"securityContext"`
	Containers                   []Container         `json:"containers"`
	Volumes                      []Volume            `json:"volumes,omitempty"`
}

// PodSecurityContext enforces non-root execution and RuntimeDefault seccomp.
type PodSecurityContext struct {
	RunAsNonRoot   *bool           `json:"runAsNonRoot"`
	RunAsUser      *int64          `json:"runAsUser"`
	RunAsGroup     *int64          `json:"runAsGroup,omitempty"`
	FSGroup        *int64          `json:"fsGroup,omitempty"`
	SeccompProfile *SeccompProfile `json:"seccompProfile"`
}

// ContainerSecurityContext hardens the experiment container against privilege
// escalation and drops all Linux capabilities.
type ContainerSecurityContext struct {
	RunAsNonRoot             *bool           `json:"runAsNonRoot"`
	RunAsUser                *int64          `json:"runAsUser"`
	AllowPrivilegeEscalation *bool           `json:"allowPrivilegeEscalation"`
	Capabilities             *Capabilities   `json:"capabilities"`
	SeccompProfile           *SeccompProfile `json:"seccompProfile"`
}

// Capabilities lists Linux capabilities to drop.
type Capabilities struct {
	Drop []string `json:"drop"`
}

// SeccompProfile configures container/pod seccomp confinement.
type SeccompProfile struct {
	Type string `json:"type"`
}

// Container models the single experiment container in a Job pod.
type Container struct {
	Name            string                    `json:"name"`
	Image           string                    `json:"image"`
	Command         []string                  `json:"command"`
	Args            []string                  `json:"args,omitempty"`
	WorkingDir      string                    `json:"workingDir,omitempty"`
	Env             []EnvVar                  `json:"env,omitempty"`
	Resources       ResourceRequirements      `json:"resources"`
	SecurityContext *ContainerSecurityContext `json:"securityContext"`
	VolumeMounts    []VolumeMount             `json:"volumeMounts,omitempty"`
}

// EnvVar represents a Kubernetes container environment variable.
type EnvVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// ResourceRequirements holds explicit requests and limits for cpu and memory.
type ResourceRequirements struct {
	Requests ResourceList `json:"requests"`
	Limits   ResourceList `json:"limits"`
}

// ResourceList maps resource names ("cpu", "memory") to Kubernetes quantities.
type ResourceList struct {
	CPU    string `json:"cpu"`
	Memory string `json:"memory"`
}

// VolumeMount mounts a named volume into the container.
type VolumeMount struct {
	Name      string `json:"name"`
	MountPath string `json:"mountPath"`
}

// Volume attaches a PersistentVolumeClaim to the pod.
type Volume struct {
	Name                  string                       `json:"name"`
	PersistentVolumeClaim *PersistentVolumeClaimSource `json:"persistentVolumeClaim,omitempty"`
}

// PersistentVolumeClaimSource references an existing retained PVC by name.
type PersistentVolumeClaimSource struct {
	ClaimName string `json:"claimName"`
}

// IsValidDNS1123Label reports whether s is a valid Kubernetes DNS-1123 label:
// 1..63 characters, lowercase alphanumeric or '-', starting and ending with an
// alphanumeric character.
func IsValidDNS1123Label(s string) bool {
	if len(s) == 0 || len(s) > maxDNS1123LabelLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isAlnum := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		if i == 0 || i == len(s)-1 {
			if !isAlnum {
				return false
			}
			continue
		}
		if !isAlnum && c != '-' {
			return false
		}
	}
	return true
}

// JobName derives a deterministic, collision-resistant, valid DNS-1123 label
// (<= 63 chars, [a-z0-9-], starts and ends with alphanumeric, no "--" runs)
// for a K8s Job representing (repoSlug, expSlug, runID).
func JobName(repoSlug, expSlug string, runID int64) string {
	digest := shortHash(repoSlug, expSlug, formatIDToken(runID))
	suffix := "-r" + formatIDToken(runID) + "-" + digest
	name := composeJobName(repoSlug, expSlug, suffix, digest)
	domain.Assertf(IsValidDNS1123Label(name) && !strings.Contains(name, "--"),
		"JobName(%q, %q, %d) produced invalid label %q", repoSlug, expSlug, runID, name)
	return name
}

// SeedJobName derives a deterministic DNS-1123 Job name for a single seed
// iteration in loop mode.
func SeedJobName(repoSlug, expSlug string, runID, seed int64) string {
	runTok := formatIDToken(runID)
	seedTok := formatIDToken(seed)
	digest := shortHash(repoSlug, expSlug, runTok, seedTok)
	suffix := "-r" + runTok + "-s" + seedTok + "-" + digest
	name := composeJobName(repoSlug, expSlug, suffix, digest)
	domain.Assertf(IsValidDNS1123Label(name) && !strings.Contains(name, "--"),
		"SeedJobName(%q, %q, %d, %d) produced invalid label %q", repoSlug, expSlug, runID, seed, name)
	return name
}

func composeJobName(repoSlug, expSlug, suffix, digest string) string {
	const prefix = "labexp"
	// If suffix itself would push beyond 63 chars (e.g., two 19-digit int64s),
	// fall back to a compact hash-qualified name that still fits strictly.
	if len(prefix)+len(suffix) > maxDNS1123LabelLen {
		full := prefix + "-" + digest + "-" + shortHash(suffix, digest)
		if len(full) > maxDNS1123LabelLen {
			full = full[:maxDNS1123LabelLen]
			full = strings.TrimRight(full, "-")
		}
		return full
	}

	budget := maxDNS1123LabelLen - len(prefix) - len(suffix)
	repoNorm := normalizeDNS1123Segment(repoSlug)
	expNorm := normalizeDNS1123Segment(expSlug)

	mid := joinBoundedSegments(repoNorm, expNorm, budget-1) // reserve 1 char for leading '-'
	if mid == "" {
		return prefix + suffix
	}
	return prefix + "-" + mid + suffix
}

func joinBoundedSegments(a, b string, budget int) string {
	if budget <= 0 {
		return ""
	}
	if a == "" && b == "" {
		return ""
	}
	if a == "" {
		return trimTruncateSegment(b, budget)
	}
	if b == "" {
		return trimTruncateSegment(a, budget)
	}
	if len(a)+1+len(b) <= budget {
		return a + "-" + b
	}
	if budget < 3 {
		return trimTruncateSegment(a, budget)
	}
	avail := budget - 1 // separating '-'
	aBudget := avail / 2
	bBudget := avail - aBudget
	if len(a) < aBudget {
		bBudget += aBudget - len(a)
		aBudget = len(a)
	} else if len(b) < bBudget {
		aBudget += bBudget - len(b)
		bBudget = len(b)
	}
	aPart := trimTruncateSegment(a, aBudget)
	bPart := trimTruncateSegment(b, bBudget)
	switch {
	case aPart != "" && bPart != "":
		return aPart + "-" + bPart
	case aPart != "":
		return aPart
	default:
		return bPart
	}
}

func normalizeDNS1123Segment(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	lastDash := true // prevents leading '-'
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			b.WriteByte(c)
			lastDash = false
		} else if !lastDash {
			b.WriteByte('-')
			lastDash = true
		}
	}
	return strings.TrimRight(b.String(), "-")
}

func trimTruncateSegment(seg string, maxLen int) string {
	if maxLen <= 0 || seg == "" {
		return ""
	}
	if len(seg) > maxLen {
		seg = seg[:maxLen]
	}
	return strings.Trim(seg, "-")
}

func formatIDToken(v int64) string {
	if v >= 0 {
		return strconv.FormatInt(v, 10)
	}
	// Overflow-safe magnitude for math.MinInt64.
	mag := uint64(-(v + 1)) + 1
	return "n" + strconv.FormatUint(mag, 10)
}

func shortHash(parts ...string) string {
	h := sha256.New()
	for i, p := range parts {
		if i > 0 {
			_, _ = h.Write([]byte{0})
		}
		_, _ = h.Write([]byte(p))
	}
	sum := h.Sum(nil)
	return hex.EncodeToString(sum[:4]) // 8 lowercase hex chars
}

// SanitizeLabelValue normalizes s into a valid Kubernetes label value
// (<= 63 chars, starts and ends with alphanumeric, only [A-Za-z0-9._-]).
func SanitizeLabelValue(s string) string {
	if isValidK8sLabelValue(s) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.'
		if ok {
			b.WriteByte(c)
		} else {
			b.WriteByte('-')
		}
	}
	clean := strings.Trim(b.String(), "-_.")
	if clean == "" {
		return "v" + shortHash(s)
	}
	if len(clean) <= maxLabelValueLen {
		domain.Assert(isValidK8sLabelValue(clean), "sanitized label value must be valid")
		return clean
	}
	h := shortHash(s)
	prefix := strings.TrimRight(clean[:maxLabelValueLen-1-len(h)], "-_.")
	if prefix == "" {
		out := "v" + h
		domain.Assert(isValidK8sLabelValue(out), "hashed label value must be valid")
		return out
	}
	out := prefix + "-" + h
	domain.Assert(isValidK8sLabelValue(out), "truncated label value must be valid")
	return out
}

func isValidK8sLabelValue(s string) bool {
	if len(s) == 0 || len(s) > maxLabelValueLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isAlnum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if i == 0 || i == len(s)-1 {
			if !isAlnum {
				return false
			}
			continue
		}
		if !isAlnum && c != '-' && c != '_' && c != '.' {
			return false
		}
	}
	return true
}

// ContainerArtifactDir returns the artifact directory path inside the Job
// container (under /results when a retained PVC is mounted, or /tmp/labexp
// otherwise).
func ContainerArtifactDir(cfg Options, req runner.Request) string {
	repo := req.Repo.Slug.String()
	exp := req.Experiment.Slug.String()
	runTok := strconv.FormatInt(req.RunID, 10)
	if strings.TrimSpace(cfg.ResultsPVC) != "" {
		return path.Join(ResultsMountPath, repo, exp, runTok)
	}
	return path.Join("/tmp/labexp", repo, exp, runTok)
}

// BuildJobSpec validates inputs and constructs a hardened batch/v1 JobManifest
// together with its canonical JSON encoding ready for `kubectl apply -f -`.
func BuildJobSpec(cfg Options, req runner.Request, resolvedArgv []string, resolvedEnv map[string]string) (JobManifest, []byte, error) {
	if req.Repo.Slug.IsZero() {
		return JobManifest{}, nil, fmt.Errorf("%w: repo.slug is required", runner.ErrInvalidRequest)
	}
	if req.Experiment.Slug.IsZero() {
		return JobManifest{}, nil, fmt.Errorf("%w: experiment.slug is required", runner.ErrInvalidRequest)
	}
	jobName := JobName(req.Repo.Slug.String(), req.Experiment.Slug.String(), req.RunID)
	return buildJobSpecWithName(cfg, req, jobName, resolvedArgv, resolvedEnv)
}

func buildJobSpecWithName(
	cfg Options,
	req runner.Request,
	jobName string,
	resolvedArgv []string,
	resolvedEnv map[string]string,
) (JobManifest, []byte, error) {
	if err := req.Validate(domain.BackendK8s); err != nil {
		return JobManifest{}, nil, err
	}
	if req.Repo.Slug.IsZero() {
		return JobManifest{}, nil, fmt.Errorf("%w: repo.slug is required", runner.ErrInvalidRequest)
	}
	if req.Experiment.Slug.IsZero() {
		return JobManifest{}, nil, fmt.Errorf("%w: experiment.slug is required", runner.ErrInvalidRequest)
	}
	if !IsValidDNS1123Label(jobName) {
		return JobManifest{}, nil, fmt.Errorf("%w: invalid job name %q", runner.ErrInvalidRequest, jobName)
	}
	if len(resolvedArgv) == 0 || strings.TrimSpace(resolvedArgv[0]) == "" {
		return JobManifest{}, nil, fmt.Errorf("%w: resolved argv must be non-empty", runner.ErrInvalidRequest)
	}
	for i, arg := range resolvedArgv {
		if _, err := domain.CleanText("resolved argv", arg, domain.MaxArgLen); err != nil {
			return JobManifest{}, nil, fmt.Errorf("%w: argv[%d]: %v", runner.ErrInvalidRequest, i, err)
		}
	}
	for k, v := range resolvedEnv {
		if k == "" || strings.ContainsAny(k, "=\x00\r\n") {
			return JobManifest{}, nil, fmt.Errorf("%w: invalid env key %q", runner.ErrInvalidRequest, k)
		}
		if _, err := domain.CleanText("resolved env", v, domain.MaxArgLen); err != nil {
			return JobManifest{}, nil, fmt.Errorf("%w: env[%q]: %v", runner.ErrInvalidRequest, k, err)
		}
	}

	ns := strings.TrimSpace(cfg.Namespace)
	if ns == "" {
		ns = DefaultNamespace
	}
	if !IsValidDNS1123Label(ns) {
		return JobManifest{}, nil, fmt.Errorf("%w: namespace %q is not a valid DNS-1123 label", domain.ErrInvalid, ns)
	}

	pvc := strings.TrimSpace(cfg.ResultsPVC)
	if pvc != "" && !isValidDNS1123Subdomain(pvc) {
		return JobManifest{}, nil, fmt.Errorf("%w: results PVC %q is not a valid Kubernetes name", domain.ErrInvalid, pvc)
	}

	otlpEndpoint := strings.TrimSpace(cfg.OTLPEndpoint)
	if otlpEndpoint == "" {
		otlpEndpoint = DefaultOTLPEndpoint
	}
	if _, err := domain.CleanLine("otlp_endpoint", otlpEndpoint, domain.MaxLineLen); err != nil {
		return JobManifest{}, nil, err
	}

	ttl := cfg.TTLSecondsAfterFinished
	if ttl <= 0 {
		ttl = DefaultTTLSecondsAfterFinished
	}

	res := req.Experiment.Spec.Resources
	cpuQty := fmt.Sprintf("%dm", res.EstCPUMillis)
	memReqQty := fmt.Sprintf("%dMi", res.EstMemoryMB)
	memLimQty := fmt.Sprintf("%dMi", res.MaxMemoryMB)

	containerArtDir := ContainerArtifactDir(cfg, req)
	summaryPath := path.Join(containerArtDir, "summary.json")

	envMap := make(map[string]string, len(resolvedEnv)+4)
	maps.Copy(envMap, resolvedEnv)
	envMap["OTEL_EXPORTER_OTLP_ENDPOINT"] = otlpEndpoint
	envMap["OTEL_EXPORTER_OTLP_PROTOCOL"] = DefaultOTLPProtocol
	envMap["LABEXP_ARTIFACT_DIR"] = containerArtDir
	envMap["LABEXP_SUMMARY_PATH"] = summaryPath

	envList := make([]EnvVar, 0, len(envMap))
	for _, k := range slices.Sorted(maps.Keys(envMap)) {
		envList = append(envList, EnvVar{Name: k, Value: envMap[k]})
	}

	labels := map[string]string{
		LabelManagedBy:  "labexp",
		LabelRepo:       SanitizeLabelValue(req.Repo.Slug.String()),
		LabelExperiment: SanitizeLabelValue(req.Experiment.Slug.String()),
		LabelRunID:      strconv.FormatInt(req.RunID, 10),
	}
	podLabels := make(map[string]string, len(labels))
	maps.Copy(podLabels, labels)

	one := int32(1)
	zero := int32(0)
	deadline := int64(res.TimeoutSec)
	runAsNonRoot := true
	runAsUser := DefaultRunAsUser
	runAsGroup := DefaultRunAsGroup
	fsGroup := DefaultRunAsGroup
	allowPrivEsc := false
	automountSA := false

	container := Container{
		Name:       ContainerName,
		Image:      strings.TrimSpace(req.Experiment.Spec.Command.Image),
		Command:    []string{resolvedArgv[0]},
		WorkingDir: strings.TrimSpace(req.Experiment.Spec.Command.WorkDir),
		Env:        envList,
		Resources: ResourceRequirements{
			Requests: ResourceList{
				CPU:    cpuQty,
				Memory: memReqQty,
			},
			Limits: ResourceList{
				CPU:    cpuQty,
				Memory: memLimQty,
			},
		},
		SecurityContext: &ContainerSecurityContext{
			RunAsNonRoot:             &runAsNonRoot,
			RunAsUser:                &runAsUser,
			AllowPrivilegeEscalation: &allowPrivEsc,
			Capabilities:             &Capabilities{Drop: []string{"ALL"}},
			SeccompProfile:           &SeccompProfile{Type: "RuntimeDefault"},
		},
	}
	if len(resolvedArgv) > 1 {
		container.Args = slices.Clone(resolvedArgv[1:])
	}

	var volumes []Volume
	if pvc != "" {
		container.VolumeMounts = []VolumeMount{
			{
				Name:      ResultsVolumeName,
				MountPath: ResultsMountPath,
			},
		}
		volumes = []Volume{
			{
				Name: ResultsVolumeName,
				PersistentVolumeClaim: &PersistentVolumeClaimSource{
					ClaimName: pvc,
				},
			},
		}
	}

	manifest := JobManifest{
		APIVersion: "batch/v1",
		Kind:       "Job",
		Metadata: ObjectMeta{
			Name:      jobName,
			Namespace: ns,
			Labels:    labels,
		},
		Spec: JobSpec{
			Parallelism:             &one,
			Completions:             &one,
			BackoffLimit:            &zero,
			ActiveDeadlineSeconds:   &deadline,
			TTLSecondsAfterFinished: &ttl,
			Template: PodTemplateSpec{
				Metadata: ObjectMeta{
					Labels: podLabels,
				},
				Spec: PodSpec{
					RestartPolicy:                "Never",
					AutomountServiceAccountToken: &automountSA,
					SecurityContext: &PodSecurityContext{
						RunAsNonRoot:   &runAsNonRoot,
						RunAsUser:      &runAsUser,
						RunAsGroup:     &runAsGroup,
						FSGroup:        &fsGroup,
						SeccompProfile: &SeccompProfile{Type: "RuntimeDefault"},
					},
					Containers: []Container{container},
					Volumes:    volumes,
				},
			},
		},
	}

	// Design-by-contract postcondition assertions on every generated Job manifest.
	assertJobManifestInvariants(manifest, res.TimeoutSec)

	raw, err := json.Marshal(manifest)
	if err != nil {
		return JobManifest{}, nil, fmt.Errorf("marshal k8s job manifest: %w", err)
	}
	return manifest, raw, nil
}

func assertJobManifestInvariants(m JobManifest, expectedTimeoutSec int) {
	domain.Assert(m.APIVersion == "batch/v1" && m.Kind == "Job", "manifest must be a batch/v1 Job")
	domain.Assert(IsValidDNS1123Label(m.Metadata.Name), "job name must be a valid DNS-1123 label")
	domain.Assert(IsValidDNS1123Label(m.Metadata.Namespace), "job namespace must be a valid DNS-1123 label")
	domain.Assert(m.Spec.BackoffLimit != nil && *m.Spec.BackoffLimit == 0, "job backoffLimit must always be 0")
	domain.Assert(m.Spec.ActiveDeadlineSeconds != nil && *m.Spec.ActiveDeadlineSeconds == int64(expectedTimeoutSec),
		"job activeDeadlineSeconds must match resource timeout_sec")
	domain.Assert(m.Spec.TTLSecondsAfterFinished != nil && *m.Spec.TTLSecondsAfterFinished > 0,
		"job ttlSecondsAfterFinished must be positive")
	domain.Assert(m.Spec.Parallelism != nil && *m.Spec.Parallelism == 1 &&
		m.Spec.Completions != nil && *m.Spec.Completions == 1,
		"job parallelism and completions must be 1")
	domain.Assert(m.Spec.Template.Spec.RestartPolicy == "Never", "pod restartPolicy must be Never")

	psc := m.Spec.Template.Spec.SecurityContext
	domain.Assert(psc != nil && psc.RunAsNonRoot != nil && *psc.RunAsNonRoot &&
		psc.RunAsUser != nil && *psc.RunAsUser > 0 &&
		psc.SeccompProfile != nil && psc.SeccompProfile.Type == "RuntimeDefault",
		"pod securityContext must enforce non-root and RuntimeDefault seccomp")

	domain.Assert(len(m.Spec.Template.Spec.Containers) == 1, "job pod must have exactly one container")
	c := m.Spec.Template.Spec.Containers[0]
	csc := c.SecurityContext
	domain.Assert(csc != nil &&
		csc.RunAsNonRoot != nil && *csc.RunAsNonRoot &&
		csc.RunAsUser != nil && *csc.RunAsUser > 0 &&
		csc.AllowPrivilegeEscalation != nil && !*csc.AllowPrivilegeEscalation &&
		csc.Capabilities != nil && slices.Contains(csc.Capabilities.Drop, "ALL") &&
		csc.SeccompProfile != nil && csc.SeccompProfile.Type == "RuntimeDefault",
		"container securityContext must enforce hardened non-root settings")

	domain.Assert(c.Resources.Requests.CPU != "" && c.Resources.Requests.Memory != "" &&
		c.Resources.Limits.CPU != "" && c.Resources.Limits.Memory != "",
		"container must define explicit cpu and memory requests and limits")

	var hasOTLP, hasProto, hasArtDir, hasSummary bool
	for _, ev := range c.Env {
		switch ev.Name {
		case "OTEL_EXPORTER_OTLP_ENDPOINT":
			hasOTLP = ev.Value != ""
		case "OTEL_EXPORTER_OTLP_PROTOCOL":
			hasProto = ev.Value == DefaultOTLPProtocol
		case "LABEXP_ARTIFACT_DIR":
			hasArtDir = ev.Value != ""
		case "LABEXP_SUMMARY_PATH":
			hasSummary = ev.Value != ""
		}
	}
	domain.Assert(hasOTLP && hasProto && hasArtDir && hasSummary,
		"container env must include OTLP and LABEXP artifact/summary variables")

	for _, lbls := range []map[string]string{m.Metadata.Labels, m.Spec.Template.Metadata.Labels} {
		domain.Assert(lbls[LabelManagedBy] == "labexp" &&
			isValidK8sLabelValue(lbls[LabelRepo]) &&
			isValidK8sLabelValue(lbls[LabelExperiment]) &&
			isValidK8sLabelValue(lbls[LabelRunID]),
			"job and pod labels must include valid labexp ownership labels")
	}
}

func isValidDNS1123Subdomain(s string) bool {
	if len(s) == 0 || len(s) > 253 {
		return false
	}
	for label := range strings.SplitSeq(s, ".") {
		if !IsValidDNS1123Label(label) {
			return false
		}
	}
	return true
}
