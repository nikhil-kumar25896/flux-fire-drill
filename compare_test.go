package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nikhil-kumar25896/flux-fire-drill/internal/drill"
)

func comparisonExample(t *testing.T, name string, opts drill.Options) drill.Report {
	t.Helper()
	report, err := drill.Analyze("examples/"+name+".yaml", nil, opts)
	if err != nil {
		t.Fatal(err)
	}
	return report
}

func saveComparison(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "report.json")
	if err = os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCompareReports(t *testing.T) {
	healthy := saveComparison(t, comparisonExample(t, "healthy", drill.Options{}))
	cycle := saveComparison(t, comparisonExample(t, "order-cycle", drill.Options{}))
	missing := saveComparison(t, comparisonExample(t, "missing", drill.Options{}))
	for _, tc := range []struct {
		name, before, after string
		exit                int
		want                []string
	}{
		{"new cycle", healthy, cycle, 2, []string{"CLEAR → BLOCKED", "New cycle witnesses (1)", "Changed states (2)", "Added dependencies (1)", "Kustomization/flux-system/platform → Kustomization/flux-system/apps"}},
		{"fix cycle", cycle, healthy, 0, []string{"Removed cycle witnesses (1)", "Removed dependencies (1)"}},
		{"new unknown", healthy, missing, 3, []string{"New unknowns (1)", "Secret/flux-system/git-auth", "Added resources (2)", "Removed resources (2)"}},
		{"removed unknown", missing, healthy, 0, []string{"Resolved or removed unknowns (1)", "Secret/flux-system/git-auth"}},
		{"unchanged blocked", cycle, cycle, 2, []string{"No modeled graph changes."}},
		{"unchanged incomplete", missing, missing, 3, []string{"No modeled graph changes."}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, diag bytes.Buffer
			if code := compare([]string{tc.before, tc.after}, &out, &diag); code != tc.exit || diag.Len() != 0 {
				t.Fatalf("exit %d, stderr %q", code, diag.String())
			}
			for _, want := range tc.want {
				if !strings.Contains(out.String(), want) {
					t.Errorf("missing %q in %s", want, out.String())
				}
			}
		})
	}
}

func TestCompareFindingsInsideCycle(t *testing.T) {
	r := comparisonExample(t, "order-cycle", drill.Options{})
	before := saveComparison(t, r)
	r.Assumptions = []string{"PRIVATE: untrusted assumption"}
	r.Groups = []drill.FindingGroup{{Title: "PRIVATE", Members: []string{"Kustomization/flux-system/apps"}}}
	for i := range r.Nodes {
		r.Nodes[i].Origin = "PRIVATE"
		if r.Nodes[i].ID == r.Groups[0].Members[0] {
			r.Nodes[i].Reason = "PRIVATE"
		}
	}
	slices.Reverse(r.Nodes)
	var out, diag bytes.Buffer
	if code := compare([]string{before, saveComparison(t, r)}, &out, &diag); code != 2 {
		t.Fatalf("exit %d, stderr %q", code, diag.String())
	}
	got := out.String()
	if !strings.Contains(got, "New unknowns (1)\n  Kustomization/flux-system/apps") || !strings.Contains(got, "assumptions differ") ||
		strings.Contains(got, "PRIVATE") || strings.Contains(got, "New cycle witnesses") {
		t.Fatalf("unexpected comparison %q", got)
	}
}

func TestCompareChangedSeed(t *testing.T) {
	opts := drill.Options{ESO: "flux-system/external-secrets", Seeds: []string{"ClusterSecretStore/demo-vault"}}
	before := saveComparison(t, comparisonExample(t, "deadlock", opts))
	opts.Seeds = append(opts.Seeds, "Secret/flux-system/registry-auth")
	after := saveComparison(t, comparisonExample(t, "deadlock", opts))
	var out, diag bytes.Buffer
	if got := compare([]string{before, after}, &out, &diag); got != 0 ||
		!strings.Contains(out.String(), "assumptions differ") ||
		!strings.Contains(out.String(), "cycle → seeded") {
		t.Fatalf("exit %d, stdout %q, stderr %q", got, out.String(), diag.String())
	}
}

func TestCompareReferenceChanges(t *testing.T) {
	r := comparisonExample(t, "healthy", drill.Options{})
	before := saveComparison(t, r)
	for _, tc := range []struct{ via, want string }{
		{"spec.dependsOn[7]", "No modeled graph changes."},
		{"PRIVATE", "Changed dependency references (1)"},
	} {
		r.Nodes[1].Needs[1].Via = tc.via
		var out, diag bytes.Buffer
		if compare([]string{before, saveComparison(t, r)}, &out, &diag) != 0 ||
			!strings.Contains(out.String(), tc.want) || strings.Contains(out.String(), "PRIVATE") {
			t.Fatalf("unexpected comparison %q, stderr %q", out.String(), diag.String())
		}
	}
}

func TestCompareRejectsBadReports(t *testing.T) {
	good := saveComparison(t, comparisonExample(t, "healthy", drill.Options{}))
	reject := func(args ...string) {
		t.Helper()
		var out, diag bytes.Buffer
		if got := compare(args, &out, &diag); got != 1 || out.Len() != 0 || diag.Len() == 0 || strings.Contains(diag.String(), "PRIVATE") {
			t.Fatalf("expected a redacted error, got exit %d, stdout %q, stderr %q", got, out.String(), diag.String())
		}
	}
	reject(good)
	reject(good, filepath.Join(t.TempDir(), "PRIVATE"))
	reject(saveComparison(t, map[string]string{"verdict": "clear"}), good)
	for _, corrupt := range []func(*drill.Report){
		func(r *drill.Report) { r.Verdict = "clear" },
		func(r *drill.Report) { r.Cycles[0] = nil },
		func(r *drill.Report) { r.Cycles[0][0].To = "PRIVATE" },
		func(r *drill.Report) { r.Nodes[0].ID = "Secret/ns/PRIVATE\n" },
		func(r *drill.Report) { r.Nodes[0].State = "PRIVATE" },
		func(r *drill.Report) { r.Nodes = append(r.Nodes, r.Nodes[0]) },
		func(r *drill.Report) { r.Nodes[0].Wave = 0 },
		func(r *drill.Report) { r.Groups = []drill.FindingGroup{{Members: []string{"PRIVATE"}}} },
	} {
		r := comparisonExample(t, "order-cycle", drill.Options{})
		corrupt(&r)
		reject(good, saveComparison(t, r))
	}
	f, err := os.OpenFile(good, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteString(" {}"); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	reject(good, good)
}
