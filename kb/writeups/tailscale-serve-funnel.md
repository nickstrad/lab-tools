# Tailscale Serve and Funnel on Linux

| Mode | Who can connect | Use |
| --- | --- | --- |
| Serve | Tailnet devices permitted by grants or ACLs | Private dashboards and admin tools from a phone or laptop |
| Funnel | Any internet client that can reach the public HTTPS URL | A deliberately public application endpoint such as a webhook receiver |

Both can terminate HTTPS for a node's `*.ts.net` name and proxy to an HTTP service on `127.0.0.1`. For HTTPS, enable MagicDNS and HTTPS certificates, and follow any approval URL printed by the CLI. HTTPS certificates expose the hostname in public Certificate Transparency logs even for private Serve. Keep application authentication enabled for private dashboards. Tailnet grants control which peers can reach the Serve port.

## Private Serve

On the host running the backend, check the loopback service and the existing routes. This example uses Grafana's loopback port.

```bash
curl -fsS http://127.0.0.1:13000/api/health
tailscale serve status
tailscale funnel status
sudo tailscale serve --bg http://127.0.0.1:13000
tailscale serve status
```

`--bg` saves the route in tailscaled, independently of the shell. Local configuration may require sudo or an existing Tailscale operator. Use the HTTPS URL printed by Serve from a device connected to the tailnet. Test from a second device and check that the application prompts for login. To remove this root-path HTTPS listener, use `sudo tailscale serve --https=443 off` and confirm status. Inspect other routes before changing a shared listener.

## Public Funnel

Funnel additionally needs the `funnel` node attribute in tailnet policy. Supported public HTTPS ports are 443, 8443, and 10000. The last mode configured on a port determines its visibility. Configuring Funnel on Grafana's Serve port would change that port to public.

If public access is intentional, use a dedicated backend and inspect existing rules first. For example, if your public application is listening on loopback port 18080 and HTTPS port 8443 is free:

```bash
sudo tailscale funnel --bg --https=8443 http://127.0.0.1:18080
tailscale funnel status
```

Test the printed URL from a client outside the tailnet. Put any required authentication or webhook signature verification in the public application. To remove the example listener, run `sudo tailscale funnel --https=8443 off` and verify status again.

- [Tailscale Serve CLI](https://tailscale.com/docs/reference/tailscale-cli/serve)
- [Tailscale HTTPS and hostname disclosure](https://tailscale.com/docs/features/https)
- [Tailscale Funnel requirements](https://tailscale.com/docs/features/tailscale-funnel)
- [Tailscale Funnel CLI](https://tailscale.com/docs/reference/tailscale-cli/funnel)
