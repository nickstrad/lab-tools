# Manifests moved

The labexp manifests for other repositories are wrappers, and they now live
in [`labexp/labext/`](../labext/README.md), one folder per artifact:

| Was | Is |
| --- | --- |
| `labexp/manifests/object-store.yaml` | [`labexp/labext/object-store/labexp.yaml`](../labext/object-store/labexp.yaml) |
| `labexp/manifests/mini-gateway.yaml` | [`labexp/labext/mini-gateway/labexp.yaml`](../labext/mini-gateway/labexp.yaml) |
| `labexp/manifests/template.yaml` | [`labexp/labext/template/labexp.yaml`](../labext/template/labexp.yaml) |

The manifest format is unchanged and is defined in
[INTERFACE.md](../INTERFACE.md).
