package scenario

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/runner/k8s"
	"gopkg.in/yaml.v3"
)

const (
	ownerLabel     = "labexp.io/scenario-owner"
	roleLabel      = "labexp.io/scenario-role"
	driverLabel    = "labexp.io/scenario-driver"
	internalPrefix = "labexp-scenario-"
	maxSetupBytes  = 8 << 20
	pollInterval   = time.Second
)

var (
	dnsLabel   = regexp.MustCompile("^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$")
	objectName = regexp.MustCompile("^[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?$")
)

// KubernetesOptions configures the isolated Kubernetes provider.
type KubernetesOptions struct {
	Kubectl       k8s.Kubectl
	PrometheusURL string
}

type KubernetesBackend struct {
	kubectl    k8s.Kubectl
	prometheus *url.URL
}

func NewKubernetesBackend(opts KubernetesOptions) (*KubernetesBackend, error) {
	if opts.Kubectl == nil {
		return nil, errors.New("scenario kubectl is required")
	}
	backend := &KubernetesBackend{kubectl: opts.Kubectl}
	if opts.PrometheusURL != "" {
		u, err := url.Parse(opts.PrometheusURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
			u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return nil, errors.New("scenario Prometheus URL must be an HTTP(S) base URL")
		}
		backend.prometheus = u.JoinPath("api/v1/query")
	}
	return backend, nil
}

type kubeMetadata struct {
	Name              string
	UID               string
	Labels            map[string]string
	DeletionTimestamp *string
}

type kubeSession struct {
	backend      *KubernetesBackend
	scope        Scope
	owner        string
	namespaceUID string
	ready        []readyTarget
	drivers      []*driverState
	output       io.Writer
	faultID      int
	scaling      map[string]int
}

type readyTarget struct {
	resource string
	name     string
	rollout  bool
}

var _ Backend = (*KubernetesBackend)(nil)
var _ Session = (*kubeSession)(nil)

func (b *KubernetesBackend) Open(ctx context.Context, scope Scope) (Session, error) {
	if scope.RunID <= 0 || !dnsLabel.MatchString(scope.Namespace) {
		return nil, errors.New("scenario requires a valid run ID and namespace")
	}
	if err := scope.Resources.Validate(); err != nil {
		return nil, err
	}
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return nil, err
	}
	s := &kubeSession{backend: b, scope: scope, owner: hex.EncodeToString(token[:]), scaling: make(map[string]int)}
	body, err := json.Marshal(map[string]any{
		"apiVersion": "v1", "kind": "Namespace",
		"metadata": map[string]any{
			"name": scope.Namespace,
			"labels": map[string]string{
				ownerLabel:                           s.owner,
				k8s.LabelRunID:                       strconv.FormatInt(scope.RunID, 10),
				"pod-security.kubernetes.io/enforce": "restricted",
			},
		},
	})
	if err != nil {
		return nil, err
	}
	result, _, err := b.kubectl.Run(ctx, body, "create", "-f", "-", "-o", "json")
	if err != nil {
		// A lost response can leave a namespace behind. Teardown checks the
		// random ownership label before deleting anything.
		return s, err
	}
	var created struct{ Metadata kubeMetadata }
	if err := json.Unmarshal(result, &created); err != nil {
		return s, fmt.Errorf("decode created namespace: %w", err)
	}
	if created.Metadata.Name != scope.Namespace || created.Metadata.UID == "" ||
		created.Metadata.Labels[ownerLabel] != s.owner {
		return s, errors.New("created namespace did not confirm run ownership")
	}
	s.namespaceUID = created.Metadata.UID
	if err := s.installResourceLimits(ctx); err != nil {
		return s, err
	}
	return s, nil
}

