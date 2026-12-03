package scenario

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
)

type kubectlFunc func(context.Context, []byte, ...string) ([]byte, []byte, error)

func (f kubectlFunc) Run(ctx context.Context, body []byte, args ...string) ([]byte, []byte, error) {
	return f(ctx, body, args...)
}

func scenarioScope() Scope {
	return Scope{RunID: 7, Namespace: "scenario-test", Resources: domain.ResourceSpec{
		EstCPUMillis: 2000, EstMemoryMB: 1024, MaxMemoryMB: 2048, TimeoutSec: 30,
	}}
}

func TestKubernetesOpenAndTeardown(t *testing.T) {
	for _, tc := range []struct {
		name        string
		createError bool
		ownerMatch  bool
		deleted     bool
	}{
		{name: "created", ownerMatch: true, deleted: true},
		{name: "lost create response", createError: true, ownerMatch: true, deleted: true},
		{name: "existing namespace", createError: true},
		{name: "namespace replaced after create"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scope := scenarioScope()
			var owner string
			deleted := false
			initialized := false
			namespace := func(uid, label string) []byte {
				return fmt.Appendf(nil, `{"metadata":{"name":%q,"uid":%q,"labels":{%q:%q}}}`, scope.Namespace, uid, ownerLabel, label)
			}
			client := kubectlFunc(func(_ context.Context, body []byte, args ...string) ([]byte, []byte, error) {
				switch args[0] {
				case "--namespace":
					if len(args) != 5 || args[1] != scope.Namespace || args[2] != "create" ||
						!strings.Contains(string(body), "ResourceQuota") || !strings.Contains(string(body), "LimitRange") {
						t.Fatalf("unexpected setup resource controls: %v %s", args, body)
					}
					initialized = true
					return nil, nil, nil
				case "create":
					var request struct{ Metadata kubeMetadata }
					if err := json.Unmarshal(body, &request); err != nil {
						t.Fatal(err)
					}
					owner = request.Metadata.Labels[ownerLabel]
					if owner == "" || request.Metadata.Labels["pod-security.kubernetes.io/enforce"] != "restricted" {
						t.Fatalf("namespace is missing ownership or security labels: %s", body)
					}
					if tc.createError {
						return nil, nil, errors.New("create failed")
					}
					return namespace("namespace-uid", owner), nil, nil
				case "get":
					if tc.ownerMatch || (!tc.createError && !initialized) {
						return namespace("namespace-uid", owner), nil, nil
					}
					return namespace("unowned-uid", "other"), nil, nil
				case "delete":
					var opts struct{ Preconditions map[string]string }
					if err := json.Unmarshal(body, &opts); err != nil {
						t.Fatal(err)
					}
					if opts.Preconditions["uid"] != "namespace-uid" ||
						!reflect.DeepEqual(args, []string{"delete", "--raw", "/api/v1/namespaces/" + scope.Namespace, "-f", "-"}) {
						t.Fatalf("namespace delete lacked UID or used wrong path: %v %s", args, body)
					}
					deleted = true
					return nil, nil, nil
				default:
					t.Fatalf("unexpected kubectl args %q", args)
					return nil, nil, nil
				}
			})
			backend, err := NewKubernetesBackend(KubernetesOptions{Kubectl: client})
			if err != nil {
				t.Fatal(err)
			}
			session, err := backend.Open(context.Background(), scope)
			if (err != nil) != tc.createError || session == nil {
				t.Fatalf("Open() = %v, %v", session, err)
			}
			if err := session.Teardown(context.Background()); err != nil || deleted != tc.deleted {
				t.Fatalf("Teardown() = %v, deleted = %v", err, deleted)
			}
		})
	}
}

