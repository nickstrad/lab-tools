# Manifests moved

The labexp manifests for other repositories are wrappers, and they now live
in [`labext/`](../../labext/README.md), one folder per artifact:

| Was | Is |
| --- | --- |
| `labexp/manifests/object-store.yaml` | [`labext/object-store/labexp.yaml`](../../labext/object-store/labexp.yaml) |
| `labexp/manifests/mini-gateway.yaml` | [`labext/mini-gateway/labexp.yaml`](../../labext/mini-gateway/labexp.yaml) |
| `labexp/manifests/template.yaml` | [`labext/template/labexp.yaml`](../../labext/template/labexp.yaml) |

The manifest format is unchanged and is defined in
[INTERFACE.md](../INTERFACE.md).
