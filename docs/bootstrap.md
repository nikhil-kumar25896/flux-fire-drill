# Describe a cold start

Use one rendered inventory per cluster and a separate scenario file. The same declarations can come from an installer, a Flux parent or an independent provisioning step. Those distinctions matter when the parent consumes something only its children can create.

Run each command separately. The first exits 2 and the second exits 3.

```sh
./bin/flux-fire-drill analyze --config examples/fire-drill.yaml examples/bootstrap.yaml
./bin/flux-fire-drill analyze --config examples/preapplied.yaml examples/bootstrap.yaml
```

In [the first scenario](../examples/fire-drill.yaml) the root submits the settings Kustomization. In [the second](../examples/preapplied.yaml) an installer can submit it before the root reconciles. Both scenarios use [this inventory](../examples/bootstrap.yaml).

## Scenario fields

```yaml
bootstrap:
  fluxInstalled: true
  decryption:
    provider: aws-kms
    identity: controller-irsa
    assumeAvailable: false
  externalSecrets:
    - name: deploy-key
      namespace: ops
      provisionedBy: terraform
      assumeAvailable: false
  deliveries:
    - owner: Kustomization/ops/root
      resources: [Kustomization/ops/settings]
    - owner: Kustomization/ops/settings
      resources: [ConfigMap/ops/settings]
```

All fields within `bootstrap` are optional. Use one YAML document in a regular file up to 1 MiB. Place it outside the flat directory of rendered manifests. Unknown fields, duplicate owners, unsupported providers and references to absent delivery targets fail validation.

- **fluxInstalled** defaults to assuming the controllers and APIs are available. Setting it to false records an unresolved controller prerequisite. The analyzer cannot install Flux.
- **decryption** describes controller-level SOPS access. The supported declaration is AWS KMS through controller IRSA. It applies only to SOPS declarations without their own Secret reference or decryption service account. Confirm the role, trust and access to every relevant key separately.
- **externalSecrets** names Kubernetes Secrets supplied by `terraform`, `bootstrap`, `manual` or `external` provisioning. Each must match a Secret in the graph. This list is separate from the ExternalSecret custom resource. Include identifiers only.
- **assumeAvailable** defaults to false. Naming a provider documents the dependency and leaves it unverified. Setting the flag to true explicitly satisfies that dependency for this simulation. For a Secret this acts like `--seed Secret/ops/deploy-key`. No identity, credential or key material is read or tested by the scenario file.
- **deliveries** lists the objects each Kustomization submits. Names must match the rendered resource IDs. An object can have only one owner. Omit a delivery edge only if the object can be submitted independently or if you intend to model that assumption.

## Submission and readiness

When a declared owner uses `spec.wait: true` or explicit health checks, an `Apply/namespace/name` node represents submission. Children need that step. The owner's readiness can then depend on its delivered children or named health targets. A child can exist while the owner is waiting for it. A child whose own `dependsOn` requires that waiting owner to be ready can still create a loop.

Only listed deliveries are modeled. Include every relevant child. The analyzer does not walk repository paths or simulate admission, custom health logic, actual secrets or chart behavior. Check the installer's real sequence before treating a modeled loop as a recovery blocker.
