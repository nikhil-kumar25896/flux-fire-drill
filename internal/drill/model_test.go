package drill

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

func checkInput(t *testing.T, input string, opts Options) Report {
	t.Helper()
	r, err := Analyze("-", strings.NewReader(input), opts)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func findNode(t *testing.T, r Report, id string) Node {
	t.Helper()
	for _, n := range r.Nodes {
		if n.ID == id {
			return n
		}
	}
	t.Fatalf("missing %s", id)
	return Node{}
}

func sample(t *testing.T) (string, Options) {
	t.Helper()
	data, err := os.ReadFile("../../examples/deadlock.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return string(data), Options{ESO: "flux-system/external-secrets", Seeds: []string{"ClusterSecretStore/demo-vault"}}
}

func TestBootstrapAndCounterfactual(t *testing.T) {
	data, opts := sample(t)
	const secret = "Secret/flux-system/registry-auth"
	const apps = "Kustomization/flux-system/apps"
	r := checkInput(t, data, opts)
	if r.Verdict != "blocked" || len(r.Cycles) != 1 || len(r.Cycles[0]) != 5 {
		t.Fatalf("cycles: %v", r.Cycles)
	}
	if findNode(t, r, apps).State != "blocked" {
		t.Fatal("app should only be a downstream consumer")
	}
	if want := (Trial{secret, "clear", 8, 0}); len(r.Trials) != 1 || r.Trials[0] != want {
		t.Fatalf("trials: %+v", r.Trials)
	}
	// A seed cannot prove access to a separate external store.
	opts.Seeds = nil
	r = checkInput(t, data, opts)
	if len(r.Trials) != 1 || r.Trials[0].Verdict != "incomplete" || r.Trials[0].Remaining == 0 {
		t.Fatal("trial hid an independent prerequisite")
	}
	// Same name, different namespace is not the requested credential.
	_, err := Analyze("-", strings.NewReader(data), Options{ESO: opts.ESO, Seeds: []string{"Secret/other/registry-auth"}})
	if err == nil {
		t.Fatal("accepted unrelated seed")
	}
}

func TestProducerSemantics(t *testing.T) {
	data, opts := sample(t)
	for _, tc := range []struct{ policy, verdict string }{
		{"Owner", "blocked"}, {"Orphan", "blocked"}, {"CreateOrMerge", "blocked"},
		{"None", "incomplete"}, {"Merge", "incomplete"}, {"Unknown", "incomplete"},
	} {
		t.Run(tc.policy, func(t *testing.T) {
			r := checkInput(t, strings.Replace(data, "creationPolicy: Owner", "creationPolicy: "+tc.policy, 1), opts)
			if r.Verdict != tc.verdict {
				t.Errorf("got %s", r.Verdict)
			}
		})
	}
	for _, tc := range []struct {
		name, input string
		opts        Options
	}{
		{"unknown controller", data, Options{Seeds: opts.Seeds}},
		{"different target namespace", strings.Replace(data, "registry-auth-sync\n  namespace: flux-system", "registry-auth-sync\n  namespace: other", 1), opts},
		{"ambiguous producers", data + "\n---\napiVersion: v1\nkind: Secret\nmetadata: {namespace: flux-system, name: registry-auth}\n", opts},
		{"unsupported generator", strings.Replace(data, "- secretKey: .dockerconfigjson", "- sourceRef: {generatorRef: {kind: Example}}\n      secretKey: .dockerconfigjson", 1), opts},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := checkInput(t, tc.input, tc.opts)
			if r.Verdict != "incomplete" || len(r.Cycles) != 0 {
				t.Fatalf("unexpected %s, cycles %v", r.Verdict, r.Cycles)
			}
		})
	}
}

func TestRenderedReferences(t *testing.T) {
	const base = `apiVersion: source.toolkit.fluxcd.io/v1
kind: HelmRepository
metadata: {namespace: charts, name: public}
spec: {interval: 10m, url: https://charts.example.invalid}
---
apiVersion: helm.toolkit.fluxcd.io/v2
kind: HelmRelease
metadata: {namespace: app, name: system}
spec:
  chart:
    spec:
      chart: example
      sourceRef: {kind: HelmRepository, name: public, namespace: charts}
  valuesFrom:
    - {kind: Secret, name: temp, optional: true}
    - {kind: ConfigMap, name: settings}
`
	r := checkInput(t, base, Options{})
	if r.Verdict != "incomplete" || len(r.Nodes) != 3 {
		t.Fatal("wrong required dependencies")
	}
	r = checkInput(t, base, Options{Seeds: []string{"ConfigMap/app/settings"}})
	if r.Verdict != "clear" || findNode(t, r, "HelmRelease/app/system").Wave != 2 {
		t.Fatalf("unexpected %+v", r)
	}
	const k = `apiVersion: kustomize.toolkit.fluxcd.io/v1
kind: Kustomization
metadata: {namespace: app, name: deploy}
spec:
  sourceRef: {kind: GitRepository, name: repo}
  decryption: {provider: sops, secretRef: {name: age}}
  postBuild:
    substituteFrom:
      - {kind: Secret, name: optional, optional: true}
`
	r = checkInput(t, k, Options{})
	if len(r.Nodes) != 3 || findNode(t, r, "Secret/app/age").State != "unknown" {
		t.Fatal("wrong decryption edges")
	}
}