func TestKubernetesManifestConfinement(t *testing.T) {
	session := &kubeSession{scope: scenarioScope(), owner: "run-owner"}
	const pod = `apiVersion: v1
kind: Pod
metadata:
  name: test-sut
  labels:
    app: test-sut
spec:
  containers:
  - name: app
    image: test-image
`
	objects, ready, err := session.validateSetup(pod)
	if err != nil || len(ready) != 1 || len(objects) != 1 {
		t.Fatalf("validateSetup() = %v, %v, %v", objects, ready, err)
	}
	meta := nested(objects[0], "metadata")
	if meta["namespace"] != session.scope.Namespace || nested(meta, "labels")[ownerLabel] != session.owner ||
		nested(meta, "labels")["app"] != "test-sut" || nested(objects[0], "spec")["automountServiceAccountToken"] != false {
		t.Fatalf("missing workload confinement: %#v", objects)
	}
	for name, manifest := range map[string]string{
		"cluster resource":   pod + "---\napiVersion: v1\nkind: Namespace\nmetadata: {name: other}\n",
		"external scope":     strings.Replace(pod, "name: test-sut", "name: test-sut\n  namespace: kube-system", 1),
		"host mount":         pod + "  volumes:\n  - name: host\n    hostPath: {path: /}\n",
		"token mount":        pod + "  volumes:\n  - name: token\n    projected: {sources: [{serviceAccountToken: {path: token}}]}\n",
		"external service":   pod + "---\napiVersion: v1\nkind: Service\nmetadata: {name: ex}\nspec: {type: NodePort}\n",
		"privileged account": pod + "  serviceAccountName: elevated\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, err := session.validateSetup(manifest); err == nil {
				t.Fatal("validateSetup accepted unsupported setup")
			}
		})
	}
}

func TestKubernetesDriverManifest(t *testing.T) {
	ss := &kubeSession{scope: scenarioScope(), owner: "run-owner"}
	body, err := ss.driverManifest(&driverState{job: internalPrefix + "driver-0", label: "0"},
		domain.ScenarioDriver{Image: "test-image", Argv: []string{"canary", "$(VALUE)"}, Env: map[string]string{"VALUE": "$5"}}, 2)
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]any
	if err := json.Unmarshal(body, &object); err != nil {
		t.Fatal(err)
	}
	job := nested(object, "spec")
	pod := nested(nested(job, "template"), "spec")
	container := pod["containers"].([]any)[0].(map[string]any)
	if job["backoffLimit"] != float64(0) || pod["automountServiceAccountToken"] != false ||
		nested(pod, "securityContext")["runAsNonRoot"] != true ||
		nested(container, "securityContext")["allowPrivilegeEscalation"] != false ||
		nested(nested(container, "resources"), "limits")["memory"] != "512Mi" ||
		!reflect.DeepEqual(container["command"], []any{"canary", "$$(VALUE)"}) {
		t.Fatalf("unexpected driver manifest: %s", body)
	}
	volumes := pod["volumes"].([]any)
	if len(volumes) != 1 || volumes[0].(map[string]any)["emptyDir"] == nil {
		t.Fatalf("driver lacks results volume: %s", body)
	}
}

func TestKubernetesPromQL(t *testing.T) {
	for _, tc := range []struct {
		name, data string
		want       bool
	}{
		{name: "filtered zero", data: `"resultType":"vector","result":[{"value":[1700000000,"0"]}]`, want: true},
		{name: "no match", data: `"resultType":"vector","result":[]`},
		{name: "zero scalar", data: `"resultType":"scalar","result":[1700000000,"0"]`},
		{name: "true scalar", data: `"resultType":"scalar","result":[1700000000,"1"]`, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const query = `labexp_canary_error_count{namespace="scenario-test"} == 0`
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.URL.Path != "/prefix/api/v1/query" || req.URL.Query().Get("query") != query {
					t.Errorf("unexpected Prometheus request: %s", req.URL)
				}
				fmt.Fprintf(w, `{"status":"success","data":{%s}}`, tc.data)
			}))
			defer server.Close()
			client := kubectlFunc(func(context.Context, []byte, ...string) ([]byte, []byte, error) {
				return nil, nil, errors.New("unexpected kubectl call")
			})
			backend, err := NewKubernetesBackend(KubernetesOptions{Kubectl: client, PrometheusURL: server.URL + "/prefix"})
			if err != nil {
				t.Fatal(err)
			}
			session := &kubeSession{backend: backend}
			passed, err := session.CheckPromQL(context.Background(), query)
			if err != nil || passed != tc.want {
				t.Fatalf("CheckPromQL() = %v, %v", passed, err)
			}
		})
	}
}

