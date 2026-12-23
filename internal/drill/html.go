package drill

import (
	_ "embed"
	"html/template"
	"io"
	"maps"
	"slices"
)

//go:embed html.tmpl
var reportMarkup string

var reportTemplate = template.Must(template.New("report").Parse(reportMarkup))

type htmlResource struct {
	Node
	Number    int
	Checks    []int
	Consumers []Edge
	Affected  int
	Indirect  []string
}

type htmlReport struct {
	Report
	Resources []htmlResource
	Uncovered []Node
	Unknown   int
	Available int
	Waves     map[int][]string
	Order     []int
	Waiting   []string
	index     map[string]int
}

// Link uses a generated fragment ID. An unrecognized resource is plain text.
func (v *htmlReport) Link(id string) htmlResource {
	if i, ok := v.index[id]; ok {
		return v.Resources[i]
	}
	return htmlResource{Node: Node{ID: id}}
}

func newHTMLReport(r Report) *htmlReport {
	v := &htmlReport{Report: r, Waves: make(map[int][]string), index: make(map[string]int)}
	for i, n := range r.Nodes {
		v.index[n.ID] = i
		v.Resources = append(v.Resources, htmlResource{Node: n, Number: i + 1})
		if n.Wave < 0 {
			v.Waiting = append(v.Waiting, n.ID)
		} else {
			v.Available++
			v.Waves[n.Wave] = append(v.Waves[n.Wave], n.ID)
		}
	}
	v.Order = slices.Sorted(maps.Keys(v.Waves))
	for i, group := range r.Groups {
		for _, id := range group.Members {
			if j, ok := v.index[id]; ok {
				v.Resources[j].Checks = append(v.Resources[j].Checks, i)
			}
		}
	}
	for _, n := range v.Resources {
		if n.unverified() {
			v.Unknown++
			if len(n.Checks) == 0 {
				v.Uncovered = append(v.Uncovered, n.Node)
			}
		}
		for _, edge := range n.Needs {
			if j, ok := v.index[edge.To]; ok {
				v.Resources[j].Consumers = append(v.Resources[j].Consumers, edge)
			}
		}
	}
	v.measureImpact()
	return v
}

// Traverse consumer edges once per starting resource. Reuse the queue and
// visit marks so cyclic and diamond-shaped graphs count each consumer once.
func (v *htmlReport) measureImpact() {
	seen := make([]int, len(v.Resources))
	queue := make([]int, 0, len(v.Resources))
	for i := range v.Resources {
		n := &v.Resources[i]
		seen[i] = n.Number
		queue = append(queue[:0], i)
		for k := 0; k < len(queue); k++ {
			for _, edge := range v.Resources[queue[k]].Consumers {
				j, ok := v.index[edge.From]
				if !ok || seen[j] == n.Number {
					continue
				}
				seen[j] = n.Number
				queue = append(queue, j)
				// The full direct list is already shown. Bound indirect previews
				// to keep reports for long chains from growing quadratically.
				if k > 0 && len(n.Indirect) < 8 {
					n.Indirect = append(n.Indirect, edge.From)
				}
			}
		}
		n.Affected = len(queue) - 1
	}
}

// WriteHTML emits a self-contained report from the same model as the CLI.
func WriteHTML(w io.Writer, r Report) error {
	return reportTemplate.Execute(w, newHTMLReport(r))
}