func TestNoFalseClear(t *testing.T) {
	for _, field := range []string{"suspend: true", "provider: aws", "serviceAccountName: identity", "secretRef: {name: '${unresolved}'}"} {
		src := "apiVersion: source.toolkit.fluxcd.io/v1\nkind: OCIRepository\nmetadata: {namespace: app, name: chart}\nspec:\n  " + field
		if r := checkInput(t, src, Options{}); r.Verdict != "incomplete" {
			t.Fatalf("did not flag %s", field)
		}
	}
	for _, input := range []string{
		"", "kind: List\napiVersion: v1\nitems: []",
		"apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources: []",
		"apiVersion: v1\nkind: Secret\nmetadata: {name: x}",
		strings.Repeat("apiVersion: v1\nkind: Secret\nmetadata: {name: x, namespace: a}\n---\n", 2),
	} {
		if _, err := Analyze("-", strings.NewReader(input), Options{}); err == nil {
			t.Fatalf("unexpected success for %q", input)
		}
	}
}

// Exhaustively check all 512 directed graphs on three nodes, including
// self-loops, against an independent transitive-closure oracle.
func TestCycleClassification(t *testing.T) {
	for mask := 0; mask < 1<<9; mask++ {
		g := graph{nodes: map[string]*Node{}}
		var reach [3][3]bool
		for i := range 3 {
			n := g.add(fmt.Sprint(i), "")
			for j := range 3 {
				if mask&(1<<(3*i+j)) != 0 {
					reach[i][j] = true
					n.need(fmt.Sprint(j), "test")
				}
			}
		}
		for k := range 3 {
			for i := range 3 {
				for j := range 3 {
					reach[i][j] = reach[i][j] || (reach[i][k] && reach[k][j])
				}
			}
		}
		r, err := g.analyze(Options{})
		if err != nil {
			t.Fatal(err)
		}
		for i, n := range r.Nodes {
			want := "ready"
			for j := range 3 {
				if reach[i][j] && reach[j][j] {
					want = "blocked"
				}
			}
			if reach[i][i] {
				want = "cycle"
			}
			if n.State != want {
				t.Fatalf("mask %d node %d: got %s, want %s", mask, i, n.State, want)
			}
		}
		for _, path := range r.Cycles {
			for i, e := range path {
				if !slices.Contains(g.nodes[e.From].Needs, e) || e.To != path[(i+1)%len(path)].From {
					t.Fatalf("broken witness %v", path)
				}
			}
		}
	}
}

func TestIndependentLoops(t *testing.T) {
	g := graph{nodes: map[string]*Node{}}
	for _, key := range []string{"a", "b"} {
		auth := "Secret/n/" + key
		src := "GitRepository/n/" + key
		g.add(auth, "").need(src, "test")
		g.add(src, "").need(auth, "test")
	}
	r, err := g.analyze(Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Cycles) != 2 || len(r.Trials) != 2 {
		t.Fatalf("unexpected components: %+v", r)
	}
	for _, trial := range r.Trials {
		if trial.Verdict != "blocked" || trial.Remaining != 2 || trial.Unblocked != 2 {
			t.Fatalf("trial incorrectly affected a second loop: %+v", trial)
		}
	}
}

func TestInputOrderAndFlatDirectory(t *testing.T) {
	data, opts := sample(t)
	dir := t.TempDir()
	parts := strings.Split(data, "\n---\n")
	slices.Reverse(parts)
	for i, part := range parts {
		if err := os.WriteFile(fmt.Sprintf("%s/%d.yaml", dir, i), []byte(part), 0600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := Analyze(dir, nil, opts)
	if err != nil {
		t.Fatal(err)
	}
	want := checkInput(t, data, opts)
	for i, n := range got.Nodes {
		expected := want.Nodes[i]
		if n.ID != expected.ID || n.State != expected.State || !slices.Equal(n.Needs, expected.Needs) {
			t.Fatalf("input order changed node %s", n.ID)
		}
	}
	if len(got.Cycles) != 1 || !slices.Equal(got.Cycles[0], want.Cycles[0]) || !slices.Equal(got.Trials, want.Trials) {
		t.Fatal("input order changed a cycle or trial")
	}
}

func TestUnsupportedAndUnknownInput(t *testing.T) {
	const input = `apiVersion: external-secrets.io/v1
kind: SecretStore
metadata: {namespace: team, name: store}
spec:
  provider: {vault: {server: https://vault.example.invalid}}
---
apiVersion: external-secrets.io/v1
kind: ExternalSecret
metadata: {namespace: team, name: target}
spec: {secretStoreRef: {name: store}}
---
apiVersion: apps/v1
kind: Deployment
metadata: {namespace: team, name: ignored}
`
	r := checkInput(t, input, Options{})
	if r.Verdict != "incomplete" || r.Ignored != 1 || findNode(t, r, "SecretStore/team/store").State != "unknown" {
		t.Fatalf("unexpected evidence: %+v", r)
	}
	r = checkInput(t, input, Options{Seeds: []string{controller, "SecretStore/team/store"}})
	if r.Verdict != "clear" || findNode(t, r, "Secret/team/target").Wave != 2 {
		t.Fatalf("unexpected bootstrap order: %+v", r)
	}
}
