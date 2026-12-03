# Operating labexp on nickstradlab

The user daemon serves its health endpoint on loopback port 8090. A second user
service forwards OTLP metrics from loopback port 4318 to the lab Collector.
Run these checks as the user who installed labexp.

```sh
systemctl --user is-active labexp-daemon otel-collector-port-forward
curl -fsS http://127.0.0.1:8090/healthz
labexp campaign list --json
labexp queue plan --json
labexp runs list --json
```

The `acceptance-e1` campaign completed two object-store runs. After the SQLite
upgrade from v3 to v5, `acceptance-v5` completed a mini-gateway run. Inspect
the run's artifact directory for its result, resolved manifest, and output.
Local replay uses the recorded inputs with the current checkout. Compare the
recorded commit before interpreting differences between attempts.

Kubernetes Jobs use the retained `labexp-results` volume. Scenarios create
temporary namespaces. Timed drivers watch `LABEXP_STOP_FILE` and exit after
flushing results. Live acceptance verified the two driver exit codes,
namespace removal, and a positive PromQL assertion through the service proxy.

Grafana provisions **Lab / Experiments Overview** and **Lab / Experiment
Detail & Soak**. From the repository root, run
`platform/grafana/provisioned-dashboards.sh` to check provisioning.
The source tree includes the installation commands and measured acceptance
results. [Runner guide](../../labexp/README.md) · [Platform state](../../STATE.md)
