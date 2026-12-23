// Package drill models a cold start using explicit, required dependencies.
// A successful analysis is a statement about reachability, not deployability.
package drill

// Options identifies the bootstrap scenario. No credentials are required.
type Options struct {
	ConfigPath string
	ESO        string // namespace/name of the HelmRelease that installs External Secrets
	Seeds      []string
}

// An edge points from a consumer to a prerequisite.
type Edge struct {
	From string `json:"from"`
	To   string `json:"to"`
	Via  string `json:"via"`
}

type Node struct {
	issues []string // individual unresolved evidence, retained for cycle members
	ID     string   `json:"id"`
	State  string   `json:"state"`
	Reason string   `json:"reason,omitempty"`
	Needs  []Edge   `json:"needs"`
	Wave   int      `json:"wave"`
	Origin string   `json:"origin,omitempty"`
}

type Trial struct {
	Seed      string `json:"seed"`
	Verdict   string `json:"verdict"`
	Unblocked int    `json:"unblocked"`
	Remaining int    `json:"remaining"`
}

// Unverified inputs and cycle membership are independent properties.
func (n Node) unverified() bool {
	return n.State == "unknown" || (n.State == "cycle" && n.Reason != "")
}

type FindingGroup struct {
	Title   string   `json:"title"`
	Detail  string   `json:"detail"`
	Action  string   `json:"action"`
	Members []string `json:"members"`
}

type Report struct {
	Groups      []FindingGroup `json:"groups"`
	Assumptions []string       `json:"assumptions"`
	Verdict     string         `json:"verdict"`
	Nodes       []Node         `json:"nodes"`
	Cycles      [][]Edge       `json:"cycles"`
	Trials      []Trial        `json:"trials"`
	Ignored     int            `json:"ignored"`
	Seeds       []string       `json:"seeds"`
	ESO         string         `json:"eso,omitempty"`
}

func (r Report) ExitCode() int {
	switch r.Verdict {
	case "clear":
		return 0
	case "blocked":
		return 2
	case "incomplete":
		return 3
	default:
		return 1
	}
}
