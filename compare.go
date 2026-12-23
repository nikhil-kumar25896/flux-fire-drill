package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/nikhil-kumar25896/flux-fire-drill/internal/drill"
)

const compareUsage = `Usage
  flux-fire-drill compare BEFORE.json AFTER.json

Compare two saved JSON reports from analyze. The exit code follows AFTER,
including when both reports are identical. Invalid input or output exits 1.
`

type comparisonView struct {
	report  drill.Report
	states  map[string]string
	unknown map[string]bool
	loops   map[string]bool
	links   map[string]bool
	via     map[string][]string
}

// Only validated object IDs and fixed labels go to the terminal. Report
// origins, finding text and assumption strings can all contain private data.
var reportID = regexp.MustCompile(`^(Controller/(flux|external-secrets)|((Apply|Bucket|ConfigMap|ExternalArtifact|ExternalSecret|` +
	`GitRepository|HelmChart|HelmRelease|HelmRepository|Kustomization|OCIRepository|Secret|SecretStore)/` +
	`[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?|ClusterSecretStore)/[a-z0-9]([-a-z0-9.]{0,251}[a-z0-9])?)$`)

var listIndex = regexp.MustCompile(`\[[0-9]+\]`)

func readComparison(path string) (comparisonView, bool) {
	const maxSize = 16 << 20
	var r drill.Report
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxSize {
		return comparisonView{}, false
	}
	file, err := os.Open(path)
	if err != nil {
		return comparisonView{}, false
	}
	defer file.Close()
	d := json.NewDecoder(io.LimitReader(file, maxSize+1))
	d.DisallowUnknownFields()
	if d.Decode(&r) != nil || d.Decode(new(any)) != io.EOF {
		return comparisonView{}, false
	}
	return indexComparison(r)
}

func indexComparison(r drill.Report) (comparisonView, bool) {
	v := comparisonView{
		report: r, states: map[string]string{}, unknown: map[string]bool{}, loops: map[string]bool{},
		links: map[string]bool{}, via: map[string][]string{},
	}
	if len(r.Nodes) == 0 || r.Ignored < 0 || r.Groups == nil || r.Cycles == nil || r.Seeds == nil || r.Assumptions == nil {
		return v, false
	}
	nodes := map[string]drill.Node{}
	for _, n := range r.Nodes {
		if !reportID.MatchString(n.ID) || strings.Contains(n.ID, "..") || nodes[n.ID].ID != "" || n.Needs == nil {
			return v, false
		}
		nodes[n.ID] = n
	}
	if r.ESO != "" && nodes["HelmRelease/"+r.ESO].ID == "" {
		return v, false
	}
	seeded := map[string]bool{}
	for _, id := range r.Seeds {
		if seeded[id] || nodes[id].State != "seeded" {
			return v, false
		}
		seeded[id] = true
	}
	// An unknown prerequisite can also belong to a cycle. The node state
	// alone loses that distinction, while a finding group retains it.
	for _, group := range r.Groups {
		if len(group.Members) == 0 {
			return v, false
		}
		for _, id := range group.Members {
			if state := nodes[id].State; state != "unknown" && state != "cycle" {
				return v, false
			}
			v.unknown[id] = true
		}
	}
	edges := map[drill.Edge]bool{}
	hasCycle, hasWaiting := false, false
	for _, n := range r.Nodes {
		wave, waiting := 1, false
		for _, e := range n.Needs {
			to, ok := nodes[e.To]
			if !ok || e.From != n.ID || e.Via == "" || edges[e] {
				return v, false
			}
			edges[e] = true
			key := e.From + " → " + e.To
			v.links[key] = true
			v.via[key] = append(v.via[key], listIndex.ReplaceAllString(e.Via, "[]"))
			waiting = waiting || to.Wave < 0
			wave = max(wave, to.Wave+1)
		}
		v.states[n.ID] = n.State
		switch n.State {
		case "ready":
			if waiting || n.Wave != wave || n.Wave > len(nodes) || n.Reason != "" {
				return v, false
			}
			v.states[n.ID] = fmt.Sprintf("ready (wave %d)", n.Wave)
		case "seeded":
			if !seeded[n.ID] || n.Wave != 0 || len(n.Needs) != 0 {
				return v, false
			}
		case "unknown":
			if !v.unknown[n.ID] || n.Wave != -1 {
				return v, false
			}
		case "cycle", "blocked":
			if !waiting || n.Wave != -1 {
				return v, false
			}
			hasCycle = hasCycle || n.State == "cycle"
			hasWaiting = true
		default:
			return v, false
		}
	}
	for _, cycle := range r.Cycles {
		if len(cycle) == 0 {
			return v, false
		}
		path := []string{cycle[0].From}
		for _, e := range cycle {
			if !edges[e] || nodes[e.From].State != "cycle" || e.From != path[len(path)-1] {
				return v, false
			}
			path = append(path, e.To)
		}
		key := strings.Join(path, " → ")
		if path[0] != path[len(path)-1] || v.loops[key] {
			return v, false
		}
		v.loops[key] = true
	}
	verdict := "clear"
	if hasCycle {
		verdict = "blocked"
	} else if len(v.unknown) > 0 {
		verdict = "incomplete"
	} else if hasWaiting {
		return v, false
	}
	return v, verdict == r.Verdict && hasCycle == (len(v.loops) > 0)
}

