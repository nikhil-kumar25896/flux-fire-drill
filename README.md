# Flux Fire Drill

**Could Flux fetch the chart that installs the controller that creates its registry credentials?**

A working cluster can hide a circular dependency for months because yesterday's credentials are still there. Flux Fire Drill checks a rendered inventory against a cold start. It shows the dependency chain, separates stalled consumers from the loop, and reruns the model with one extra prerequisite at a time.

This experimental Go CLI analyzes YAML offline by default. It produces text, JSON, an interactive HTML report or a Markdown recovery checklist. The examples use synthetic resource names and data.

## Install

With Go 1.24 or newer, install the CLI and check its usage.

```sh
go install github.com/nikhil-kumar25896/flux-fire-drill@latest
flux-fire-drill help
```

For a local demo with the example manifests, clone the repository instead.

## Run the first drill

The demo requires Go 1.24 or newer, Make and a POSIX shell. The first build may download the Go YAML module. No Kubernetes credentials are required.

```sh
git clone https://github.com/nikhil-kumar25896/flux-fire-drill.git
cd flux-fire-drill
make demo
```

Open `reports/deadlock.html` and `reports/seeded.html` locally. Both reports use the same six input objects in [deadlock.yaml](examples/deadlock.yaml). The model includes four additional nodes for a controller, a store and two generated Secrets.

| Scenario | Reachable | Loop members | Waiting outside the loop | Verdict |
|---|---:|---:|---:|---|
| External store available | 2 of 10 | 5 | 3 | Blocked |
| Same store plus independent registry credentials | 10 of 10 | 0 | 0 | Clear |

The first run models a private OCI chart. The HelmRelease needs the chart, the chart needs a Secret, and only the operator installed by that HelmRelease can produce the Secret. The application also waits for this operator. Fixing the application would leave the cycle intact.

### Run each case manually

```sh
go build -trimpath -o bin/flux-fire-drill .
./bin/flux-fire-drill analyze --eso flux-system/external-secrets \
  --seed ClusterSecretStore/demo-vault examples/deadlock.yaml
```

The command returns **2** on purpose. It also calculates the effect of assuming a single additional Secret exists. Replay the proposed assumption explicitly.

```sh
./bin/flux-fire-drill analyze --eso flux-system/external-secrets \
  --seed ClusterSecretStore/demo-vault \
  --seed Secret/flux-system/registry-auth examples/deadlock.yaml
```

This returns **0**. A seed is a name and a claim about availability. It creates nothing. Before relying on the result, verify who supplies that credential, when it is available, its access scope, how it rotates, and how the operator will take over its management.

## Can the root submit its own prerequisites?

A root Kustomization needs a settings ConfigMap for substitution. Only a child Kustomization produces that ConfigMap. The same [rendered declarations](examples/bootstrap.yaml) give two different results depending on how the child gets there.

| Starting condition | Result |
|---|---|
| The installer submits the child independently | **Incomplete**. Git authentication and SOPS access need evidence. |
| The root must submit the child | **Blocked**. The root needs the ConfigMap before it can submit the child. Both access checks remain visible. |

After `make demo`, compare the saved reports. The comparison exits 2 because the second scenario is blocked.

```sh
./bin/flux-fire-drill compare reports/preapplied.json reports/cold.json
./bin/flux-fire-drill analyze --config examples/fire-drill.yaml \
  --seed ConfigMap/ops/settings examples/bootstrap.yaml
```

The second command simulates supplying the ConfigMap independently. It exits 3 because two access checks remain. See [bootstrap configuration](docs/bootstrap.md) for the assumptions and [report comparison](docs/compare.md) for how to interpret a diff.

Open `reports/cold.html` to follow the loop, inspect a resource’s consumers and review startup waves. The report groups shared controller checks and keeps the affected resources expandable. Use `reports/recovery.md` for a checklist.

## Try the other scenarios

| Input | What to look for | Exit |
|---|---|---:|
| [healthy.yaml](examples/healthy.yaml) | Source, platform and application become reachable in successive waves | 0 |
| [missing.yaml](examples/missing.yaml) | A missing Git credential has no known producer | 3 |
| [order-cycle.yaml](examples/order-cycle.yaml) | Two Flux Kustomizations wait for one another | 2 |
| [deadlock.yaml](examples/deadlock.yaml) without flags | The controller identity and external store need evidence | 3 |

