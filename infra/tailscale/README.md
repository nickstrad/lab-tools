# Tailscale helpers

Run on the Linux host from the repo root.

```bash
infra/tailscale/lab-access.sh status
infra/tailscale/lab-access.sh grafana-serve
```

`status` lists the tailnet peers and Serve and Funnel routes. Inspect it before using `grafana-serve`, which checks Grafana's loopback health and configures the root HTTPS route on port 443. If port 443 already serves another application, choose a separate HTTPS port and set the matching Grafana root URL before configuring Serve. The command uses sudo and may need your local password.

See [Serve and Funnel](../../kb/writeups/tailscale-serve-funnel.md) for access policy, public Funnel examples, and route removal. See [Grafana on k3s](../../kb/writeups/grafana-k3s.md) for deployment and login.