func TestKubernetesNetworkIsolationRollback(t *testing.T) {
	ctx := context.Background()
	scope := scenarioScope()
	const owner = "run-owner"
	const policy = internalPrefix + "netpol-1"
	var installed bool
	client := kubectlFunc(func(_ context.Context, body []byte, args ...string) ([]byte, []byte, error) {
		switch {
		case len(args) > 2 && args[0] == "get" && args[1] == "namespace":
			return []byte(`{"metadata":{"name":"scenario-test","uid":"ns-uid","labels":{"labexp.io/scenario-owner":"run-owner"}}}`), nil, nil
		case reflect.DeepEqual(args, []string{"delete", "--raw", "/apis/networking.k8s.io/v1/namespaces/scenario-test/networkpolicies/" + policy, "-f", "-"}):
			var opts struct{ Preconditions map[string]string }
			if err := json.Unmarshal(body, &opts); err != nil || opts.Preconditions["uid"] != "policy-uid" {
				t.Fatalf("unexpected delete precondition: %s (%v)", body, err)
			}
			installed = false
			return nil, nil, nil
		case len(args) > 4 && args[0] == "--namespace" && args[1] == scope.Namespace:
			switch {
			case args[2] == "get" && args[3] == "pods":
				if args[4] != "--selector="+ownerLabel+"="+owner+","+roleLabel+"=sut,app=test" {
					t.Fatalf("pod lookup lacks run ownership: %v", args)
				}
				return []byte(`{"items":[{"metadata":{"name":"test-pod","uid":"pod-uid","labels":{"labexp.io/scenario-owner":"run-owner","labexp.io/scenario-role":"sut","app":"test"}}}]}`), nil, nil
			case args[2] == "create":
				var object map[string]any
				if err := json.Unmarshal(body, &object); err != nil {
					t.Fatal(err)
				}
				spec := nested(object, "spec")
				labels := nested(nested(spec, "podSelector"), "matchLabels")
				if !reflect.DeepEqual(labels, map[string]any{ownerLabel: owner, roleLabel: "sut", "app": "test"}) ||
					!reflect.DeepEqual(spec["policyTypes"], []any{"Ingress", "Egress"}) ||
					spec["ingress"] != nil || spec["egress"] != nil {
					t.Fatalf("invalid isolation policy: %s", body)
				}
				installed = true
				return nil, nil, nil
			case args[2] == "get" && args[3] == "networkpolicies" && args[4] == policy:
				if !installed {
					return nil, nil, nil
				}
				return fmt.Appendf(nil, `{"metadata":{"name":%q,"uid":"policy-uid","labels":{%q:%q}}}`, policy, ownerLabel, owner), nil, nil
			}
		}
		t.Fatalf("unexpected kubectl args %v", args)
		return nil, nil, nil
	})
	ss := &kubeSession{scope: scope, owner: owner, namespaceUID: "ns-uid", backend: &KubernetesBackend{kubectl: client}}
	rollback, err := ss.ApplyFault(ctx, domain.ScenarioFault{Action: domain.FaultK8sNetpolIsolate, Selector: "app=test", Duration: "1s"})
	if err != nil || rollback == nil || !installed {
		t.Fatalf("ApplyFault() = rollback %v, err %v, installed %v", rollback != nil, err, installed)
	}
	for range 2 {
		if err := rollback(ctx); err != nil || installed {
			t.Fatalf("rollback() = %v, installed = %v", err, installed)
		}
	}
}

func TestKubernetesPrometheusServiceProxy(t *testing.T) {
	client := kubectlFunc(func(_ context.Context, body []byte, args ...string) ([]byte, []byte, error) {
		want := []string{"get", "--raw", prometheusServiceProxy + "?query=vector%281%29"}
		if len(body) != 0 || !reflect.DeepEqual(args, want) {
			t.Fatalf("unexpected Prometheus service proxy call: %v", args)
		}
		return []byte(`{"status":"success","data":{"resultType":"vector","result":[{"value":[1700000000,"1"]}]}}`), nil, nil
	})
	backend, err := NewKubernetesBackend(KubernetesOptions{Kubectl: client})
	if err != nil {
		t.Fatal(err)
	}
	session := &kubeSession{backend: backend}
	if ok, err := session.CheckPromQL(context.Background(), "vector(1)"); err != nil || !ok {
		t.Fatalf("CheckPromQL() = %v, %v", ok, err)
	}
}

