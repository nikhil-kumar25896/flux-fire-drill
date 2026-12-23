package drill

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func scenario(t *testing.T, body string) Options {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fire-drill.yaml")
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return Options{ConfigPath: path}
}

func example(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile("../../examples/" + name + ".yaml")
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestUnknownIdentityCannotMaskCycle(t *testing.T) {
	const field = "  dependsOn:"
	const extra = "  decryption: {provider: sops}\n"
	data := example(t, "order-cycle")
	for _, count := range []int{1, 2} {
		r := checkInput(t, strings.Replace(data, field, extra+field, count), Options{})
		if r.ExitCode() != 2 || len(r.Cycles) != 1 || len(r.Cycles[0]) != 2 || len(r.Groups) != 1 || len(r.Groups[0].Members) != count {
			t.Fatalf("lost cycle or identity: %+v", r)
		}
		if newHTMLReport(r).Unknown != count {
			t.Fatal("report dropped unverified cycle members")
		}
		for _, id := range r.Groups[0].Members {
			node := findNode(t, r, id)
			if node.State != "cycle" || node.Reason != sopsUnknown {
				t.Fatalf("lost evidence: %+v", node)
			}
		}
	}
}

func TestBootstrapOrdering(t *testing.T) {
	data := example(t, "bootstrap")
	cold := scenario(t, example(t, "fire-drill"))
	r := checkInput(t, data, cold)
	if len(r.Groups) != 2 || len(r.Cycles) != 1 || len(r.Cycles[0]) != 3 || r.Verdict != "blocked" {
		t.Fatalf("missing loop or evidence: %+v", r)
	}
	if len(r.Trials) != 1 || r.Trials[0].Seed != "ConfigMap/ops/settings" || r.Trials[0].Verdict != "incomplete" {
		t.Fatalf("bad trial %+v", r.Trials)
	}
	warm := checkInput(t, data, scenario(t, example(t, "preapplied")))
	if warm.Verdict != "incomplete" || len(warm.Cycles) != 0 || len(warm.Groups) != 2 {
		t.Fatalf("invented prerequisite %+v", warm)
	}
	assumed := strings.ReplaceAll(example(t, "fire-drill"), "assumeAvailable: false", "assumeAvailable: true")
	opts := scenario(t, assumed)
	if result := checkInput(t, data, opts); result.Verdict != "blocked" || len(result.Groups) != 0 {
		t.Fatal("assumptions hid a loop")
	}
	opts.Seeds = []string{"ConfigMap/ops/settings"}
	result := checkInput(t, data, opts)
	if result.Verdict != "clear" || len(result.Assumptions) < 3 || !slices.Contains(result.Seeds, "Secret/ops/deploy-key") {
		t.Fatalf("expected a conditional order: %+v", result)
	}
}

func TestSeparateSubmissionAndReadiness(t *testing.T) {
	data := strings.Replace(example(t, "healthy"), "  dependsOn:\n    - name: platform\n      namespace: flux-system", "", 1)
	config := scenario(t, "bootstrap:\n  deliveries:\n  - owner: Kustomization/flux-system/platform\n    resources: [Kustomization/flux-system/apps]\n")
	for _, wait := range []string{"  wait: true", "  healthChecks: [{kind: Kustomization, name: apps, namespace: flux-system}]"} {
		clean := strings.Replace(data, "  wait: true", wait, 1)
		r := checkInput(t, clean, config)
		if r.Verdict != "clear" || findNode(t, r, "Apply/flux-system/platform").Wave >= findNode(t, r, "Kustomization/flux-system/apps").Wave || findNode(t, r, "Kustomization/flux-system/apps").Wave >= findNode(t, r, "Kustomization/flux-system/platform").Wave {
			t.Fatalf("incorrect application ordering %+v", r)
		}
		loop := checkInput(t, strings.Replace(example(t, "healthy"), "  wait: true", wait, 1), config)
		if loop.Verdict != "blocked" {
			t.Fatal("waiting on a child that needs parent readiness must block")
		}
	}
}

func TestExplicitAssumptionDoesNotHideOtherIssues(t *testing.T) {
	cfg := scenario(t, strings.ReplaceAll(example(t, "preapplied"), "controller-irsa}", "controller-irsa, assumeAvailable: true}"))
	data := strings.Replace(example(t, "bootstrap"), "  decryption:", "  suspend: true\n  decryption:", 1)
	r := checkInput(t, data, cfg)
	if findNode(t, r, "Kustomization/ops/root").Reason != "reconciliation is suspended" || r.Verdict != "incomplete" {
		t.Fatal("SOPS assumption cleared an unrelated condition")
	}
	data = strings.Replace(example(t, "bootstrap"), "provider: sops", "provider: sops, serviceAccountName: custom", 1)
	if _, err := Analyze("-", strings.NewReader(data), cfg); err == nil {
		t.Fatal("controller-level assumption applied to object-level service account")
	}
}

func TestStrictConfig(t *testing.T) {
	for _, text := range []string{
		"bootstrap: {typo: private-marker}",
		"bootstrap: {}\n---\nbootstrap: {}",
		"bootstrap: {decryption: {provider: private-marker}}",
		"bootstrap: {externalSecrets: [{name: deploy-key, namespace: wrong, provisionedBy: manual}]}",
		"bootstrap: {deliveries: [{owner: Kustomization/ops/root, resources: [ConfigMap/ops/absent]}]}",
		"bootstrap: {deliveries: [{owner: Kustomization/ops/root, resources: [ConfigMap/ops/settings, ConfigMap/ops/settings]}]}",
		"bootstrap: {deliveries: [{owner: Kustomization/ops/root, resources: [Kustomization/ops/root]}]}",
	} {
		_, err := Analyze("-", strings.NewReader(example(t, "bootstrap")), scenario(t, text))
		if err == nil || strings.Contains(err.Error(), "private-marker") {
			t.Errorf("failed safe config validation: %v", err)
		}
	}
	r := checkInput(t, example(t, "healthy"), scenario(t, "bootstrap: {fluxInstalled: false}"))
	if r.Verdict != "incomplete" || findNode(t, r, "Controller/flux").State != "unknown" {
		t.Fatal("missing Flux treated as initially installed")
	}
}