func (s *kubeSession) installResourceLimits(ctx context.Context) error {
	resources := s.scope.Resources
	cpu := strconv.Itoa(resources.EstCPUMillis) + "m"
	requestMemory := strconv.Itoa(resources.EstMemoryMB) + "Mi"
	limitMemory := strconv.Itoa(resources.MaxMemoryMB) + "Mi"
	defaultCPU := strconv.Itoa(min(100, max(1, resources.EstCPUMillis/20))) + "m"
	defaultRequestMemory := strconv.Itoa(min(64, max(1, resources.EstMemoryMB/20))) + "Mi"
	defaultLimitMemory := strconv.Itoa(min(128, max(1, resources.MaxMemoryMB/20))) + "Mi"
	objects := []map[string]any{
		{
			"apiVersion": "v1", "kind": "ResourceQuota",
			"metadata": map[string]string{"name": internalPrefix + "quota", "namespace": s.scope.Namespace},
			"spec": map[string]any{"hard": map[string]string{
				"requests.cpu": cpu, "limits.cpu": cpu,
				"requests.memory": requestMemory, "limits.memory": limitMemory,
			}},
		},
		{
			"apiVersion": "v1", "kind": "LimitRange",
			"metadata": map[string]string{"name": internalPrefix + "limits", "namespace": s.scope.Namespace},
			"spec": map[string]any{"limits": []map[string]any{{
				"type":           "Container",
				"defaultRequest": map[string]string{"cpu": defaultCPU, "memory": defaultRequestMemory},
				"default":        map[string]string{"cpu": defaultCPU, "memory": defaultLimitMemory},
			}}},
		},
	}
	body, err := json.Marshal(map[string]any{"apiVersion": "v1", "kind": "List", "items": objects})
	if err != nil {
		return err
	}
	_, err = s.run(ctx, body, "create", "-f", "-")
	return err
}

func (s *kubeSession) namespace(ctx context.Context) (kubeMetadata, error) {
	var result struct{ Metadata kubeMetadata }
	out, _, err := s.backend.kubectl.Run(ctx, nil, "get", "namespace", s.scope.Namespace, "--ignore-not-found", "-o", "json")
	if err != nil || len(out) == 0 {
		return result.Metadata, err
	}
	if err := json.Unmarshal(out, &result); err != nil {
		return kubeMetadata{}, err
	}
	meta := result.Metadata
	if meta.Name != s.scope.Namespace || meta.UID == "" || meta.Labels[ownerLabel] != s.owner ||
		(s.namespaceUID != "" && meta.UID != s.namespaceUID) {
		return kubeMetadata{}, nil
	}
	return meta, nil
}

func (s *kubeSession) run(ctx context.Context, body []byte, args ...string) ([]byte, error) {
	meta, err := s.namespace(ctx)
	if err != nil {
		return nil, err
	}
	if meta.UID == "" || meta.DeletionTimestamp != nil {
		return nil, errors.New("scenario no longer owns an active namespace")
	}
	out, _, err := s.backend.kubectl.Run(ctx, body, append([]string{"--namespace", s.scope.Namespace}, args...)...)
	return out, err
}

func (s *kubeSession) Teardown(ctx context.Context) error {
	meta, err := s.namespace(ctx)
	if err != nil || meta.UID == "" || meta.DeletionTimestamp != nil {
		return err
	}
	// Use a UID precondition so a recreated namespace cannot be deleted.
	return s.deleteUID(ctx, "/api/v1/namespaces/"+s.scope.Namespace, meta.UID)
}

func (s *kubeSession) deleteUID(ctx context.Context, path, uid string) error {
	body, err := json.Marshal(map[string]any{
		"apiVersion": "v1", "kind": "DeleteOptions",
		"preconditions":     map[string]string{"uid": uid},
		"propagationPolicy": "Background",
	})
	if err != nil {
		return err
	}
	_, stderr, err := s.backend.kubectl.Run(ctx, body, "delete", "--raw", path, "-f", "-")
	if err != nil && !strings.Contains(string(stderr), "(NotFound)") {
		return err
	}
	return nil
}

func (s *kubeSession) Deploy(ctx context.Context, setup domain.ScenarioSetup) error {
	body, err := s.readSetup(ctx, setup)
	if err != nil {
		return err
	}
	objects, targets, err := s.validateSetup(body)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(map[string]any{"apiVersion": "v1", "kind": "List", "items": objects})
	if err != nil {
		return err
	}
	if _, err = s.run(ctx, payload, "create", "-f", "-"); err != nil {
		return err
	}
	s.ready = targets
	return nil
}