func compare(args []string, stdout, stderr io.Writer) int {
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
		fmt.Fprint(stdout, compareUsage)
		return 0
	}
	if len(args) != 2 || strings.HasPrefix(args[0], "-") || strings.HasPrefix(args[1], "-") {
		fmt.Fprint(stderr, compareUsage)
		return 1
	}
	before, ok := readComparison(args[0])
	if !ok {
		fmt.Fprintln(stderr, "flux-fire-drill: cannot read a valid BEFORE report")
		return 1
	}
	after, ok := readComparison(args[1])
	if !ok {
		fmt.Fprintln(stderr, "flux-fire-drill: cannot read a valid AFTER report")
		return 1
	}
	if _, err := io.WriteString(stdout, comparisonText(before, after)); err != nil {
		fmt.Fprintln(stderr, "flux-fire-drill: failed to write comparison")
		return 1
	}
	return after.report.ExitCode()
}

func comparisonText(a, b comparisonView) string {
	var out strings.Builder
	fmt.Fprintf(&out, "Flux Fire Drill  /  %s → %s\n", strings.ToUpper(a.report.Verdict), strings.ToUpper(b.report.Verdict))
	fmt.Fprintf(&out, "Nodes %d → %d   Cycle groups %d → %d   Unknowns %d → %d   Dependencies %d → %d   Ignored %d → %d\n",
		len(a.states), len(b.states), len(a.loops), len(b.loops), len(a.unknown), len(b.unknown), len(a.links), len(b.links), a.report.Ignored, b.report.Ignored)
	equal := func(x, y []string) bool {
		x, y = slices.Clone(x), slices.Clone(y)
		slices.Sort(x)
		slices.Sort(y)
		return slices.Equal(x, y)
	}
	if a.report.ESO != b.report.ESO || !equal(a.report.Seeds, b.report.Seeds) || !equal(a.report.Assumptions, b.report.Assumptions) {
		out.WriteString("Warning — bootstrap assumptions differ. These changes may reflect the scenario settings.\n")
	}
	changes := 0
	show := func(title string, lines []string) {
		if len(lines) == 0 {
			return
		}
		changes += len(lines)
		slices.Sort(lines)
		fmt.Fprintf(&out, "\n%s (%d)\n  %s\n", title, len(lines), strings.Join(lines, "\n  "))
	}
	diff := func(title string, x, y map[string]bool) {
		var lines []string
		for key := range x {
			if !y[key] {
				lines = append(lines, key)
			}
		}
		show(title, lines)
	}
	diff("New cycle witnesses", b.loops, a.loops)
	diff("Removed cycle witnesses", a.loops, b.loops)
	diff("New unknowns", b.unknown, a.unknown)
	diff("Resolved or removed unknowns", a.unknown, b.unknown)
	var added, removed, changed, changedVia []string
	for id, next := range b.states {
		if prev := a.states[id]; prev == "" {
			added = append(added, id+"  "+next)
		} else if prev != next {
			changed = append(changed, id+"  "+prev+" → "+next)
		}
	}
	for id, prev := range a.states {
		if b.states[id] == "" {
			removed = append(removed, id+"  "+prev)
		}
	}
	show("Added resources", added)
	show("Removed resources", removed)
	show("Changed states", changed)
	diff("Added dependencies", b.links, a.links)
	diff("Removed dependencies", a.links, b.links)
	for link, fields := range b.via {
		if a.links[link] && !equal(a.via[link], fields) {
			changedVia = append(changedVia, link)
		}
	}
	show("Changed dependency references", changedVia)
	if changes == 0 {
		out.WriteString("No modeled graph changes.\n")
	}
	return out.String()
}
