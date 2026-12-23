package drill

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

const controller = "Controller/external-secrets"

// The inventory is a snapshot of declarations assumed to be submitted to one
// cluster. Never infer a producer from a resource name or a registry URL.
func (inv inventory) model(opts Options) (Report, error) {
	b, err := readConfig(opts.ConfigPath)
	if err != nil {
		return Report{}, err
	}
	g := graph{nodes: map[string]*Node{}, ignored: inv.ignored}
	for id, o := range inv.objects {
		g.add(id, o.origin)
	}
	if opts.ESO != "" {
		ns, name, ok := strings.Cut(opts.ESO, "/")
		if !ok || !validNamespace(ns) || !validName(name) {
			return Report{}, errors.New("--eso expects namespace/name of the operator's HelmRelease")
		}
		hr := "HelmRelease/" + opts.ESO
		if g.nodes[hr] == nil {
			return Report{}, errors.New("--eso must identify an input HelmRelease")
		}
		g.add(controller, "--eso").need(hr, "--eso controller installation")
	}
	// Keep findings stable when an input Secret also has a declared producer.
	for _, id := range slices.Sorted(maps.Keys(inv.objects)) {
		o, n := inv.objects[id], g.nodes[id]
		if o.SOPS != nil {
			n.unknown("encrypted input requires a decryption step outside this inventory")
		}
		if o.Spec.Suspend {
			n.unknown("reconciliation is suspended")
		}
		switch o.Kind {
		case "GitRepository", "OCIRepository", "HelmRepository", "Bucket":
			o.source(n, o.Spec.SourceOptions, "spec.")
		case "HelmChart":
			o.ref(n, o.Spec.SourceRef, "spec.sourceRef", "HelmRepository", "GitRepository", "Bucket")
		case "Kustomization", "HelmRelease":
			o.reconciler(n)
		case "ExternalSecret":
			o.external(n, &g)
		case "SecretStore", "ClusterSecretStore":
			n.unknown("store access is external to this model; verify separately before assuming it is usable")
		}
	}
	// Resolve references only after collecting all producers. A missing
	// object is an uncertainty, never evidence of a circular dependency.
	for _, n := range g.nodes {
		for _, edge := range n.Needs {
			if g.nodes[edge.To] != nil {
				continue
			}
			missing := g.add(edge.To, "")
			switch {
			case edge.To == controller:
				missing.unknown("specify the operator HelmRelease with --eso or seed an existing controller")
			case strings.HasPrefix(edge.To, "ClusterSecretStore/"), strings.HasPrefix(edge.To, "SecretStore/"):
				missing.unknown("verify external store access before declaring it with --seed")
			default:
				missing.unknown(missingInput)
			}
		}
	}
	if err := b.apply(&g, inv, &opts); err != nil {
		return Report{}, err
	}
	return g.analyze(opts)
}

func (g *graph) add(id, origin string) *Node {
	n := &Node{ID: id, Origin: origin, Needs: []Edge{}}
	g.nodes[id] = n
	return n
}
func (n *Node) need(to, via string) { n.Needs = append(n.Needs, Edge{n.ID, to, via}) }
func (n *Node) unknown(why string) {
	if !slices.Contains(n.issues, why) {
		n.issues = append(n.issues, why)
	}
	n.Reason = strings.Join(n.issues, ". ")
}

// Explicit names and allowed kinds keep arbitrary strings out of reports.
func (o object) ref(n *Node, r *reference, field string, kinds ...string) {
	if r == nil || !slices.Contains(kinds, r.Kind) || !validName(r.Name) {
		n.unknown("missing or unsupported reference at " + field)
		return
	}
	ns := r.Namespace
	if ns == "" {
		ns = o.Metadata.Namespace
	}
	if !validNamespace(ns) {
		n.unknown("invalid namespace at " + field)
		return
	}
	n.need(r.Kind+"/"+ns+"/"+r.Name, field)
}

func (o object) local(n *Node, r *reference, field, kind string) {
	if r == nil {
		return
	}
	if r.Namespace != "" && r.Namespace != o.Metadata.Namespace {
		n.unknown("non-local reference at " + field)
		return
	}
	rr := *r
	rr.Kind = kind
	o.ref(n, &rr, field, kind)
}

func (o object) source(n *Node, s SourceOptions, prefix string) {
	o.local(n, s.SecretRef, prefix+"secretRef", "Secret")
	o.local(n, s.CertSecretRef, prefix+"certSecretRef", "Secret")
	o.local(n, s.ProxySecretRef, prefix+"proxySecretRef", "Secret")
	if s.Verify != nil {
		o.local(n, s.Verify.SecretRef, prefix+"verify.secretRef", "Secret")
	}
	if (s.Provider.Kind != 0 && s.Provider.Value != "generic") || s.ServiceAccount != "" {
		n.unknown(sourceUnknown)
	}
}