```sh
mkdir -p reports
./bin/flux-fire-drill analyze examples/healthy.yaml
./bin/flux-fire-drill analyze --format json examples/missing.yaml
./bin/flux-fire-drill analyze --format html examples/order-cycle.yaml > reports/order.html
```

## Analyze your own inventory

1. Select one cluster and one revision. Collect the **rendered declarations** for the relevant Flux sources, Kustomizations, HelmReleases, stores and ExternalSecrets. Give each namespaced object an explicit namespace. Keep unrelated overlays separate.
2. Supply a multi-document YAML stream, one file, or a flat directory of YAML and JSON files. A standalone Kustomize build only includes resources rendered by that root. Include manifests delivered by other roots separately. The analyzer does not follow repository references.
3. Identify the HelmRelease that installs External Secrets Operator with `--eso namespace/name`. If an independent bootstrap process provides the controller, use `--seed Controller/external-secrets` instead. The CLI does not guess based on chart names.
4. Describe known parent-child delivery relationships with `--config FILE`. Unassigned declarations are assumed to be submitted independently.
5. Run without additional seeds first. For each unknown, look for a missing declaration or an independently verified prerequisite. Add one assumption at a time and compare results.

```sh
mkdir -p reports
./bin/flux-fire-drill analyze --format json --eso platform/eso ./rendered > reports/result.json
./bin/flux-fire-drill analyze --format text - < inventory.yaml
```

Flags go before the path. Use a pre-rendered, sanitized inventory. For referenced Secrets, a metadata-only declaration suffices if the Secret is truly available independently. **Never paste credentials into a flag.** An existing Secret exported from a running cluster can hide the exact bootstrap problem you are testing.

### Interpret the result

| Exit | Result | Meaning |
|---:|---|---|
| 0 | clear | All required edges in this model have a possible startup order |
| 1 | error | Input, invocation or report generation failed |
| 2 | blocked | At least one circular dependency exists under the supplied assumptions |
| 3 | incomplete | No confirmed cycle, but evidence is missing or unsupported |

Use the built binary for CI. The Go tool can translate a nonzero program status when using `go run`. Keep an incomplete report visible and investigate it separately from a confirmed cycle. JSON and HTML go to stdout, invocation errors go to stderr.

## Scope and safety

By default, analysis assumes Flux and the required APIs are installed. It uses explicit delivery relationships. It cannot reconstruct a Git repository, validate chart credentials, restore backups or establish actual recovery time. A clear report only covers modeled dependencies. Read [the model and its limitations](docs/model.md) before using it as a CI check.

Analysis runs locally. Only identifiers, input filenames and document numbers, state, dependency reasons and declared assumptions are reported. Review reports before sharing. Infrastructure names can be sensitive. The HTML output is self-contained and uses no scripts, external fonts or telemetry.

Two integrations are optional. Neither runs during the demo or a default analysis.

- [Recovery runbooks](docs/runbook.md) work offline. With explicit `--format runbook --local-model NAME`, a local Ollama model receives counts only and may append one review question.
- [Live readiness](docs/verify.md) requires a separate `verify` command with an explicit context and namespace. It uses read-only `kubectl get` requests. Current readiness never changes the static verdict.

## Develop

```sh
make check     # go vet, race-enabled tests and formatting
make demo      # exercise the credential and delivery scenarios
```

The race detector needs a supported platform and a C compiler. Use `go test ./...` for a basic test run. [The test workflow](.github/workflows/check.yml) runs without cluster permissions.

- [Input handling](internal/drill/input.go) reads known fields without forwarding YAML errors containing values.
- [Resource mapping](internal/drill/model.go) creates the dependency graph.
- [Solver](internal/drill/solve.go) computes waves, circular groups and independent seed trials.
- [Tests](internal/drill/model_test.go) compare the solver with an independent oracle on all 512 directed graphs with three nodes, including self-loops.
- [Development guide](docs/development.md) outlines the next milestones, demo and release checklist.

## License

Licensed under the [Apache License 2.0](LICENSE). Flux Fire Drill is independent of the Flux project.
