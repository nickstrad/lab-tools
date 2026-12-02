# K3s recovery and Kubernetes commands

## Node lookup fails during installation

The K3s service was enabled, then the installer returned
`Error from server (NotFound): nodes "nickstradlab" not found`. A later query
showed `nickstradlab` as a Ready control-plane node. The installer checks
`/readyz` before waiting on that named node. The API can become ready before
the kubelet registers the Node object.

Run these on the K3s server to check startup and registration:

```bash
sudo systemctl status k3s --no-pager
sudo journalctl -u k3s -b -n 100 --no-pager
sudo k3s kubectl --kubeconfig /etc/rancher/k3s/k3s.yaml get nodes -o wide
```

If the node is Ready and `~/.kube/lab-platform.yaml` is missing, rerun the
same installer from the repository root and verify as your regular user.
The installer records its ownership marker before making changes so it can
resume an interrupted installation.

```bash
sudo ./infra/k3s/install.sh
./infra/k3s/verify.sh
```

If the node list stays empty, inspect the journal for registration errors.
If the machine appears under a different name, check the configured
`node-name` or `K3S_NODE_NAME`. A future installer change can retry the
named lookup with a deadline before waiting for the Ready condition.

## Kubernetes commands

The `k` alias uses the dedicated kubeconfig at `~/.kube/lab-platform.yaml`.
It sets `K3S_CONFIG_FILE=/dev/null` for the client command so K3s skips
reading the root-owned server configuration.

```bash
k config current-context
k get --raw=/readyz
k get nodes -o wide
k describe node nickstradlab
k get namespaces
k get pods -A -o wide
k get storageclass
```

Replace the example namespace, pod, container, deployment and service names
with the names in your cluster.

```bash
k -n default get deployments,services,endpointslices
k -n default get events --sort-by=.metadata.creationTimestamp
k -n default describe pod example-pod
k -n default logs example-pod -c app --tail=100
k -n default logs example-pod -c app --previous --tail=100
k -n default rollout status deployment/example --timeout=120s
k -n default port-forward svc/example 8080:80
```

Use `--previous` to read logs from the last terminated instance of a
restarted container. Port forwarding makes the example service available
at `http://localhost:8080` while the command runs.