func (s *kubeSession) readSetup(ctx context.Context, setup domain.ScenarioSetup) (string, error) {
	if (setup.ManifestPath == "") == (setup.KustomizeRef == "") {
		return "", errors.New("scenario setup requires exactly one local manifest or Kustomize directory")
	}
	if setup.KustomizeRef != "" {
		path, err := filepath.Abs(setup.KustomizeRef)
		if err != nil {
			return "", err
		}
		info, err := os.Stat(path)
		if err != nil {
			return "", err
		}
		if !info.IsDir() {
			return "", errors.New("Kustomize reference must be a local directory")
		}
		out, _, err := s.backend.kubectl.Run(ctx, nil, "kustomize", path)
		return string(out), err
	}
	// Reject named pipes and other non-regular files before opening the input.
	info, err := os.Stat(setup.ManifestPath)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("scenario manifest must be a regular file")
	}
	file, err := os.Open(setup.ManifestPath)
	if err != nil {
		return "", err
	}
	defer file.Close()
	body, err := io.ReadAll(io.LimitReader(file, maxSetupBytes+1))
	return string(body), err
}

func (s *kubeSession) validateSetup(body string) ([]map[string]any, []readyTarget, error) {
	if len(body) > maxSetupBytes {
		return nil, nil, errors.New("scenario setup exceeds the manifest size limit")
	}
	decoder := yaml.NewDecoder(strings.NewReader(body))
	var objects []map[string]any
	var targets []readyTarget
	for {
		var object map[string]any
		err := decoder.Decode(&object)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, nil, fmt.Errorf("decode scenario setup: %w", err)
		}
		if len(object) == 0 {
			continue
		}
		target, err := s.validateObject(object)
		if err != nil {
			return nil, nil, err
		}
		objects = append(objects, object)
		if target.resource != "" {
			targets = append(targets, target)
		}
	}
	if len(targets) == 0 {
		return nil, nil, errors.New("scenario setup requires at least one supported workload")
	}
	return objects, targets, nil
}

func nested(object map[string]any, key string) map[string]any {
	child, _ := object[key].(map[string]any)
	return child
}

func (s *kubeSession) validateObject(object map[string]any) (readyTarget, error) {
	meta := nested(object, "metadata")
	name, _ := meta["name"].(string)
	if !objectName.MatchString(name) || strings.HasPrefix(name, internalPrefix) ||
		meta["generateName"] != nil || meta["ownerReferences"] != nil || meta["finalizers"] != nil {
		return readyTarget{}, fmt.Errorf("scenario setup object has invalid metadata for %q", name)
	}
	if ns := meta["namespace"]; ns != nil && ns != "" && ns != s.scope.Namespace {
		return readyTarget{}, fmt.Errorf("scenario setup object %q references a different namespace", name)
	}
	meta["namespace"] = s.scope.Namespace
	s.markWorkload(meta)
	spec := nested(object, "spec")
	switch [2]any{object["apiVersion"], object["kind"]} {
	case [2]any{"v1", "ConfigMap"}:
		return readyTarget{}, nil
	case [2]any{"v1", "Secret"}:
		if object["type"] == "kubernetes.io/service-account-token" {
			return readyTarget{}, errors.New("scenario setup cannot create service account tokens")
		}
		return readyTarget{}, nil
	case [2]any{"v1", "Service"}:
		serviceType := spec["type"]
		if (serviceType != nil && serviceType != "ClusterIP") || spec["externalIPs"] != nil || spec["externalName"] != nil ||
			len(nested(spec, "selector")) == 0 {
			return readyTarget{}, fmt.Errorf("scenario service %q must select pods through a ClusterIP", name)
		}
		return readyTarget{}, nil
	case [2]any{"v1", "Pod"}:
		return readyTarget{resource: "pod", name: name}, confinePod(spec)
	case [2]any{"apps/v1", "Deployment"}, [2]any{"apps/v1", "StatefulSet"}:
		template := nested(spec, "template")
		podMeta := nested(template, "metadata")
		if podMeta == nil && template != nil {
			podMeta = make(map[string]any)
			template["metadata"] = podMeta
		}
		if podMeta == nil || podMeta["ownerReferences"] != nil || podMeta["finalizers"] != nil || spec["volumeClaimTemplates"] != nil {
			return readyTarget{}, fmt.Errorf("scenario workload %q has unsupported pod metadata or storage", name)
		}
		s.markWorkload(podMeta)
		kind := strings.ToLower(object["kind"].(string))
		return readyTarget{resource: kind, name: name, rollout: true}, confinePod(nested(template, "spec"))
	default:
		return readyTarget{}, fmt.Errorf("scenario setup object %q has unsupported API version or kind", name)
	}
}

