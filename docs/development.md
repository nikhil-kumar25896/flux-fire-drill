# Building out Flux Fire Drill

## The first demo

Start with [the example](../examples/deadlock.yaml). Ask a reviewer to find the resource that must exist before the chart can be fetched. Run `make demo` and expand the inventory in each report. The first shows why the app is waiting. The second shows how a single bootstrap assumption changes the dependency order. Remove the store assumption as a final control.

```sh
./bin/flux-fire-drill analyze --eso flux-system/external-secrets \
  --seed Secret/flux-system/registry-auth examples/deadlock.yaml
```

Expect exit 3. The loop is gone but the store is still unknown. This is the most important distinction to demonstrate in a public demo.

## How to add a dependency rule

1. Write a minimal synthetic fixture and a negative control. Use reserved example domains and invented object names. Never use customer manifests or real credentials.
2. Add only the typed reference fields the rule consumes to the input layer. Avoid storing arbitrary YAML in report fields.
3. Define who needs what and whether the dependency is mandatory. Record its field path. Include the namespace and the precise conditions in which the target can be created.
4. Keep runtime-dependent cases unknown. If there are multiple alternative providers, represent that choice explicitly in a future model. An edge to each provider would incorrectly require all of them.
5. Test a valid order, a missing provider, a cycle, a downstream consumer, a mismatched namespace and an explicit seed. Run `make check` and `make demo`.

## Next milestones

### 1. Derive delivery ownership from a pinned render

The current model uses [explicit owners](bootstrap.md). To infer them, start with a single local Git revision and one explicitly selected Flux root. Pair each child manifest with the Flux Kustomization that submits it. Distinguish **submitted** from **ready**. A parent can submit a child and then wait for the child's health. Forcing the parent to become ready before the child exists would report a false loop.

Use pinned, already available source snapshots. Record unknowns for unpinned or unavailable inputs. Keep remote fetches and executable plugins off by default.

Acceptance test — move the same Secret from an independent bootstrap inventory into a root that needs it for Git or SOPS access. Only the second case should block. Show the exact file, document, owner and source revision for every edge.

### 2. Model alternative ways to start

Extend the bootstrap file with versioned alternatives for independently validated assumptions. Include cloud identity, preinstalled controllers, external sources and SecretStore authentication. Treat alternative credential routes as choices. A declared path whose readiness is unknown should not become a definitive failure.

Acceptance test — the private source has two independent access routes. Either working route should release it. Removing both should expose the original loop or report incomplete evidence.

### 3. Compare scenarios in pull requests

Analyze the base and head inventories with the same seed set. Report newly introduced loops and new external prerequisites, plus affected downstream consumers. Build a CI summary from the [offline comparison](compare.md). Do not silently downgrade incomplete evidence into success.

Acceptance test — a resource rename or reordered YAML produces no new loop, while moving the operator chart behind its own credentials produces one new loop with the responsible change identified.

### 4. Validate predictions in a disposable lab

Create a separate, explicit lab runner with a fresh local cluster, isolated registry, dummy credentials and a test-only store. Use a dedicated kubeconfig generated for that lab. Record conditions and reconcile events for two starts, one without the credential and one with it. Compare the observed order to the predicted graph, and repeat with an empty cache. These tests should remain separate from the default offline CLI.

Acceptance test — capture a failing chart fetch and a successful cold start using identical chart contents. Document any assumptions the simulation missed. A timeout alone does not prove a cycle.

### 5. Evaluate richer AI explanations

The current [local review](runbook.md) sends only counts. For a future opt-in experiment, use a synthetic graph, the calculated verdict and the witness path. Ask it to explain the first blocker and propose one verification per assumption, citing edge IDs. Validate those references before displaying its answer. Keep verdicts and exit codes deterministic. Avoid raw manifests, arbitrary shell tools, credentials and automatic cluster changes.
