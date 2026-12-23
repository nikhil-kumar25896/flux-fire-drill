# Check current Flux readiness

`verify` is an optional **live, read-only** check. It runs the local `kubectl` with the context and namespace you supply. Use trusted binaries, kubeconfig files and authentication plugins. Stay with `analyze` for offline work.

Replace the example context and namespace with an authorized target.

```sh
./bin/flux-fire-drill verify --context demo-lab --namespace flux-system
```

To check one Flux Kustomization in that same namespace, add its name.

```sh
./bin/flux-fire-drill verify --context demo-lab --namespace flux-system \
  --kustomization apps
```

Both target flags are mandatory. The command rejects repeated flags, extra arguments and unsupported options. The context must start with a letter or digit and contain at most 253 ASCII letters, digits or characters from `._@:/+-`. The namespace must be one DNS label. The Kustomization name may contain dot-separated DNS labels.

## What the check reads

The only requested objects are the named Deployments `source-controller`, `kustomize-controller`, `helm-controller` and `notification-controller`, plus the optional Kustomization. The identity needs `get` access to those objects and the usual API discovery access for kubectl. A minimal installation without one of these controllers will report an unknown result for it.

Each request uses a fixed Go template to return readiness fields. The command never requests Secrets, ConfigMaps, logs or events. It does not read stdin, pass through kubectl diagnostics, or print target names supplied by the caller. Kubernetes audit logs and the local process list may still identify the requested target.

Each kubectl invocation has a five-second API request timeout and an eight-second process deadline. Checks run sequentially. A failed check does not skip the remaining ones.

## How to read the result

| Result | Evidence |
| --- | --- |
| READY | The observed generation matches the current generation. For a Deployment, desired replicas are positive and total, updated, ready and available counts all match. For a Kustomization, the current Ready condition is True. |
| NOT READY | An observed resource is paused, suspended or being deleted, the Deployment counts fail the readiness check, or the Kustomization reports Ready=False. |
| UNKNOWN | The object was not readable, a timeout occurred, the generation was stale, or status was missing or inconclusive. An absent object and a permissions failure look the same in the redacted output. |

Exit 0 means every requested check is ready. Exit 3 means at least one check is not ready or unknown. Exit 1 indicates invalid arguments or an output error.

This snapshot is independent of the static report. Existing credentials and cached artifacts can keep a running controller healthy while a clean installation would stall. A ready result does not validate seeds or prove that a cluster can recover from scratch.