func (s *kubeSession) markWorkload(meta map[string]any) {
	labels := nested(meta, "labels")
	if labels == nil {
		labels = make(map[string]any)
		meta["labels"] = labels
	}
	labels[ownerLabel] = s.owner
	labels[roleLabel] = "sut"
	delete(labels, driverLabel)
}

func confinePod(spec map[string]any) error {
	if spec == nil {
		return errors.New("scenario workload requires a pod spec")
	}
	spec["automountServiceAccountToken"] = false
	spec["enableServiceLinks"] = false
	for _, key := range []string{"nodeName", "serviceAccountName", "serviceAccount", "priorityClassName",
		"resourceClaims", "runtimeClassName", "schedulerName"} {
		if spec[key] != nil {
			return fmt.Errorf("scenario workload cannot set %s", key)
		}
	}
	if volumes, ok := spec["volumes"].([]any); ok {
		for _, raw := range volumes {
			volume, ok := raw.(map[string]any)
			if !ok {
				return errors.New("scenario workload volume must be an object")
			}
			for key := range volume {
				switch key {
				case "name", "configMap", "secret", "emptyDir", "downwardAPI":
				default:
					return fmt.Errorf("scenario workload volume source %q is unsupported", key)
				}
			}
		}
	}
	return nil
}

func (s *kubeSession) WaitReady(ctx context.Context) error {
	for _, target := range s.ready {
		resource := target.resource + "/" + target.name
		for {
			var args []string
			if target.rollout {
				args = []string{"rollout", "status", resource, "--timeout=5s"}
			} else {
				args = []string{"wait", "--for=condition=Ready", resource, "--timeout=5s"}
			}
			_, err := s.run(ctx, nil, args...)
			if err == nil {
				break
			}
			if ctx.Err() != nil {
				return errors.Join(ctx.Err(), err)
			}
			if !strings.Contains(err.Error(), "timed out waiting for the condition") {
				return err
			}
		}
	}
	return nil
}

type driverState struct {
	name     string
	job      string
	label    string
	signaled bool
	logged   bool
}

type kubePod struct {
	Metadata kubeMetadata
	Status   struct {
		Phase             string
		ContainerStatuses []struct {
			Name  string
			State struct {
				Running    *struct{}
				Terminated *struct{ ExitCode *int }
			}
		}
	}
}