func TestKubernetesScaleRollbackAfterPartialFailure(t *testing.T) {
	ctx := context.Background()
	scope := scenarioScope()
	replicas := map[string]int{"first": 2, "second": 3}
	client := kubectlFunc(func(_ context.Context, _ []byte, args ...string) ([]byte, []byte, error) {
		switch {
		case len(args) > 2 && args[0] == "get" && args[1] == "namespace":
			return []byte(`{"metadata":{"name":"scenario-test","uid":"ns-uid","labels":{"labexp.io/scenario-owner":"run-owner"}}}`), nil, nil
		case len(args) > 4 && args[0] == "--namespace" && args[1] == scope.Namespace:
			switch {
			case args[2] == "get" && args[3] == "deployments,statefulsets":
				return []byte(`{"items":[{"kind":"Deployment","metadata":{"name":"first","uid":"first-uid","labels":{"labexp.io/scenario-owner":"run-owner","labexp.io/scenario-role":"sut"}},"spec":{"replicas":2}},{"kind":"Deployment","metadata":{"name":"second","uid":"second-uid","labels":{"labexp.io/scenario-owner":"run-owner","labexp.io/scenario-role":"sut"}},"spec":{"replicas":3}}]}`), nil, nil
			case args[2] == "get" && args[3] == "deployment":
				name := args[4]
				return fmt.Appendf(nil, `{"metadata":{"uid":%q},"spec":{"replicas":%d}}`, name+"-uid", replicas[name]), nil, nil
			case args[2] == "patch" && args[3] == "deployment":
				name := args[4]
				var patch []struct {
					Op, Path string
					Value    any
				}
				if err := json.Unmarshal([]byte(args[7]), &patch); err != nil {
					t.Fatal(err)
				}
				if len(patch) != 3 || patch[0].Op != "test" || patch[0].Path != "/metadata/uid" || patch[0].Value != name+"-uid" {
					t.Fatalf("patch lacked UID guard: %s", args[7])
				}
				if patch[1].Value != float64(replicas[name]) {
					return nil, nil, errors.New("replicas precondition failed")
				}
				next := int(patch[2].Value.(float64))
				if name == "second" && next == 0 {
					return nil, nil, errors.New("simulated scale failure")
				}
				replicas[name] = next
				return nil, nil, nil
			}
		}
		t.Fatalf("unexpected kubectl args %v", args)
		return nil, nil, nil
	})
	ss := &kubeSession{
		scope: scope, owner: "run-owner", namespaceUID: "ns-uid",
		backend: &KubernetesBackend{kubectl: client}, scaling: make(map[string]int),
	}
	rollback, err := ss.ApplyFault(ctx, domain.ScenarioFault{Action: domain.FaultK8sScale, Selector: "app=test", Replicas: new(0)})
	if err == nil || rollback == nil || replicas["first"] != 0 || replicas["second"] != 3 {
		t.Fatalf("ApplyFault() = rollback %v, err %v, replicas %v", rollback != nil, err, replicas)
	}
	for range 2 {
		if err := rollback(ctx); err != nil || replicas["first"] != 2 || replicas["second"] != 3 {
			t.Fatalf("rollback() = %v, replicas = %v", err, replicas)
		}
	}
}

func TestKubernetesTimedDriverUsesPrivateStopMarker(t *testing.T) {
	ss := &kubeSession{scope: scenarioScope(), owner: "run-owner"}
	ss.scope.GracefulDrivers = true
	driver := domain.ScenarioDriver{Image: "test-image", Argv: []string{"canary", "arg with spaces"}}
	body, err := ss.driverManifest(&driverState{job: internalPrefix + "driver-0", label: "0"}, driver, 1)
	if err != nil {
		t.Fatal(err)
	}
	var job struct {
		Spec struct {
			Template struct {
				Spec struct {
					Containers []struct {
						Command []string
						Env     []struct{ Name, Value string }
					}
				}
			}
		}
	}
	if err := json.Unmarshal(body, &job); err != nil {
		t.Fatal(err)
	}
	container := job.Spec.Template.Spec.Containers[0]
	if !reflect.DeepEqual(container.Command, []string{"/bin/sh", "-c", literalValue(superviseDriver), "labexp-driver", "canary", "arg with spaces"}) {
		t.Fatalf("unexpected timed driver command: %v", container.Command)
	}
	if len(container.Env) != 1 || container.Env[0].Name != "LABEXP_STOP_FILE" ||
		container.Env[0].Value != "/labexp-control/stop" {
		t.Fatalf("timed driver lacks stop marker: %v", container.Env)
	}
}