func (o object) reconciler(n *Node) {
	s := o.Spec
	if s.KubeConfig != nil {
		n.unknown("remote target clusters are outside this model")
	}
	for i, dep := range s.DependsOn {
		field := fmt.Sprintf("spec.dependsOn[%d]", i)
		if dep.ReadyExpr != "" {
			n.unknown("custom readiness expression at " + field)
			continue
		}
		if dep.Kind == "" {
			dep.Kind = o.Kind
		}
		o.ref(n, &dep, field, o.Kind)
	}
	values, field := s.ValuesFrom, "spec.valuesFrom"
	if o.Kind == "Kustomization" {
		o.ref(n, s.SourceRef, "spec.sourceRef", "GitRepository", "OCIRepository", "Bucket", "ExternalArtifact")
		if s.Decryption != nil {
			if s.Decryption.SecretRef == nil {
				switch {
				case s.Decryption.Provider != "sops":
					n.unknown("unsupported decryption provider")
				case s.Decryption.ServiceAccount != "":
					n.unknown("object-level SOPS service account requires verification")
				default:
					n.unknown(sopsUnknown)
				}
			}
			o.local(n, s.Decryption.SecretRef, "spec.decryption.secretRef", "Secret")
		}
		values, field = s.PostBuild.SubstituteFrom, "spec.postBuild.substituteFrom"
	} else {
		switch {
		case s.ChartRef != nil && s.Chart != nil:
			n.unknown("both spec.chart and spec.chartRef are set")
		case s.ChartRef != nil:
			o.ref(n, s.ChartRef, "spec.chartRef", "HelmChart", "OCIRepository", "ExternalArtifact")
		case s.Chart == nil:
			n.unknown("no spec.chart or spec.chartRef")
		case s.Chart.Kind == "OCIRepository":
			o.source(n, s.Chart.Spec, "spec.chart.spec.")
		case s.Chart.Kind == "" || s.Chart.Kind == "HelmChart":
			o.ref(n, s.Chart.Spec.SourceRef, "spec.chart.spec.sourceRef", "HelmRepository", "GitRepository", "Bucket")
		default:
			n.unknown("unsupported spec.chart.kind")
		}
	}
	for i, r := range values {
		if r.Optional {
			continue
		}
		label := fmt.Sprintf("%s[%d]", field, i)
		if r.Kind != "Secret" && r.Kind != "ConfigMap" {
			n.unknown("unsupported reference at " + label)
			continue
		}
		o.local(n, &r, label, r.Kind)
	}
}

func (o object) external(n *Node, g *graph) {
	n.need(controller, "requires External Secrets Operator")
	s := o.Spec
	for _, entries := range [][]externalEntry{s.Data, s.DataFrom} {
		for _, entry := range entries {
			if entry.SourceRef != nil {
				n.unknown("per-entry stores and generators require separate verification")
				return // Do not infer a producer from an unsupported configuration.
			}
		}
	}
	store := s.SecretStoreRef
	switch {
	case store == nil || !validName(store.Name):
		n.unknown("missing or unsupported spec.secretStoreRef")
	case store.Kind == "ClusterSecretStore":
		n.need("ClusterSecretStore/"+store.Name, "spec.secretStoreRef")
	case store.Kind == "SecretStore" || store.Kind == "":
		o.local(n, store, "spec.secretStoreRef", "SecretStore")
	default:
		n.unknown("unsupported spec.secretStoreRef.kind")
	}
	name := s.Target.Name
	if name == "" {
		name = o.Metadata.Name
	}
	if !validName(name) {
		n.unknown("invalid spec.target.name")
		return
	}
	target := "Secret/" + o.Metadata.Namespace + "/" + name
	switch s.Target.CreationPolicy {
	case "Merge":
		n.need(target, "spec.target.creationPolicy requires an existing Secret")
	case "None":
		// No Secret is created.
	case "", "Owner", "Orphan", "CreateOrMerge":
		if existing := g.nodes[target]; existing != nil {
			existing.unknown("multiple possible producers; verify initial ownership")
			existing.Needs = []Edge{}
			existing.Origin = ""
			return
		}
		g.add(target, o.origin).need(n.ID, "ExternalSecret target")
	default:
		n.unknown("unsupported spec.target.creationPolicy")
	}
}