func (s *kubeSession) StartDrivers(ctx context.Context, drivers []domain.ScenarioDriver, output io.Writer) error {
	s.output = output
	for i, driver := range drivers {
		label := strconv.Itoa(i)
		state := &driverState{name: driver.Name, label: label, job: internalPrefix + "driver-" + label}
		body, err := s.driverManifest(state, driver, len(drivers))
		if err != nil {
			return err
		}
		s.drivers = append(s.drivers, state)
		if _, err := s.run(ctx, body, "create", "-f", "-"); err != nil {
			return fmt.Errorf("create driver %q: %w", driver.Name, err)
		}
	}
	for _, driver := range s.drivers {
		for {
			pod, err := s.driverPod(ctx, driver)
			if err != nil {
				return err
			}
			if running, exit := driverStatus(pod); running || exit != nil {
				break
			}
			if err := waitUntil(ctx, time.Now().Add(pollInterval)); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *kubeSession) driverManifest(state *driverState, driver domain.ScenarioDriver, count int) ([]byte, error) {
	labels := map[string]string{
		ownerLabel: s.owner, roleLabel: "driver", driverLabel: state.label,
		k8s.LabelRunID: strconv.FormatInt(s.scope.RunID, 10),
	}
	env := make([]k8s.EnvVar, 0, len(driver.Env))
	for _, key := range slices.Sorted(maps.Keys(driver.Env)) {
		if key == "LABEXP_STOP_FILE" && s.scope.GracefulDrivers {
			return nil, errors.New("LABEXP_STOP_FILE is reserved for timed scenario drivers")
		}
		env = append(env, k8s.EnvVar{Name: key, Value: literalValue(driver.Env[key])})
	}
	argv := slices.Clone(driver.Argv)
	for i := range argv {
		argv[i] = literalValue(argv[i])
	}
	mounts := []k8s.VolumeMount{{Name: k8s.ResultsVolumeName, MountPath: k8s.ResultsMountPath}}
	volumes := []map[string]any{{"name": k8s.ResultsVolumeName, "emptyDir": map[string]any{}}}
	if s.scope.GracefulDrivers {
		env = append(env, k8s.EnvVar{Name: "LABEXP_STOP_FILE", Value: "/labexp-control/stop"})
		argv = append([]string{"/bin/sh", "-c", literalValue(superviseDriver), "labexp-driver"}, argv...)
		mounts = append(mounts, k8s.VolumeMount{Name: "labexp-control", MountPath: "/labexp-control"})
		volumes = append(volumes, map[string]any{"name": "labexp-control", "emptyDir": map[string]any{}})
	}
	cpu := strconv.Itoa(max(1, s.scope.Resources.EstCPUMillis/2/count)) + "m"
	requestMemory := strconv.Itoa(max(1, s.scope.Resources.EstMemoryMB/2/count)) + "Mi"
	limitMemory := strconv.Itoa(max(1, s.scope.Resources.MaxMemoryMB/2/count)) + "Mi"
	meta := k8s.ObjectMeta{Name: state.job, Namespace: s.scope.Namespace, Labels: labels}
	seccomp := &k8s.SeccompProfile{Type: "RuntimeDefault"}
	type podSpec struct {
		k8s.PodSpec
		Volumes []map[string]any `json:"volumes"`
	}
	type podTemplate struct {
		Metadata k8s.ObjectMeta `json:"metadata"`
		Spec     podSpec        `json:"spec"`
	}
	type jobSpec struct {
		k8s.JobSpec
		Template podTemplate `json:"template"`
	}
	return json.Marshal(map[string]any{
		"apiVersion": "batch/v1", "kind": "Job", "metadata": meta,
		"spec": jobSpec{
			JobSpec: k8s.JobSpec{
				BackoffLimit: new(int32(0)), Parallelism: new(int32(1)), Completions: new(int32(1)),
				ActiveDeadlineSeconds: new(int64(s.scope.Resources.TimeoutSec)),
			},
			Template: podTemplate{
				Metadata: k8s.ObjectMeta{Labels: labels},
				Spec: podSpec{
					PodSpec: k8s.PodSpec{
						RestartPolicy: "Never", AutomountServiceAccountToken: new(false),
						SecurityContext: &k8s.PodSecurityContext{
							RunAsNonRoot: new(true), RunAsUser: new(k8s.DefaultRunAsUser),
							RunAsGroup: new(k8s.DefaultRunAsGroup), FSGroup: new(k8s.DefaultRunAsGroup),
							SeccompProfile: seccomp,
						},
						Containers: []k8s.Container{{
							Name: k8s.ContainerName, Image: driver.Image, Command: argv, Env: env,
							Resources: k8s.ResourceRequirements{
								Requests: k8s.ResourceList{CPU: cpu, Memory: requestMemory},
								Limits:   k8s.ResourceList{CPU: cpu, Memory: limitMemory},
							},
							SecurityContext: &k8s.ContainerSecurityContext{
								AllowPrivilegeEscalation: new(false),
								Capabilities:             &k8s.Capabilities{Drop: []string{"ALL"}},
							},
							VolumeMounts: mounts,
						}},
					},
					Volumes: volumes,
				},
			},
		},
	})
}

// Escape kubelet's $(VAR) expansion to preserve the rendered command and env.
func literalValue(value string) string {
	return strings.ReplaceAll(value, "$", "$$")
}

func (s *kubeSession) driverPod(ctx context.Context, driver *driverState) (*kubePod, error) {
	out, err := s.run(ctx, nil, "get", "pods",
		"--selector="+ownerLabel+"="+s.owner+","+roleLabel+"=driver,"+driverLabel+"="+driver.label, "-o", "json")
	if err != nil {
		return nil, err
	}
	var list struct{ Items []kubePod }
	if err := json.Unmarshal(out, &list); err != nil {
		return nil, err
	}
	var pod *kubePod
	for i := range list.Items {
		item := &list.Items[i]
		labels := item.Metadata.Labels
		if labels[ownerLabel] != s.owner || labels[roleLabel] != "driver" || labels[driverLabel] != driver.label {
			continue
		}
		if !dnsLabel.MatchString(item.Metadata.Name) || pod != nil {
			return nil, fmt.Errorf("driver %q returned invalid or ambiguous pods", driver.name)
		}
		pod = item
	}
	return pod, nil
}

func driverStatus(pod *kubePod) (running bool, exit *int) {
	if pod == nil {
		return false, nil
	}
	for _, container := range pod.Status.ContainerStatuses {
		if container.Name != k8s.ContainerName {
			continue
		}
		if container.State.Terminated != nil {
			return false, container.State.Terminated.ExitCode
		}
		return container.State.Running != nil, nil
	}
	return false, nil
}

// Timed drivers can watch LABEXP_STOP_FILE and exit after flushing results.
// The supervisor also sends TERM to its child after a short grace period,
// then preserves the driver's exit status for Kubernetes to report.
const superviseDriver = `
"$@" &
driver=$!
trap 'kill -TERM "$driver" 2>/dev/null || :' TERM
(
    while [ ! -f /labexp-control/stop ]; do
        sleep 1
    done
    sleep 2
    kill -TERM "$driver" 2>/dev/null || :
) &
monitor=$!
wait "$driver"
status=$?
kill "$monitor" 2>/dev/null || :
wait "$monitor" 2>/dev/null || :
exit "$status"
`

const requestDriverStop = ": > /labexp-control/stop"

func (s *kubeSession) FinishDrivers(ctx context.Context, gracefulStop bool) (map[string]int, error) {
	exits := make(map[string]int, len(s.drivers))
	for len(exits) < len(s.drivers) {
		for _, driver := range s.drivers {
			if _, done := exits[driver.name]; done {
				continue
			}
			pod, err := s.driverPod(ctx, driver)
			if err != nil {
				return nil, err
			}
			running, exit := driverStatus(pod)
			if exit != nil {
				exits[driver.name] = *exit
				if err := s.driverLogs(ctx, driver, pod); err != nil {
					return nil, err
				}
			}
			if gracefulStop && running && !driver.signaled {
				_, err := s.run(ctx, nil, "exec", pod.Metadata.Name, "-c", k8s.ContainerName, "--", "/bin/sh", "-c", requestDriverStop)
				if err != nil {
					// Natural completion can race with the signal request.
					current, statusErr := s.driverPod(ctx, driver)
					if _, terminated := driverStatus(current); terminated == nil {
						return nil, fmt.Errorf("gracefully stop driver %q: %w", driver.name, errors.Join(err, statusErr))
					}
				}
				driver.signaled = true
			}
		}
		if len(exits) < len(s.drivers) {
			if err := waitUntil(ctx, time.Now().Add(pollInterval)); err != nil {
				return nil, err
			}
		}
	}
	return exits, nil
}

func (s *kubeSession) driverLogs(ctx context.Context, driver *driverState, pod *kubePod) error {
	if driver.logged || pod == nil || s.output == nil {
		return nil
	}
	out, err := s.run(ctx, nil, "logs", pod.Metadata.Name, "-c", k8s.ContainerName, "--limit-bytes=1048576")
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(s.output, "\n--- %s ---\n%s", driver.name, out); err != nil {
		return err
	}
	driver.logged = true
	return nil
}

func (s *kubeSession) StopDrivers(ctx context.Context) error {
	var errs []error
	for _, driver := range s.drivers {
		pod, err := s.driverPod(ctx, driver)
		errs = append(errs, err)
		running, exit := driverStatus(pod)
		if running || exit != nil {
			errs = append(errs, s.driverLogs(ctx, driver, pod))
		}
		errs = append(errs, s.deleteOwned(ctx, "jobs", driver.job, "/apis/batch/v1"))
	}
	return errors.Join(errs...)
}

func (s *kubeSession) deleteOwned(ctx context.Context, kind, name, group string) error {
	out, err := s.run(ctx, nil, "get", kind, name, "--ignore-not-found", "-o", "json")
	if err != nil || len(out) == 0 {
		return err
	}
	var object struct{ Metadata kubeMetadata }
	if err := json.Unmarshal(out, &object); err != nil {
		return err
	}
	meta := object.Metadata
	if meta.Name != name || meta.Labels[ownerLabel] != s.owner || meta.UID == "" {
		return fmt.Errorf("scenario does not own %s %q", kind, name)
	}
	return s.deleteUID(ctx, group+"/namespaces/"+s.scope.Namespace+"/"+kind+"/"+name, meta.UID)
}

type kubeTarget struct {
	Kind     string
	Metadata kubeMetadata
	Spec     struct{ Replicas *int }
}

func (s *kubeSession) targets(ctx context.Context, resources, selector string) ([]kubeTarget, error) {
	out, err := s.run(ctx, nil, "get", resources,
		"--selector="+ownerLabel+"="+s.owner+","+roleLabel+"=sut,"+selector, "-o", "json")
	if err != nil {
		return nil, err
	}
	var list struct{ Items []kubeTarget }
	if err := json.Unmarshal(out, &list); err != nil {
		return nil, err
	}
	var selected []kubeTarget
	for _, item := range list.Items {
		meta := item.Metadata
		if meta.Labels[ownerLabel] != s.owner || meta.Labels[roleLabel] != "sut" {
			continue
		}
		if !objectName.MatchString(meta.Name) || meta.UID == "" {
			return nil, errors.New("scenario target returned invalid identity")
		}
		selected = append(selected, item)
	}
	if len(selected) == 0 {
		return nil, errors.New("scenario selector matched no owned workloads")
	}
	return selected, nil
}

func (s *kubeSession) ApplyFault(ctx context.Context, fault domain.ScenarioFault) (Rollback, error) {
	selector := strings.TrimSpace(fault.Selector)
	if selector == "" {
		return nil, errors.New("scenario fault requires a selector")
	}
	switch fault.Action {
	case domain.FaultK8sPodDelete:
		targets, err := s.targets(ctx, "pods", selector)
		if err != nil {
			return nil, err
		}
		for _, target := range targets {
			if err := s.deleteUID(ctx, "/api/v1/namespaces/"+s.scope.Namespace+"/pods/"+target.Metadata.Name, target.Metadata.UID); err != nil {
				return nil, err
			}
		}
		return nil, nil
	case domain.FaultK8sNetpolIsolate:
		return s.isolate(ctx, selector)
	case domain.FaultK8sScale:
		if fault.Replicas == nil || *fault.Replicas < 0 || int64(*fault.Replicas) > math.MaxInt32 {
			return nil, errors.New("scenario scale fault requires a valid replica count")
		}
		return s.scale(ctx, selector, *fault.Replicas)
	default:
		return nil, fmt.Errorf("unknown scenario fault %q", fault.Action)
	}
}

func (s *kubeSession) isolate(ctx context.Context, selector string) (Rollback, error) {
	// Translate the simple equality selector to a NetworkPolicy pod selector.
	labels := map[string]string{ownerLabel: s.owner, roleLabel: "sut"}
	for part := range strings.SplitSeq(selector, ",") {
		key, value, ok := strings.Cut(strings.TrimSpace(part), "=")
		key, value = strings.TrimSpace(key), strings.TrimSpace(strings.TrimPrefix(value, "="))
		if !ok || key == "" || strings.ContainsAny(key, "!() \t") || strings.ContainsAny(value, "=() \t") {
			return nil, errors.New("network isolation requires a comma-separated equality selector")
		}
		if current, exists := labels[key]; exists && current != value {
			return nil, fmt.Errorf("conflicting network isolation selector for %q", key)
		}
		labels[key] = value
	}
	if _, err := s.targets(ctx, "pods", selector); err != nil {
		return nil, err
	}
	s.faultID++
	name := internalPrefix + "netpol-" + strconv.Itoa(s.faultID)
	body, err := json.Marshal(map[string]any{
		"apiVersion": "networking.k8s.io/v1", "kind": "NetworkPolicy",
		"metadata": map[string]any{
			"name": name, "namespace": s.scope.Namespace, "labels": map[string]string{ownerLabel: s.owner},
		},
		"spec": map[string]any{
			"podSelector": map[string]any{"matchLabels": labels},
			"policyTypes": []string{"Ingress", "Egress"},
		},
	})
	if err != nil {
		return nil, err
	}
	rollback := func(ctx context.Context) error {
		return s.deleteOwned(ctx, "networkpolicies", name, "/apis/networking.k8s.io/v1")
	}
	_, err = s.run(ctx, body, "create", "-f", "-")
	return rollback, err
}

func (s *kubeSession) scale(ctx context.Context, selector string, count int) (Rollback, error) {
	targets, err := s.targets(ctx, "deployments,statefulsets", selector)
	if err != nil {
		return nil, err
	}
	for _, target := range targets {
		if (target.Kind != "Deployment" && target.Kind != "StatefulSet") || target.Spec.Replicas == nil {
			return nil, errors.New("scenario scale target is missing a supported kind or replica count")
		}
		if s.scaling[target.Metadata.UID] != 0 {
			return nil, fmt.Errorf("scale fault already active for %q", target.Metadata.Name)
		}
	}
	s.faultID++
	faultID := s.faultID
	var changed []kubeTarget
	rollback := func(ctx context.Context) error {
		var errs []error
		for _, target := range slices.Backward(changed) {
			uid := target.Metadata.UID
			if s.scaling[uid] != faultID {
				continue
			}
			err := s.patchReplicas(ctx, target, count, *target.Spec.Replicas)
			if err != nil {
				// The initial patch can fail after its response is lost,
				// or fail before making a change. Check the present state.
				current, readErr := s.replicaCount(ctx, target)
				if readErr != nil || current == nil || *current != *target.Spec.Replicas {
					errs = append(errs, errors.Join(err, readErr))
					continue
				}
			}
			delete(s.scaling, uid)
		}
		return errors.Join(errs...)
	}
	for _, target := range targets {
		changed = append(changed, target)
		s.scaling[target.Metadata.UID] = faultID
		if err := s.patchReplicas(ctx, target, *target.Spec.Replicas, count); err != nil {
			return rollback, err
		}
	}
	return rollback, nil
}

func (s *kubeSession) patchReplicas(ctx context.Context, target kubeTarget, previous, next int) error {
	patch, err := json.Marshal([]map[string]any{
		{"op": "test", "path": "/metadata/uid", "value": target.Metadata.UID},
		{"op": "test", "path": "/spec/replicas", "value": previous},
		{"op": "replace", "path": "/spec/replicas", "value": next},
	})
	if err != nil {
		return err
	}
	_, err = s.run(ctx, nil, "patch", strings.ToLower(target.Kind), target.Metadata.Name, "--type=json", "-p", string(patch))
	return err
}

func (s *kubeSession) replicaCount(ctx context.Context, target kubeTarget) (*int, error) {
	out, err := s.run(ctx, nil, "get", strings.ToLower(target.Kind), target.Metadata.Name, "-o", "json")
	if err != nil {
		return nil, err
	}
	var current kubeTarget
	if err := json.Unmarshal(out, &current); err != nil {
		return nil, err
	}
	if current.Metadata.UID != target.Metadata.UID {
		return nil, errors.New("scenario scale target no longer exists")
	}
	return current.Spec.Replicas, nil
}

const prometheusServiceProxy = "/api/v1/namespaces/observability/services/http:lab-prometheus:http/proxy/api/v1/query"

func (s *kubeSession) CheckPromQL(ctx context.Context, expression string) (bool, error) {
	q := url.Values{"query": {expression}}
	var body []byte
	var err error
	if s.backend.prometheus == nil {
		body, _, err = s.backend.kubectl.Run(ctx, nil, "get", "--raw", prometheusServiceProxy+"?"+q.Encode())
	} else {
		u := *s.backend.prometheus
		u.RawQuery = q.Encode()
		body, err = queryPrometheusHTTP(ctx, u.String())
	}
	if err != nil {
		return false, err
	}
	return parsePrometheusResult(body)
}

func queryPrometheusHTTP(ctx context.Context, endpoint string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	client := http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Prometheus query returned HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxSetupBytes+1))
}

func parsePrometheusResult(body []byte) (bool, error) {
	if len(body) > maxSetupBytes {
		return false, errors.New("Prometheus query response exceeds size limit")
	}
	var result struct {
		Status string
		Data   struct {
			ResultType string
			Result     []json.RawMessage
		}
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return false, err
	}
	if result.Status != "success" {
		return false, errors.New("Prometheus query did not succeed")
	}
	switch result.Data.ResultType {
	case "vector":
		// A filtering comparison returns matching series with their original
		// sample values, including zero for a successful equality to zero.
		return len(result.Data.Result) > 0, nil
	case "scalar":
		if len(result.Data.Result) != 2 {
			return false, errors.New("invalid Prometheus scalar")
		}
		var sample string
		if err := json.Unmarshal(result.Data.Result[1], &sample); err != nil {
			return false, err
		}
		value, err := strconv.ParseFloat(sample, 64)
		return value != 0 && !math.IsNaN(value) && !math.IsInf(value, 0), err
	default:
		return false, fmt.Errorf("unsupported Prometheus result type %q", result.Data.ResultType)
	}
}
