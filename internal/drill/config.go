package drill

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Configuration is explicit, cluster-scoped and separate from the inventory.
// Declaring an external provider does not automatically satisfy a dependency.
type bootstrap struct {
	FluxInstalled *bool `yaml:"fluxInstalled"`
	Decryption    *struct {
		Provider        string
		Identity        string
		AssumeAvailable bool `yaml:"assumeAvailable"`
	}
	ExternalSecrets []struct {
		Name            string
		Namespace       string
		ProvisionedBy   string `yaml:"provisionedBy"`
		AssumeAvailable bool   `yaml:"assumeAvailable"`
	} `yaml:"externalSecrets"`
	Deliveries []delivery
}
type delivery struct {
	Owner     string
	Resources []string
}

func readConfig(path string) (bootstrap, error) {
	var cfg struct{ Bootstrap *bootstrap }
	if path == "" {
		return bootstrap{}, nil
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1024*1024 {
		return bootstrap{}, errors.New("expected a regular bootstrap config file up to 1 MiB")
	}
	f, err := os.Open(path)
	if err != nil {
		return bootstrap{}, errors.New("cannot open bootstrap config")
	}
	defer f.Close()
	d := yaml.NewDecoder(f)
	d.KnownFields(true)
	if d.Decode(&cfg) != nil || cfg.Bootstrap == nil || d.Decode(&yaml.Node{}) != io.EOF {
		return bootstrap{}, errors.New("invalid bootstrap config: expected one document with known fields under bootstrap")
	}
	b := cfg.Bootstrap
	if id := b.Decryption; id != nil && (id.Provider != "aws-kms" || id.Identity != "controller-irsa") {
		return bootstrap{}, errors.New("only aws-kms with controller-irsa is supported for bootstrap.decryption")
	}
	return *b, nil
}

func (b bootstrap) apply(g *graph, inv inventory, opts *Options) error {
	if b.FluxInstalled != nil {
		if *b.FluxInstalled {
			g.assumptions = append(g.assumptions, "Flux controllers and APIs are assumed installed.")
		} else {
			flux := g.add("Controller/flux", "bootstrap.fluxInstalled")
			flux.unknown("Flux installation is outside the inventory")
			for id, o := range inv.objects {
				if strings.HasSuffix(groups[o.Kind], ".toolkit.fluxcd.io") {
					g.nodes[id].need(flux.ID, "requires Flux controllers")
				}
			}
		}
	}
	if d := b.Decryption; d != nil {
		count := 0
		for id, obj := range inv.objects {
			n := g.nodes[id]
			if obj.Kind != "Kustomization" || !slices.Contains(n.issues, sopsUnknown) {
				continue
			}
			count++
			if d.AssumeAvailable {
				n.issues = slices.DeleteFunc(n.issues, func(issue string) bool { return issue == sopsUnknown })
			} else {
				for i, issue := range n.issues {
					if issue == sopsUnknown {
						n.issues[i] = irsaUnknown
					}
				}
			}
			n.Reason = strings.Join(n.issues, ". ")
		}
		if count == 0 {
			return errors.New("bootstrap.decryption did not match a controller-level SOPS dependency")
		}
		disposition := "declared, access unverified"
		if d.AssumeAvailable {
			disposition = "assumed available for this simulation"
		}
		g.assumptions = append(g.assumptions, fmt.Sprintf("AWS KMS via controller IRSA for %d SOPS declarations (%s).", count, disposition))
	}
	seen := map[string]bool{}
	for _, s := range b.ExternalSecrets {
		if !validName(s.Name) || !validNamespace(s.Namespace) || !slices.Contains([]string{"terraform", "manual", "external", "bootstrap"}, s.ProvisionedBy) {
			return errors.New("invalid externalSecrets entry: specify name, namespace and provisionedBy (terraform, manual, external or bootstrap)")
		}
		id := "Secret/" + s.Namespace + "/" + s.Name
		n := g.nodes[id]
		if n == nil || seen[id] {
			return errors.New("externalSecrets entry is unused or duplicated")
		}
		seen[id] = true
		disposition := "declared, availability unverified"
		if s.AssumeAvailable || slices.Contains(opts.Seeds, id) {
			opts.Seeds = append(opts.Seeds, id)
			disposition = "assumed available at startup"
		} else if n.Origin == "" && n.Reason == missingInput {
			n.issues = nil
			n.unknown("external provisioning declared but unverified")
		}
		g.assumptions = append(g.assumptions, fmt.Sprintf("%s via %s (%s).", id, s.ProvisionedBy, disposition))
	}
	return b.order(g, inv)
}

// A child can be submitted before its owner's health checks succeed. Split
// application and readiness when a parent waits for the health of its children.
// Create all submission stages first so nested ownership is order independent.
func (b bootstrap) order(g *graph, inv inventory) error {
	owners := map[string]string{}
	stages := map[string]string{}
	for _, d := range b.Deliveries {
		parent, ok := inv.objects[d.Owner]
		if !ok || parent.Kind != "Kustomization" || len(d.Resources) == 0 || stages[d.Owner] != "" {
			return errors.New("delivery needs a unique input Kustomization owner and at least one resource")
		}
		n := g.nodes[d.Owner]
		stage := n
		if parent.Spec.Wait || len(parent.Spec.HealthChecks) > 0 {
			stage = g.add("Apply/"+strings.TrimPrefix(d.Owner, "Kustomization/"), n.Origin)
			stage.Needs = n.Needs
			for i := range stage.Needs {
				stage.Needs[i].From = stage.ID
			}
			stage.issues, stage.Reason = n.issues, n.Reason
			n.Needs, n.issues, n.Reason = []Edge{}, nil, ""
			n.need(stage.ID, "submission before health checks")
		}
		stages[d.Owner] = stage.ID
		for _, id := range d.Resources {
			if _, ok := inv.objects[id]; !ok || owners[id] != "" || id == d.Owner {
				return errors.New("delivery references an absent, self-owned or multiply owned resource")
			}
			owners[id] = d.Owner
		}
		g.assumptions = append(g.assumptions, fmt.Sprintf("Modeled resources submitted by %s (%d).", d.Owner, len(d.Resources)))
	}
	for id, owner := range owners {
		target := id
		if stage := stages[id]; stage != "" {
			target = stage
		}
		g.nodes[target].need(stages[owner], "submitted by "+owner)
		if inv.objects[owner].Spec.Wait {
			g.nodes[owner].need(id, "spec.wait for delivered resource")
		}
	}
	for _, d := range b.Deliveries {
		o := inv.objects[d.Owner]
		if o.Spec.Wait {
			continue
		}
		for i, ref := range o.Spec.HealthChecks {
			ns := ref.Namespace
			if ns == "" {
				ns = o.Metadata.Namespace
			}
			id := ref.Kind + "/" + ns + "/" + ref.Name
			if _, ok := inv.objects[id]; !ok {
				g.nodes[d.Owner].unknown("health check target outside the modeled inventory")
				continue
			}
			g.nodes[d.Owner].need(id, fmt.Sprintf("spec.healthChecks[%d]", i))
		}
	}
	return nil
}
