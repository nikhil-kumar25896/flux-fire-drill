# Recovery runbook

Generate a Markdown checklist for an on-call handoff or recovery rehearsal. The default runbook is deterministic and requires no service, cluster access or model.

```sh
mkdir -p reports
./bin/flux-fire-drill analyze --format runbook \
  --eso flux-system/external-secrets \
  --seed ClusterSecretStore/demo-vault examples/deadlock.yaml > reports/recovery.md
```

This [example](../examples/deadlock.yaml) exits **2** and still writes the report. The operator needs a chart whose credential depends on that same operator. The checklist shows the required references, the assumed store and the effect of assuming the registry Secret is available independently.

1. Look up each reference in the rendered inventory. Check which team can provide the missing input before Flux starts.
2. Record the evidence for each assumption. A seed changes the simulation only. Never include a credential value in a report.
3. Repeat the analysis with the verified inputs. In an isolated rehearsal, compare the observed startup order against the prediction. A clear result alone cannot establish recovery.

The Markdown includes infrastructure identifiers. Review it before sharing. The [model guide](model.md) explains the limits of the analysis.

## Optional local review question

For a second perspective, add `--local-model` **before** the input path. Use a model already installed in a trusted, local-only Ollama service. Replace the example name with your model.

```sh
mkdir -p reports
./bin/flux-fire-drill analyze --format runbook --local-model qwen3:4b \
  examples/missing.yaml > reports/review.md
```

The model can suggest one question to discuss. It cannot inspect the graph, establish which object failed, change the checklist or affect the analyzer’s verdict. The example still exits **3**. Read the appended question as unverified text.

- Only a simple name or `name:tag` is accepted. Names containing `cloud`, paths and URLs are rejected. The client checks `/api/show` for a GGUF model without remote metadata before it calls `/api/generate`.
- Both requests go to `127.0.0.1:11434` with a shared 20-second deadline. The client ignores proxy and host overrides, refuses redirects, and never requests a model download or tool execution. Only enable this on a machine where you trust the process listening on that port. The CLI cannot enforce the daemon’s own network or logging policy.
- The request includes the selected model name, fixed instructions and inference settings. The only inventory data sent are counts of cycle groups, unknown prerequisites, waiting consumers, seeds and startup trials. Object names, paths, assumptions, manifest values and raw findings stay outside the prompt.
- Missing models, unavailable services, timeouts and invalid responses leave the deterministic runbook intact with a short fallback note. The CLI limits the metadata response to 1 MiB, the generation response to 16 KiB and the question to 600 bytes. It never prints service error bodies.
