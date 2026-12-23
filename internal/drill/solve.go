package drill

import (
	"fmt"
	"slices"
	"strings"
)

type graph struct {
	nodes       map[string]*Node
	ids         []string
	ignored     int
	assumptions []string
}

func (g *graph) freeze() {
	g.ids = g.ids[:0]
	for id, n := range g.nodes {
		g.ids = append(g.ids, id)
		slices.SortFunc(n.Needs, func(a, b Edge) int {
			if a.To == b.To {
				return strings.Compare(a.Via, b.Via)
			}
			return strings.Compare(a.To, b.To)
		})
		n.Needs = slices.Compact(n.Needs)
	}
	slices.Sort(g.ids)
}

func (g *graph) analyze(opts Options) (Report, error) {
	g.freeze()
	seeds := append([]string{}, opts.Seeds...)
	slices.Sort(seeds)
	seeds = slices.Compact(seeds)
	for _, id := range seeds {
		if id == "Controller/flux" {
			return Report{}, fmt.Errorf("set fluxInstalled in the bootstrap config instead")
		}
		if _, ok := g.nodes[id]; !ok {
			return Report{}, fmt.Errorf("seed does not match a dependency in this inventory")
		}
		switch strings.SplitN(id, "/", 2)[0] {
		case "Secret", "ConfigMap", "ClusterSecretStore", "SecretStore", "Controller":
		default:
			return Report{}, fmt.Errorf("only Secret, ConfigMap, store and Controller prerequisites can be seeded")
		}
	}
	r := g.solve(seeds)
	r.ESO = opts.ESO
	r.Groups = groupFindings(r.Nodes)
	r.Assumptions = append([]string{}, g.assumptions...)
	slices.Sort(r.Assumptions)
	before := unresolved(r)
	// A trial changes a single assumption on a copy. Recompute the entire
	// graph so other cycles and missing inputs still affect its verdict.
	for _, n := range r.Nodes {
		if n.State != "cycle" || !(strings.HasPrefix(n.ID, "Secret/") || strings.HasPrefix(n.ID, "ConfigMap/")) {
			continue
		}
		trial := g.solve(append(slices.Clone(seeds), n.ID))
		after := unresolved(trial)
		r.Trials = append(r.Trials, Trial{n.ID, trial.Verdict, before - after, after})
	}
	return r, nil
}

func unresolved(r Report) int {
	count := 0
	for _, n := range r.Nodes {
		if n.Wave < 0 {
			count++
		}
	}
	return count
}

func (g *graph) solve(seeds []string) Report {
	r := Report{Verdict: "clear", Seeds: seeds, Ignored: g.ignored, Cycles: [][]Edge{}, Trials: []Trial{}}
	nodes := make(map[string]*Node, len(g.ids))
	for _, id := range g.ids {
		n := *g.nodes[id]
		n.State, n.Wave = "", -1
		nodes[id] = &n
	}
	for _, id := range seeds {
		n := nodes[id]
		n.Needs = []Edge{}
		n.issues = nil
		n.State, n.Wave, n.Reason = "seeded", 0, "assumed available at bootstrap"
	}
	// Only satisfied prerequisites can release consumers. Missing inputs
	// never enter the queue. Track the longest prerequisite path as a wave.
	pending := map[string]int{}
	nextWave := map[string]int{}
	consumers := map[string][]string{}
	queue := []string{}
	for _, id := range g.ids {
		n := nodes[id]
		switch {
		case n.State == "seeded":
			queue = append(queue, id)
		case n.Reason != "":
			n.State = "unknown"
		case len(n.Needs) == 0:
			n.State, n.Wave = "ready", 1
			queue = append(queue, id)
		default:
			pending[id] = len(n.Needs)
			for _, e := range n.Needs {
				consumers[e.To] = append(consumers[e.To], id)
			}
		}
	}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		for _, cid := range consumers[id] {
			pending[cid]--
			nextWave[cid] = max(nextWave[cid], nodes[id].Wave+1)
			if pending[cid] == 0 {
				nodes[cid].State, nodes[cid].Wave = "ready", nextWave[cid]
				queue = append(queue, cid)
			}
		}
	}

	// A stalled consumer is not necessarily in a cycle. Only mark nodes
	// that are members of a non-trivial strongly connected component.
	for _, component := range components(g.ids, nodes) {
		r.Verdict = "blocked"
		r.Cycles = append(r.Cycles, witness(component, nodes))
		for _, id := range component {
			nodes[id].State = "cycle"
		}
	}
	for _, id := range g.ids {
		n := nodes[id]
		if n.State == "" {
			n.State = "blocked"
			for _, e := range n.Needs {
				if nodes[e.To].Wave < 0 {
					n.Reason = "waiting for " + e.To
					break
				}
			}
		}
		if n.Wave < 0 && r.Verdict == "clear" {
			r.Verdict = "incomplete"
		}
		r.Nodes = append(r.Nodes, *n)
	}
	return r
}

// Tarjan's algorithm on required edges. Seeds have no remaining prerequisites.
// An unresolved identity prevents scheduling but cannot erase a required
// edge. The mapper excludes optional or uncertain edges before this pass.
func components(ids []string, nodes map[string]*Node) [][]string {
	index, low := map[string]int{}, map[string]int{}
	onStack := map[string]bool{}
	stack := []string{}
	var groups [][]string
	var visit func(string)
	visit = func(id string) {
		index[id] = len(index) + 1
		low[id] = index[id]
		stack = append(stack, id)
		onStack[id] = true
		self := false
		for _, e := range nodes[id].Needs {
			to := e.To
			if nodes[to].Wave >= 0 {
				continue
			}
			if to == id {
				self = true
			}
			if index[to] == 0 {
				visit(to)
				low[id] = min(low[id], low[to])
			} else if onStack[to] {
				low[id] = min(low[id], index[to])
			}
		}
		if low[id] != index[id] {
			return
		}
		group := []string{}
		for {
			top := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			onStack[top] = false
			group = append(group, top)
			if top == id {
				break
			}
		}
		if len(group) > 1 || self {
			slices.Sort(group)
			groups = append(groups, group)
		}
	}
	for _, id := range ids {
		if nodes[id].Wave < 0 && index[id] == 0 {
			visit(id)
		}
	}
	slices.SortFunc(groups, func(a, b []string) int { return strings.Compare(a[0], b[0]) })
	return groups
}

// Find an actual cycle through the first member. A sorted SCC is not a path.
func witness(group []string, nodes map[string]*Node) []Edge {
	inside := map[string]bool{}
	for _, id := range group {
		inside[id] = true
	}
	start := group[0]
	queue := []string{start}
	parent := map[string]Edge{}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		for _, e := range nodes[id].Needs {
			if !inside[e.To] {
				continue
			}
			if e.To == start {
				path := []Edge{e}
				for id != start {
					path = append(path, parent[id])
					id = parent[id].From
				}
				slices.Reverse(path)
				return path
			}
			if _, seen := parent[e.To]; !seen {
				parent[e.To] = e
				queue = append(queue, e.To)
			}
		}
	}
	panic("internal error: strongly connected group without a cycle")
}
