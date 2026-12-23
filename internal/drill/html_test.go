package drill

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestHTMLReportEscapesModelText(t *testing.T) {
	const unsafe = "<script>alert(1)</script>"
	const secret = "Secret/ops/pull"
	const release = "HelmRelease/ops/controller"
	loop := []Edge{
		{From: release, To: secret, Via: "chart credentials"},
		{From: secret, To: release, Via: unsafe},
	}
	r := Report{
		Verdict: "blocked",
		Nodes: []Node{
			{ID: release, State: "cycle", Wave: -1, Needs: loop[:1], Origin: unsafe},
			{ID: secret, State: "cycle", Wave: -1, Needs: loop[1:]},
			{ID: "Secret/ops/other", State: "unknown", Wave: -1, Reason: unsafe},
		},
		Cycles:      [][]Edge{loop},
		Trials:      []Trial{{Seed: secret, Verdict: "incomplete", Unblocked: 2, Remaining: 1}},
		Assumptions: []string{unsafe},
		Groups:      []FindingGroup{{Title: unsafe, Detail: unsafe, Action: unsafe, Members: []string{release, unsafe}}},
	}
	var out strings.Builder
	if err := WriteHTML(&out, r); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, want := range []string{
		`Back to <a href="#resource-1"><code>` + release, "chart credentials", "&lt;script&gt;", "Unknown prerequisites",
		"<b>2</b> unblocked", "<b>1</b> unresolved", "Resource inventory (3)",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(html, "<script") || strings.Contains(html, "Wave -1") || strings.Contains(html, "#ZgotmplZ") {
		t.Error("unexpected executable markup or negative wave")
	}
}

func TestHTMLChecksAndNavigation(t *testing.T) {
	const (
		registry = "OCIRepository/platform/charts"
		auth     = "Secret/platform/registry-auth"
		app      = "HelmRelease/platform/api"
	)
	cycle := []Edge{
		{From: registry, To: auth, Via: "spec.secretRef"},
		{From: auth, To: registry, Via: "bootstrap producer requires the source"},
	}
	r := Report{
		Verdict:     "blocked",
		Assumptions: []string{"The secret store exists before Flux starts."},
		Groups: []FindingGroup{
			{Title: "Verify registry access", Detail: "Authentication is conditional.", Action: "Confirm the bootstrap identity.", Members: []string{registry, auth}},
			{Title: "Check the credential producer", Members: []string{auth}},
		},
		Nodes: []Node{
			{ID: registry, State: "cycle", Wave: -1, Needs: cycle[:1]},
			{ID: auth, State: "cycle", Wave: -1, Needs: cycle[1:], Reason: "Independent provisioning is unverified."},
			{ID: app, State: "blocked", Wave: -1, Needs: []Edge{{From: app, To: registry, Via: "spec.chartRef"}}},
			{ID: "Kustomization/platform/infra", State: "ready", Wave: 2},
			{ID: "GitRepository/platform/infra", State: "ready", Wave: 1},
			{ID: "ClusterSecretStore/vault", State: "seeded", Wave: 0},
		},
		Cycles: [][]Edge{cycle},
	}
	var out strings.Builder
	if err := WriteHTML(&out, r); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, want := range []string{
		"Independent provisioning is unverified.", "Confirm the bootstrap identity.",
		"The secret store exists before Flux starts.", "Checks for this resource",
		`href="#check-1">Check the credential producer`, `Affected resources <span class="count">2`,
		`Downstream impact <span class="count">2`, `href="#resource-3"><code>` + app,
		"Requires ", "Required by ", "Indirect consumers", "Waiting for prerequisites",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q", want)
		}
	}
	// Every navigable fragment, including a check on a cyclic resource, resolves.
	for _, match := range regexp.MustCompile(`href="([^"]+)"`).FindAllStringSubmatch(html, -1) {
		if !strings.HasPrefix(match[1], "#") || strings.Count(html, ` id="`+match[1][1:]+`"`) != 1 {
			t.Errorf("broken or nonlocal link %q", match[1])
		}
	}
	if !strings.Contains(html, "Wave 0") || strings.Index(html, "Wave 1") >= strings.Index(html, "Wave 2") {
		t.Error("startup waves missing or out of order")
	}
}

func TestHTMLDistinctDownstreamImpact(t *testing.T) {
	// A and B form a cycle. E depends on both legs of a diamond, and F
	// depends only on itself. Repeated references must not inflate impact.
	node := func(id string, needs ...string) Node {
		n := Node{ID: id, Wave: -1}
		for _, to := range needs {
			n.Needs = append(n.Needs, Edge{From: id, To: to})
		}
		return n
	}
	view := newHTMLReport(Report{Nodes: []Node{
		node("A", "B"), node("B", "A"), node("C", "A", "A"),
		node("D", "B"), node("E", "C", "D"), node("F", "F"),
	}})
	for id, want := range map[string]int{"A": 4, "B": 4, "C": 1, "D": 1, "E": 0, "F": 0} {
		if got := view.Link(id).Affected; got != want {
			t.Errorf("%s impact = %d, want %d", id, got, want)
		}
	}
	if got := view.Link("A").Indirect; !slices.Equal(got, []string{"D", "E"}) {
		t.Errorf("indirect consumers of A = %v", got)
	}
}

func TestHTMLReportEmptyAndClear(t *testing.T) {
	for _, tc := range []struct {
		report Report
		want   string
	}{
		{Report{}, "No resources to assess"},
		{Report{Verdict: "clear", Nodes: []Node{{ID: "Secret/ops/pull", State: "seeded", Wave: 0}}}, "Wave 0"},
		{Report{Verdict: "incomplete", Nodes: []Node{{ID: "Secret/ops/pull", State: "unknown", Wave: -1}}}, "Unknown prerequisites"},
	} {
		var out strings.Builder
		if err := WriteHTML(&out, tc.report); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), tc.want) || strings.Contains(out.String(), "Dependency loops") {
			t.Errorf("unexpected report for %q", tc.report.Verdict)
		}
	}
}
